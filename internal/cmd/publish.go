package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/CJSen/igmeek/internal/config"
	"github.com/CJSen/igmeek/internal/fm"
	"github.com/CJSen/igmeek/internal/fname"
	"github.com/CJSen/igmeek/internal/gh"
	"github.com/CJSen/igmeek/internal/scan"
	"github.com/CJSen/igmeek/internal/store"
	"github.com/CJSen/igmeek/internal/uploader"
)

type publishResult struct {
	Issue     int    `json:"issue"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	Created   bool   `json:"created"`
	Labels    []string `json:"labels"`
	Images    uploader.Stats `json:"images"`
	Planned   bool   `json:"planned,omitempty"`
	BuildURL  string `json:"build_url,omitempty"`
	BuildNote string `json:"build_note,omitempty"`
	File      string `json:"file,omitempty"`
}

func (a *App) newPublishCmd() *cobra.Command {
	var titleFlag, bodyFlag, message string
	var labels []string
	var open, force, allowMissing bool
	cmd := &cobra.Command{
		Use:   "publish [file|issue号]",
		Short: "核心命令：剥离 frontmatter → 上传图片 → 建/改 issue → 等构建",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			arg := ""
			if len(args) == 1 {
				arg = args[0]
			}
			res, err := a.runPublish(cmd.Context(), arg, publishOptions{
				Title:        titleFlag,
				Body:         bodyFlag,
				Labels:       labels,
				Force:        force,
				AllowMissing: allowMissing,
				Message:      message,
			})
			if err != nil {
				return err
			}
			a.IO.Emit(res, func() {
				if res.Planned {
					a.IO.Println("[dry-run] 以上为计划，未写入任何内容")
					return
				}
				verb := "已更新"
				if res.Created {
					verb = "已发布"
				}
				a.IO.Printf("%s #%d %s\n%s\n", verb, res.Issue, res.Title, res.URL)
				if res.Images.Total > 0 {
					a.IO.Printf("图片: %d 张（上传 %d，复用缓存 %d）\n", res.Images.Total, res.Images.Uploaded, res.Images.Reused)
				}
				if res.BuildNote != "" {
					a.IO.Println(res.BuildNote)
				}
				a.IO.Printf("本地文件: %s\n", res.File)
			})
			if open && res.URL != "" {
				if err := openBrowser(res.URL); err != nil {
					a.IO.Warnf("%v", err)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&titleFlag, "title", "t", "", "覆盖文件里的标题")
	cmd.Flags().StringVar(&bodyFlag, "body", "", "覆盖正文（不读文件）")
	cmd.Flags().StringSliceVarP(&labels, "label", "l", nil, "覆盖标签")
	cmd.Flags().BoolVarP(&open, "open", "o", false, "发布后用浏览器打开")
	cmd.Flags().BoolVar(&force, "force", false, "跳过交互确认")
	cmd.Flags().BoolVar(&allowMissing, "allow-missing", false, "缺 label 时用默认标签补上而不是报错")
	cmd.Flags().StringVarP(&message, "message", "m", "", "只用于日志的备注（保留参数）")
	return cmd
}

type publishOptions struct {
	Title        string
	Body         string
	Labels       []string
	Force        bool
	AllowMissing bool
	Message      string
}

func (a *App) runPublish(ctx context.Context, arg string, opt publishOptions) (publishResult, error) {
	var res publishResult
	ws, cfg, err := a.workspace()
	if err != nil {
		return res, err
	}
	path, knownIssue, err := a.resolveTarget(arg, ws, cfg)
	if err != nil {
		return res, err
	}

	raw := ""
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return res, err
		}
		raw = string(data)
	}
	doc, err := fm.Parse(raw)
	if err != nil {
		return res, err
	}
	if opt.Body != "" {
		doc.Body = opt.Body
		doc.HasFrontmatter = false
	}
	if opt.Title != "" {
		doc.Title = opt.Title
	}
	if len(opt.Labels) > 0 {
		doc.Labels = opt.Labels
	}
	title := strings.TrimSpace(doc.Title)
	if title == "" && path != "" {
		title = strings.TrimSuffix(filepath.Base(path), ".md")
	}
	if title == "" {
		return res, gh.LocalError("标题是必填项：写进 frontmatter 的 title，或用 -t 指定", "缺少标题")
	}
	doc.Title = title

	labels := doc.Labels
	if len(labels) == 0 {
		if !opt.AllowMissing {
			return res, gh.LocalError(
				"Gmeek 缺 label 会构建失败，所以必须至少一个。写进 frontmatter 的 labels，或用 -l 指定",
				"《%s》没有标签", title)
		}
		labels = cfg.Publish.DefaultLabels
		a.IO.Warnf("未提供 label，已用默认标签: %s", strings.Join(labels, "、"))
	}
	doc.Labels = labels

	if a.DryRun {
		local := 0
		for _, r := range scan.Scan(doc.Body) {
			if !scan.IsRemote(r.Path) {
				local++
			}
		}
		a.IO.Step("[dry-run] 将发布《%s》到 %s，标签 %s，本地图片 %d 张", title, cfg.Site.Repo, strings.Join(labels, "、"), local)
		res.Title, res.Labels, res.Issue, res.Planned = title, labels, knownIssue, true
		return res, nil
	}

	c, err := a.github()
	if err != nil {
		return res, err
	}
	owner, name, err := a.ownerRepo(cfg)
	if err != nil {
		return res, err
	}
	repoKey := owner + "/" + name
	repo, err := c.Repo(ctx, owner, name)
	if err != nil {
		return res, err
	}

	if err := a.checkLabelsExist(ctx, c, owner, name, labels); err != nil {
		return res, err
	}

	body := doc.Body
	tmpDir := filepath.Join(cfg.StateDir(ws), "tmp")
	if hasBase64(body) {
		if !opt.Force && !a.Yes {
			count, size := base64Stats(body)
			ok := a.IO.Confirm(fmt.Sprintf("正文含 %d 处内嵌 base64 图片（约 %.1f MB），转存并上传？", count, float64(size)/(1024*1024)), false)
			if !ok {
				return res, gh.LocalError("先用编辑器把 base64 图片存成文件再引用", "已取消")
			}
		}
		body, err = extractBase64(body, tmpDir)
		if err != nil {
			return res, gh.LocalError("内嵌图片解码失败", "%v", err)
		}
	}

	localRefs := 0
	for _, r := range scan.Scan(body) {
		if !scan.IsRemote(r.Path) {
			localRefs++
		}
	}
	if localRefs > 20 && !a.Yes && !a.DryRun {
		a.IO.Warnf("本篇 %d 张图，逐张串行上传约需 %d 秒（附件通道需限速，规避风控）", localRefs, localRefs)
		if !a.IO.Confirm("继续发布？", false) {
			return res, gh.LocalError("已取消", "用户取消")
		}
	}
	images, err := store.LoadImages(cfg.StateDir(ws))
	if err != nil {
		return res, err
	}
	if images.TodayCount() > 100 {
		a.IO.Warnf("今天已上传 %d 张图：附件通道与网页上传同源，高频是账号风控最直接的原因，建议间隔后再发", images.TodayCount())
	}

	up := &uploader.Uploader{
		Client:   c,
		RepoID:   repo.ID,
		RepoKey:  repoKey,
		Cache:    images,
		MDDir:    filepath.Dir(path),
		WorkRoot: ws,
		Delay:    time.Second,
		Logf:     a.IO.Step,
	}
	if path == "" {
		up.MDDir = ws
	}

	newBody, stats, err := up.PrepareBody(ctx, body, true)
	if err != nil {
		return res, err
	}
	if err := images.Save(); err != nil {
		a.IO.Warnf("保存图片缓存失败: %v", err)
	}
	res.Images = stats

	doc.Body = newBody
	payload := doc.OutgoingBody(time.Now())

	idx, err := store.LoadIndex(cfg.StateDir(ws))
	if err != nil {
		return res, err
	}
	issue := doc.Issue
	if issue == 0 {
		issue = knownIssue
	}

	var created bool
	var issueObj *gh.Issue
	// Captured before the write: the run this write triggers can be created a
	// second after the request returns, and filtering by a later t0 would miss it.
	t0 := time.Now()
	if issue == 0 {
		issueObj, err = c.CreateIssue(ctx, owner, name, gh.IssueWrite{Title: title, Body: payload, Labels: labels})
		if err != nil {
			return res, err
		}
		created = true
	} else {
		issueObj, err = c.UpdateIssue(ctx, owner, name, issue, gh.IssueWrite{Title: title, Body: payload, Labels: labels})
		if err != nil {
			return res, err
		}
	}
	res.Issue = issueObj.Number
	res.URL = issueObj.HTMLURL
	res.Created = created
	res.Title = title
	res.Labels = labels

	// Pinning does not fire the issues trigger, so it needs its own dispatch.
	// Saying so beats silently reporting a build that never saw the pin.
	if doc.Pin {
		if err := c.Pin(ctx, issueObj.NodeID, true); err != nil {
			a.IO.Warnf("置顶失败: %v", err)
		} else {
			a.IO.Step("✓ 已置顶 #%d", issueObj.Number)
			if _, err := a.dispatchAndWait(ctx, c, owner, name, cfg); err != nil {
				return res, err
			}
			res.BuildNote = "置顶需要额外一次构建，已单独触发"
		}
	} else {
		run, err := a.waitForRun(ctx, c, owner, name, "issues", t0)
		if err != nil {
			return res, err
		}
		if run != nil {
			res.BuildURL = run.HTMLURL
			a.IO.Step("✓ 构建成功（%s）", run.HTMLURL)
		} else if a.NoWait {
			res.BuildNote = "已发布，未等待构建（--no-wait）"
		}
	}

	// Persist the issue number locally and move the file out of drafts.
	finalPath := path
	if path != "" {
		content := ensureIssueField(raw, res.Issue, title, labels)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			a.IO.Warnf("回写 issue 号失败: %v", err)
		}
		finalPath, err = a.moveToPosts(path, ws, cfg)
		if err != nil {
			a.IO.Warnf("移动到 posts/ 失败: %v", err)
		}
	}
	if finalPath != "" {
		res.File = fname.Relative(ws, finalPath)
	}
	idx.Upsert(store.Entry{
		Issue:  res.Issue,
		File:   res.File,
		Title:  title,
		Labels: labels,
		State:  issueObj.State,
		URL:    res.URL,
	})
	if err := idx.Save(); err != nil {
		a.IO.Warnf("保存本地索引失败: %v", err)
	}
	return res, nil
}

// resolveTarget maps the optional argument to a markdown file.
func (a *App) resolveTarget(arg, ws string, cfg *config.Config) (string, int, error) {
	idx, _ := store.LoadIndex(cfg.StateDir(ws))
	if arg == "" {
		entries, err := os.ReadDir(cfg.DraftsDir(ws))
		if err != nil {
			return "", 0, gh.LocalError("先 igmeek new \"标题\" 建一篇", "drafts/ 不存在")
		}
		var candidates []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
				candidates = append(candidates, filepath.Join(cfg.DraftsDir(ws), e.Name()))
			}
		}
		switch len(candidates) {
		case 0:
			return "", 0, gh.LocalError("先 igmeek new \"标题\" 建一篇", "drafts/ 里没有 .md 文件")
		case 1:
			return candidates[0], 0, nil
		default:
			names := make([]string, 0, len(candidates))
			for _, c := range candidates {
				names = append(names, filepath.Base(c))
			}
			sort.Strings(names)
			return "", 0, gh.LocalError("指定要发布哪一篇: igmeek publish <文件名>",
				"drafts/ 里有 %d 篇，无法自动选择: %s", len(candidates), strings.Join(names, "、"))
		}
	}
	if n, err := strconv.Atoi(arg); err == nil {
		if entry, ok := idx.FindByIssue(n); ok {
			return filepath.Join(ws, filepath.FromSlash(entry.File)), n, nil
		}
		return "", n, gh.LocalError("先用 igmeek pull 同步远端，或直接传文件名", "本地没有 issue #%d 的记录", n)
	}
	for _, dir := range []string{cfg.DraftsDir(ws), cfg.PostsDir(ws), ws} {
		candidate := filepath.Join(dir, arg)
		if !fileExists(candidate) && !strings.HasSuffix(arg, ".md") {
			candidate = filepath.Join(dir, arg+".md")
		}
		if fileExists(candidate) {
			issue := 0
			if entry, ok := idx.FindByFile(fname.Relative(ws, candidate)); ok {
				issue = entry.Issue
			}
			return candidate, issue, nil
		}
	}
	return "", 0, gh.LocalError("检查路径；也可以只传文件名（会在 drafts/ 与 posts/ 里找）", "找不到文件 %s", arg)
}

func (a *App) checkLabelsExist(ctx context.Context, c *gh.Client, owner, name string, want []string) error {
	labels, err := c.Labels(ctx, owner, name)
	if err != nil {
		a.IO.Warnf("无法读取仓库 label，跳过检查: %v", err)
		return nil
	}
	have := map[string]bool{}
	for _, l := range labels {
		have[l.Name] = true
	}
	var missing []string
	for _, w := range want {
		if !have[w] {
			missing = append(missing, w)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return &gh.Error{
		Kind:    gh.KindValidation,
		Message: "仓库里没有这些 label: " + strings.Join(missing, "、"),
		Hint:    "运行 igmeek doctor --fix 创建默认标签，或到仓库 Issues → Labels 手动建（igmeek 不会擅自建标签）",
	}
}

func hasBase64(body string) bool {
	for _, r := range scan.Scan(body) {
		if strings.HasPrefix(strings.ToLower(r.Path), "data:") {
			return true
		}
	}
	return false
}

func base64Stats(body string) (int, int64) {
	var count int
	var size int64
	for _, r := range scan.Scan(body) {
		if !strings.HasPrefix(strings.ToLower(r.Path), "data:") {
			continue
		}
		count++
		if i := strings.Index(r.Path, ","); i > 0 {
			size += int64(len(r.Path)-i-1) * 3 / 4
		}
	}
	return count, size
}

// extractBase64 writes every data: URI out as a real file and repoints the
// reference at it, so the normal upload path handles it afterwards.
func extractBase64(body, dir string) (string, error) {
	refs := scan.Scan(body)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	type edit struct {
		start, end int
		text       string
	}
	var edits []edit
	for _, r := range refs {
		if !strings.HasPrefix(strings.ToLower(r.Path), "data:") {
			continue
		}
		comma := strings.Index(r.Path, ",")
		if comma < 0 {
			continue
		}
		header := r.Path[:comma]
		payload := r.Path[comma+1:]
		data, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			return "", err
		}
		ext := extForMIME(header)
		sum := sha256.Sum256(data)
		name := hex.EncodeToString(sum[:8]) + ext
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return "", err
		}
		edits = append(edits, edit{start: r.Start, end: r.End, text: path})
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start > edits[j].start })
	out := body
	for _, e := range edits {
		out = out[:e.start] + e.text + out[e.end:]
	}
	return out, nil
}

func extForMIME(header string) string {
	switch {
	case strings.Contains(header, "jpeg"):
		return ".jpg"
	case strings.Contains(header, "gif"):
		return ".gif"
	case strings.Contains(header, "webp"):
		return ".webp"
	case strings.Contains(header, "svg"):
		return ".svg"
	default:
		return ".png"
	}
}

// ensureIssueField writes the issue number back without disturbing the rest of
// the file: frontmatter stays where it was, body untouched.
func ensureIssueField(content string, issue int, title string, labels []string) string {
	lines := strings.Split(content, "\n")
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	if start < len(lines) && strings.TrimSpace(lines[start]) == "---" {
		end := -1
		for j := start + 1; j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == "---" {
				end = j
				break
			}
		}
		if end > 0 {
			for j := start + 1; j < end; j++ {
				if strings.HasPrefix(strings.TrimSpace(strings.ToLower(lines[j])), "issue:") {
					lines[j] = fmt.Sprintf("issue: %d", issue)
					return strings.Join(lines, "\n")
				}
			}
			out := append([]string{}, lines[:end]...)
			out = append(out, fmt.Sprintf("issue: %d", issue))
			out = append(out, lines[end:]...)
			return strings.Join(out, "\n")
		}
	}
	// No frontmatter: build one so the next publish updates instead of creating
	// a duplicate post.
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("title: " + strconv.Quote(title) + "\n")
	b.WriteString("labels: [" + strings.Join(labels, ", ") + "]\n")
	b.WriteString(fmt.Sprintf("issue: %d\n", issue))
	b.WriteString("---\n\n")
	b.WriteString(strings.TrimLeft(content, "\n"))
	return b.String()
}

func (a *App) moveToPosts(path, ws string, cfg *config.Config) (string, error) {
	postsDir := cfg.PostsDir(ws)
	if filepath.Dir(path) == postsDir {
		return path, nil
	}
	base := strings.TrimSuffix(filepath.Base(path), ".md")
	dest := fname.Reserve(postsDir, base, ".md")
	if err := os.Rename(path, dest); err != nil {
		return path, err
	}
	return dest, nil
}
