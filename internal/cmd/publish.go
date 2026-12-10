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
	Issue     int            `json:"issue"`
	Title     string         `json:"title"`
	URL       string         `json:"url"`
	Created   bool           `json:"created"`
	Labels    []string       `json:"labels"`
	NoLabels  bool           `json:"no_labels,omitempty"`
	Images    uploader.Stats `json:"images"`
	Planned   bool           `json:"planned,omitempty"`
	BuildURL  string         `json:"build_url,omitempty"`
	BuildNote string         `json:"build_note,omitempty"`
	File      string         `json:"file,omitempty"`
	FileDir   string         `json:"file_dir,omitempty"`
	// Previous is the file the user was editing before publish moved it. When
	// it differs from File, the old file is gone and the editor must reopen
	// the new one.
	Previous string `json:"previous_file,omitempty"`
}

func (a *App) newPublishCmd() *cobra.Command {
	var titleFlag, bodyFlag, message string
	var labels []string
	var open, force, allowMissing, wait bool
	cmd := &cobra.Command{
		Use:   "publish [file|issue号]",
		Short: "核心命令：剥离 frontmatter → 上传图片 → 建/改 issue（默认不等构建）",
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
				Wait:         wait,
			})
			if err != nil {
				return err
			}
			a.IO.Emit(res, func() {
				if res.Planned {
					a.IO.Println("[dry-run] 以上为计划，未写入任何内容")
					return
				}
				if res.Images.Total > 0 {
					line := fmt.Sprintf("图片: %d 张（上传 %d，复用缓存 %d", res.Images.Total, res.Images.Uploaded, res.Images.Reused)
					if res.Images.Changed > 0 {
						line += fmt.Sprintf("，内容变过 %d", res.Images.Changed)
					}
					a.IO.Println(line + "）")
				}
				if res.BuildNote != "" {
					a.IO.Println(res.BuildNote)
				}
				a.printPublishResult(res)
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
	cmd.Flags().BoolVar(&allowMissing, "allow-missing", false, "缺 label 时不询问，直接用 igmeek.toml 的 default_labels 补上")
	cmd.Flags().BoolVar(&wait, "wait", false, "发布后等待构建结束（默认立刻返回）")
	cmd.Flags().StringVarP(&message, "message", "m", "", "只用于日志的备注（保留参数）")
	return cmd
}

// printPublishResult is deliberately loud. publish moves the file, so an
// editor still holding drafts/标题.md keeps writing into a path that no longer
// exists: the block names the new file, its directory, and says out loud that
// the draft should be closed.
func (a *App) printPublishResult(res publishResult) {
	rule := strings.Repeat("━", 54)
	verb := "已发布"
	if !res.Created {
		verb = "已更新"
	}
	a.IO.Println("")
	a.IO.Println(rule)
	a.IO.Printf(" ✓ %s #%d  %s\n", verb, res.Issue, res.Title)
	if res.URL != "" {
		a.IO.Printf("   issue: %s\n", res.URL)
	}
	if res.NoLabels {
		a.IO.Printf(" ⚠ 没有标签：#%d 是 open issue，但站点上看不到\n", res.Issue)
		a.IO.Printf("   补标签: igmeek label %d +随笔   然后 igmeek build\n", res.Issue)
	}
	if res.File != "" {
		a.IO.Printf("   文件:  %s\n", res.File)
		a.IO.Printf("   目录:  %s\n", res.FileDir)
	}
	a.IO.Println(rule)
	if res.File == "" {
		return
	}
	if res.Previous != "" && res.Previous != res.File {
		a.IO.Printf(" ⚠ 请关闭草稿文件 %s（它已被移走）\n", res.Previous)
		a.IO.Printf("   改为编辑新文件 %s，以后只改这一个\n", res.File)
		return
	}
	a.IO.Println(" · 编辑器里打开的就是这个文件，继续改它即可")
}

type publishOptions struct {
	Title        string
	Body         string
	Labels       []string
	Force        bool
	AllowMissing bool
	Message      string
	Wait         bool
}

func (a *App) runPublish(ctx context.Context, arg string, opt publishOptions) (publishResult, error) {
	var res publishResult
	ws, cfg, err := a.workspace()
	if err != nil {
		return res, err
	}
	// Pick the file first, heal the layout second. Healing moves a draft that
	// already carries an issue number and a label into posts/; resolving
	// afterwards then looked at an empty drafts/ and bailed out with "drafts/
	// 里没有 .md 文件" — right after the author had added the label they wanted
	// pushed, so the label never reached GitHub. The move is followed instead.
	path, knownIssue, err := a.resolveTarget(arg, ws, cfg)
	if err != nil {
		return res, err
	}
	// healedFrom is the path the file had before normalization moved it: the
	// editor may still be holding it.
	healedFrom := ""
	if rep := a.normalizeLayout(ws, cfg); path != "" {
		if moved := rep.follow(path); moved != path {
			healedFrom, path = path, moved
		}
	}

	raw := ""
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return res, err
		}
		raw = string(data)
	}
	// new 在没有标签时会在正文第一屏留一段提示；这是写给作者的，永远不进
	// issue，所以先剥掉再做别的判断。
	raw = fm.StripNoLabelHint(raw)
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

	issueNum := doc.Issue
	if issueNum == 0 {
		issueNum = knownIssue
	}
	labels := doc.Labels
	if len(labels) == 0 {
		labels, res.NoLabels, err = a.resolveMissingLabels(ctx, title, cfg, issueNum, opt)
		if err != nil {
			return res, err
		}
	}
	doc.Labels = labels

	if a.DryRun {
		local := 0
		for _, r := range scan.Scan(doc.Body) {
			if !scan.IsRemote(r.Path) {
				local++
			}
		}
		labelText := strings.Join(labels, "、")
		if labelText == "" {
			labelText = "无标签（站点上看不到）"
		}
		a.IO.Step("[dry-run] 将发布《%s》到 %s，标签 %s，本地图片 %d 张", title, cfg.Site.Repo, labelText, local)
		res.Title, res.Labels, res.Issue, res.Planned = title, labels, knownIssue, true
		res.NoLabels = len(labels) == 0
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

	if err := a.ensureLabels(ctx, c, owner, name, labels); err != nil {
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

	idx, err := a.index(ws, cfg)
	if err != nil {
		return res, err
	}
	issue := issueNum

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

	// Labels the issue actually has now, not the ones we sent. An update with
	// an empty label list leaves the remote labels untouched (omitempty), so a
	// local draft without labels must not pretend the post is invisible: both
	// the warning and the directory the file lands in follow the remote truth.
	effective := issueObj.LabelNames()
	if len(effective) == 0 {
		effective = labels
	}
	if len(labels) == 0 && len(effective) > 0 {
		a.IO.Step("· 本地没写标签，但 #%d 远端已有：%s（保留）", issueObj.Number, strings.Join(effective, "、"))
	}
	res.Labels = effective
	res.NoLabels = len(effective) == 0

	// Pinning does not fire the issues trigger, but it no longer dispatches a
	// build either: management actions only say what changed.
	if doc.Pin {
		if err := c.Pin(ctx, issueObj.NodeID, true); err != nil {
			a.IO.Warnf("置顶失败: %v", err)
		} else {
			a.IO.Step("✓ 已置顶 #%d", issueObj.Number)
			res.BuildNote = "置顶已生效；不再自动触发构建，站点要更新执行 igmeek build"
		}
	} else if opt.Wait && !a.NoWait {
		// Waiting is opt-in: the run takes minutes and the common case is
		// "publish and move on".
		run, err := a.waitForRun(ctx, c, owner, name, "issues", t0)
		if err != nil {
			return res, err
		}
		if run != nil {
			res.BuildURL = run.HTMLURL
			a.IO.Step("✓ 构建成功（%s）", run.HTMLURL)
		}
	} else {
		res.BuildNote = "已提交，不等待构建（要结果加 --wait，或看仓库 Actions）"
	}

	// Persist the issue number locally and move the file to the directory its
	// new state dictates: drafts/ → posts/ for a first publish, closed/ kept
	// for a post that is still down.
	finalPath := path
	if path != "" {
		content := ensureIssueField(raw, res.Issue, title, effective)
		if len(effective) > 0 {
			// 远端才是权威：本地写成 labels: [] 时补上，下一次连远端都不用查。
			content = setLabels(content, effective)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			a.IO.Warnf("回写 issue 号失败: %v", err)
		}
		doc.Issue = res.Issue
		doc.Labels = effective
		doc.State = issueObj.State
		res.Previous = fname.Relative(ws, path)
		if healedFrom != "" {
			res.Previous = fname.Relative(ws, healedFrom)
		}
		// Authoritative: this file's body is what the remote now holds, so any
		// other copy claiming the same issue is stale by definition.
		finalPath, err = a.placeFile(ws, cfg, path, doc, title, true)
		if err != nil {
			// The index still points at drafts/, which is honest; the next
			// command normalizes it once the move can succeed.
			a.IO.Warnf("移动到 %s 失败（文件仍在原处，下次运行会自动归位）: %v", cfg.PostsDir(ws), err)
			finalPath = path
		}
	}
	if finalPath != "" {
		res.File = fname.Relative(ws, finalPath)
		res.FileDir = filepath.Dir(finalPath)
		if res.Previous == res.File {
			res.Previous = ""
		}
	}
	idx.Upsert(store.Entry{
		Issue:  res.Issue,
		File:   res.File,
		Title:  title,
		Labels: effective,
		State:  issueObj.State,
		URL:    res.URL,
	})
	if err := idx.Save(); err != nil {
		a.IO.Warnf("保存本地索引失败: %v", err)
	}
	return res, nil
}

// resolveMissingLabels decides what happens when a post carries no label. An
// unlabeled issue is a real GitHub issue that Gmeek skips at build time, so
// publishing one is allowed — but it has to be an explicit "yes" every time,
// never a silent default, because the author would see "已发布" on a post the
// site never shows.
func (a *App) resolveMissingLabels(ctx context.Context, title string, cfg *config.Config, issue int, opt publishOptions) ([]string, bool, error) {
	// 已存在的 issue 先看远端：本地忘了写标签，不等于这篇没有标签。远端有就
	// 直接沿用，不再问一遍——这正是"普通的 publish"该有的样子。
	if remote := a.remoteLabels(ctx, cfg, issue); len(remote) > 0 {
		a.IO.Step("· 本地没写标签，#%d 远端已有：%s（保留，不询问）", issue, strings.Join(remote, "、"))
		return remote, false, nil
	}
	if opt.AllowMissing {
		use := cfg.Publish.DefaultLabels
		if len(use) == 0 {
			return nil, false, gh.LocalError(
				"在 igmeek.toml 配 [publish] default_labels，或写进 frontmatter 的 labels",
				"《%s》没有标签，也没有默认标签可补", title)
		}
		a.IO.Warnf("未提供 label，已用默认标签: %s", strings.Join(use, "、"))
		return use, false, nil
	}
	if a.DryRun {
		a.IO.Step("[dry-run] 《%s》没有标签：真正发布会先问一次，答 y 才发无标签的 issue", title)
		return nil, true, nil
	}
	a.IO.Warnf("《%s》没有标签（labels）：Gmeek 构建时跳过无标签的 issue，发了站点上也看不到", title)
	if !a.IO.ConfirmDefault("仍然发布一个没有标签的 issue 吗？", false, a.Yes) {
		return nil, false, gh.LocalError(
			"在 frontmatter 补一行 labels: [随笔] 再 publish（正文里那段提示会自动删除），或用 igmeek new -l 随笔",
			"已取消：《%s》没有标签，n 就不发", title)
	}
	return nil, true, nil
}

// remoteLabels reads the labels an existing issue really has. Any failure
// returns nil on purpose: a lookup that cannot decide anything must fall back
// to asking, never to guessing.
func (a *App) remoteLabels(ctx context.Context, cfg *config.Config, issue int) []string {
	if issue <= 0 {
		return nil
	}
	c, err := a.github()
	if err != nil {
		return nil
	}
	owner, name, err := a.ownerRepo(cfg)
	if err != nil {
		return nil
	}
	obj, err := c.Issue(ctx, owner, name, issue)
	if err != nil {
		return nil
	}
	return obj.LabelNames()
}

// resolveTarget maps the optional argument to a markdown file.
func (a *App) resolveTarget(arg, ws string, cfg *config.Config) (string, int, error) {
	idx, err := a.index(ws, cfg)
	if err != nil {
		// Lookup is only an optimisation here: an unreadable index should not
		// stop a file passed by path from being published.
		idx = &store.Index{}
	}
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
			// Not "nothing to publish": the last publish moved the file out of
			// drafts/. Say which file that was instead of telling the author to
			// start a new post.
			if newest := newestArticle(ws, cfg); newest != "" {
				return "", 0, gh.LocalError(
					"要重发已发布/已下架的那篇: igmeek publish "+newest,
					"drafts/ 里没有 .md 文件")
			}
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
			p := filepath.Join(ws, filepath.FromSlash(entry.File))
			if fileExists(p) {
				return p, n, nil
			}
		}
		// The filename carries the identity, so a lost index is not fatal: the
		// issue prefix alone is enough to find the post, wherever it lives now
		// (drafts/, posts/ or closed/).
		if p, ok := findAnyByIssue(ws, cfg, n); ok {
			return p, n, nil
		}
		return "", n, gh.LocalError("先用 igmeek pull 同步远端，或直接传文件名", "本地没有 issue #%d 的文件", n)
	}
	// A path has to work as a path. publish's own summary prints
	// "posts/0037-标题.md" and copying it back must not fail: the bare-name
	// loop below joins the argument onto drafts/, posts/ and closed/, which
	// turns that into drafts/posts/0037-标题.md and can never match.
	arg = filepath.Clean(filepath.FromSlash(arg))
	if looksLikePath(arg) {
		if p, ok := resolvePathArg(arg, ws); ok {
			return p, issueOf(ws, idx, p), nil
		}
		return "", 0, gh.LocalError(
			"确认路径是否存在（相对当前目录或工作区根目录都行），或只传文件名在 drafts/、posts/、closed/ 里找",
			"找不到文件 %s", arg)
	}
	for _, dir := range cfg.ArticleDirs(ws) {
		candidate := filepath.Join(dir, arg)
		if !fileExists(candidate) && !strings.HasSuffix(arg, ".md") {
			candidate = filepath.Join(dir, arg+".md")
		}
		if fileExists(candidate) {
			return candidate, issueOf(ws, idx, candidate), nil
		}
	}
	// The bare title still works for a published post whose file is 0042-标题.md.
	for _, dir := range []string{cfg.PostsDir(ws), cfg.ClosedDir(ws)} {
		if p, ok := findPostBySlug(dir, arg); ok {
			return p, parseFile(p).Issue, nil
		}
	}
	return "", 0, gh.LocalError("检查路径；也可以只传文件名（会在 drafts/、posts/、closed/ 里找）", "找不到文件 %s", arg)
}

// looksLikePath reports whether the argument names a location rather than just
// a file name that lives in one of the three article directories.
func looksLikePath(arg string) bool {
	return strings.ContainsAny(arg, `/\`) || filepath.IsAbs(arg)
}

// resolvePathArg accepts exactly what publish prints: posts/0037-标题.md, the
// same relative to the workspace root, an absolute path, or any of those
// without the .md suffix.
func resolvePathArg(arg, ws string) (string, bool) {
	cands := []string{arg}
	if !strings.HasSuffix(strings.ToLower(arg), ".md") {
		cands = append(cands, arg+".md")
	}
	for _, c := range cands {
		for _, p := range []string{c, filepath.Join(ws, c)} {
			if fileExists(p) && strings.HasSuffix(strings.ToLower(p), ".md") {
				return p, true
			}
		}
	}
	return "", false
}

// issueOf reads the issue an article claims: the index first (it knows about
// files that were renamed), the frontmatter second.
func issueOf(ws string, idx *store.Index, path string) int {
	if entry, ok := idx.FindByFile(fname.Relative(ws, path)); ok && entry.Issue > 0 {
		return entry.Issue
	}
	return parseFile(path).Issue
}

// newestArticle returns the most recently touched article outside drafts/,
// which is what "publish again" almost always means once drafts/ ran dry.
func newestArticle(ws string, cfg *config.Config) string {
	var best string
	var bestTime time.Time
	for _, dir := range []string{cfg.PostsDir(ws), cfg.ClosedDir(ws)} {
		for _, p := range markdownFiles(dir) {
			st, err := os.Stat(p)
			if err != nil {
				continue
			}
			if st.ModTime().After(bestTime) {
				best, bestTime = p, st.ModTime()
			}
		}
	}
	if best == "" {
		return ""
	}
	return fname.Relative(ws, best)
}

// ensureLabels makes sure every label the post needs exists. A missing label is
// created automatically and reported: Gmeek silently skips issues whose labels
// do not exist, so failing here is not an option — but creating quietly is not
// either.
func (a *App) ensureLabels(ctx context.Context, c *gh.Client, owner, name string, want []string) error {
	if len(want) == 0 {
		return nil
	}
	labels, err := c.Labels(ctx, owner, name)
	if err != nil {
		a.IO.Warnf("无法读取仓库 label，跳过检查: %v", err)
		return nil
	}
	have := map[string]bool{}
	usedColors := make([]string, 0, len(labels))
	for _, l := range labels {
		have[l.Name] = true
		usedColors = append(usedColors, l.Color)
	}
	var created []string
	for _, w := range want {
		if w == "" || have[w] {
			continue
		}
		color := newLabelColor(usedColors)
		if a.DryRun {
			a.IO.Step("[dry-run] 将创建缺失的标签: %s（颜色 #%s）", w, color)
			created = append(created, fmt.Sprintf("%s（#%s）", w, color))
			usedColors = append(usedColors, color)
			continue
		}
		if _, err := c.Post(ctx, "/repos/"+owner+"/"+name+"/labels",
			map[string]string{"name": w, "color": color}, nil); err != nil {
			// 422 = already exists (race or case difference): harmless.
			var ge *gh.Error
			if asError(err, &ge) && ge.Status == 422 {
				have[w] = true
				continue
			}
			return gh.LocalError("到仓库 Issues → Labels 手动建，或确认 token 有 Issues: Read and write",
				"创建标签 %s 失败: %v", w, err)
		}
		have[w] = true
		usedColors = append(usedColors, color)
		created = append(created, fmt.Sprintf("%s（#%s）", w, color))
	}
	if len(created) > 0 {
		a.IO.Warnf("仓库里原本没有这些标签，已自动创建: %s（颜色随机分配，可在网页改）",
			strings.Join(created, "、"))
	}
	return nil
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

// setLabels writes the whole label list back in the canonical [a, b] form, so
// the local file agrees with what the remote issue now says. A file that
// expresses its labels as tags/categories is left alone: adding a second
// vocabulary on top of it would duplicate every entry on the next parse.
func setLabels(content string, labels []string) string {
	value := "[" + strings.Join(labels, ", ") + "]"
	switch {
	case frontmatterHasKey(content, "labels"), frontmatterHasKey(content, "label"):
		return setField(content, "labels", value)
	case frontmatterHasKey(content, "tags"), frontmatterHasKey(content, "categories"),
		frontmatterHasKey(content, "category"):
		return content
	}
	return setField(content, "labels", value)
}

// frontmatterHasKey reports whether the leading --- block declares key.
func frontmatterHasKey(content, key string) bool {
	lines := strings.Split(content, "\n")
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	if start >= len(lines) || strings.TrimSpace(lines[start]) != "---" {
		return false
	}
	for j := start + 1; j < len(lines); j++ {
		line := strings.TrimSpace(lines[j])
		if line == "---" {
			return false
		}
		if strings.HasPrefix(strings.ToLower(line), key+":") {
			return true
		}
	}
	return false
}

// setField rewrites one scalar in the frontmatter, adding the key (or the
// whole block) when absent. Used for state, which decides the directory on the
// next read.
func setField(content, key, value string) string {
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
			prefix := key + ":"
			for j := start + 1; j < end; j++ {
				if strings.HasPrefix(strings.TrimSpace(strings.ToLower(lines[j])), prefix) {
					lines[j] = key + ": " + value
					return strings.Join(lines, "\n")
				}
			}
			out := append([]string{}, lines[:end]...)
			out = append(out, key+": "+value)
			out = append(out, lines[end:]...)
			return strings.Join(out, "\n")
		}
	}
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString(key + ": " + value + "\n")
	b.WriteString("---\n\n")
	b.WriteString(strings.TrimLeft(content, "\n"))
	return b.String()
}
