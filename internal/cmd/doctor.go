package cmd

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CJSen/igmeek/internal/auth"
	"github.com/CJSen/igmeek/internal/config"
	"github.com/CJSen/igmeek/internal/fname"
	"github.com/CJSen/igmeek/internal/gh"
	"github.com/CJSen/igmeek/internal/store"
)

type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok | warn | fail | skip
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

const (
	statusOK   = "ok"
	statusWarn = "warn"
	statusFail = "fail"
	statusSkip = "skip"
)

func (a *App) newDoctorCmd() *cobra.Command {
	var fix, probeImage bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "站点体检 9 项",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws, cfg, err := a.workspace()
			if err != nil {
				return err
			}
			checks, err := a.runDoctor(cmd.Context(), ws, cfg, probeImage)
			if err != nil {
				return err
			}
			if fix {
				checks = a.applyFixes(cmd.Context(), ws, cfg, checks)
			}
			a.printChecks(checks)
			return firstFailure(checks)
		},
	}
	cmd.Flags().BoolVar(&fix, "fix", false, "修可自动修的问题（创建缺失的 label）")
	cmd.Flags().BoolVar(&probeImage, "probe-image", false, "真传一张 1×1 图验证附件通道（会消耗一次上传额度）")
	return cmd
}

func (a *App) runDoctor(ctx context.Context, ws string, cfg *config.Config, probeImage bool) ([]Check, error) {
	var checks []Check
	add := func(name, status, detail, hint string) {
		checks = append(checks, Check{Name: name, Status: status, Detail: detail, Hint: hint})
	}

	// ⑨ runs first because it needs no network: a workspace holding two copies
	// of one post is broken no matter what the repo says. Normalizing is safe
	// (identical bodies are dropped, moves are reversible), so whatever is left
	// here is a genuine conflict only a human can settle.
	a.normalizeLayout(ws, cfg)
	postFiles := markdownFiles(cfg.PostsDir(ws))
	closedFiles := markdownFiles(cfg.ClosedDir(ws))
	var draftsWithIssue []string
	for _, p := range markdownFiles(cfg.DraftsDir(ws)) {
		doc := parseFile(p)
		// An open issue without labels is *supposed* to live in drafts/, so it
		// is not a problem. A draft that has labels, or is closed, should have
		// been moved already: whatever is left is a body conflict.
		if doc.Issue > 0 && (len(doc.Labels) > 0 || strings.EqualFold(doc.State, "closed")) {
			draftsWithIssue = append(draftsWithIssue, fname.Relative(ws, p))
		}
	}
	dups := issueDuplicates(cfg.PostsDir(ws), cfg.ClosedDir(ws), cfg.DraftsDir(ws))
	var orphans []string
	if idx, err := a.index(ws, cfg); err == nil && idx != nil {
		for _, e := range idx.Posts {
			if e.File == "" || !fileExists(filepath.Join(ws, filepath.FromSlash(e.File))) {
				orphans = append(orphans, "#"+strconv.Itoa(e.Issue))
			}
		}
	}
	switch {
	case len(draftsWithIssue) > 0:
		add("⑨ 本地文件一致性", statusFail,
			"草稿区还有已发布/已下架的文件: "+strings.Join(draftsWithIssue, "、"),
			"它们与目标目录里的副本正文不同，无法判断哪份是新版：比对后删掉一份，或把它当作新草稿重新写标题")
	case len(dups) > 0:
		add("⑨ 本地文件一致性", statusFail, "同一 issue 存在多个文件: "+strings.Join(dups, "；"),
			"保留较新的一份，删掉另一个；文件名前缀就是 issue 号，可直接对照 igmeek list")
	case len(orphans) > 0:
		add("⑨ 本地文件一致性", statusWarn, "索引指向不存在的文件: "+strings.Join(orphans, "、"),
			"跑 igmeek doctor --fix 清理，或 igmeek pull 重建；文件名本身带 issue 号，索引丢了也能找回")
	default:
		add("⑨ 本地文件一致性", statusOK,
			fmt.Sprintf("%d 篇已发布 + %d 篇已下架，每篇恰好一个文件", len(postFiles), len(closedFiles)), "")
	}

	c, err := a.github()
	if err != nil {
		add("token", statusFail, err.Error(), "运行 igmeek login 粘贴 fine-grained PAT")
		return checks, nil
	}
	owner, name, err := a.ownerRepo(cfg)
	if err != nil {
		add("配置", statusFail, err.Error(), "igmeek.toml 的 site.repo 应为 owner/name")
		return checks, nil
	}
	repoKey := owner + "/" + name

	me, meErr := c.Me(ctx)
	if meErr != nil {
		add("① token 有效性", statusFail, "GET /user 失败", hintOf(meErr))
		return checks, nil
	}

	repo, repoErr := c.Repo(ctx, owner, name)
	if repoErr != nil {
		add("⑦ REST 可达", statusFail, "GET /repos/"+repoKey+" 失败", hintOf(repoErr))
		return checks, nil
	}
	add("⑦ REST 可达", statusOK, fmt.Sprintf("GET /repos/%s 返回 200%s", repoKey, quotaNote(c)), "")

	// ① template trio
	var missing []string
	if !c.FileExists(ctx, owner, name, "config.json") {
		missing = append(missing, "config.json")
	}
	if !c.FileExists(ctx, owner, name, "docs") {
		missing = append(missing, "docs/")
	}
	workflow, wfErr := c.PickWorkflow(ctx, owner, name)
	workflowPath := ""
	if wfErr != nil || workflow == nil {
		missing = append(missing, ".github/workflows/Gmeek.yml")
	} else {
		workflowPath = workflow.Path
	}
	if len(missing) > 0 {
		add("① 模板三件套", statusFail, "缺少 "+strings.Join(missing, "、"), "这不是 Gmeek 站点：改用 Gmeek 模板仓库，或检查分支是否为默认分支")
	} else {
		add("① 模板三件套", statusOK, "config.json / docs/ / "+workflowPath+" 均存在", "")
	}

	// ② Pages source
	if pages, err := c.Pages(ctx, owner, name); err != nil {
		add("② Pages 源", statusWarn, "无法读取 Pages 配置", "到 Settings → Pages 确认 Source 为 GitHub Actions")
	} else if pages.BuildType == "workflow" {
		add("② Pages 源", statusOK, "Source 为 GitHub Actions", "")
	} else {
		add("② Pages 源", statusWarn, "Source 不是 GitHub Actions（当前 "+pages.BuildType+"）", "到 Settings → Pages 改成 GitHub Actions，igmeek 不代改")
	}

	// ③ token permissions. Fine-grained write scopes cannot be pre-flighted;
	// saying so is the honest answer.
	if repo.Permissions.CanWrite() {
		add("③ 权限", statusOK, fmt.Sprintf("token 有效（%s），仓库写权限已确认；Actions 写权限将在首次 dispatch 时确认", me.Login), "")
	} else {
		add("③ 权限", statusFail, "token 对该仓库没有写权限", "fine-grained token 的 Repository access 必须包含 "+repoKey+"，并勾 Contents/Issues/Actions: Read and write")
	}

	// ④ owner
	if strings.EqualFold(repo.Owner.Login, me.Login) {
		add("④ owner 判定", statusOK, "当前账号即仓库 owner", "")
	} else {
		add("④ owner 判定", statusFail, fmt.Sprintf("账号 %s ≠ 仓库 owner %s", me.Login, repo.Owner.Login), "Gmeek workflow 有 if: owner.id == sender.id，协作者触发的构建会被静默跳过")
	}

	// ⑤ labels
	labels, labelErr := c.Labels(ctx, owner, name)
	if labelErr != nil {
		add("⑤ label 集合", statusWarn, "无法读取仓库 label", hintOf(labelErr))
	} else {
		have := map[string]bool{}
		for _, l := range labels {
			have[l.Name] = true
		}
		var miss []string
		for _, want := range cfg.Publish.DefaultLabels {
			if !have[want] {
				miss = append(miss, want)
			}
		}
		if len(miss) == 0 {
			add("⑤ label 集合", statusOK, fmt.Sprintf("默认标签齐全（%s）", strings.Join(cfg.Publish.DefaultLabels, "、")), "")
		} else {
			add("⑤ label 集合", statusWarn, "仓库缺少标签: "+strings.Join(miss, "、"), "跑 igmeek doctor --fix 创建，或到网页手动建；缺 label 的 issue 会被 Gmeek 跳过")
		}
	}

	// ⑥ workflow_dispatch
	if workflowPath == "" {
		add("⑥ workflow_dispatch", statusSkip, "未找到构建 workflow", "先修复①")
	} else if ok, err := c.WorkflowSupportsDispatch(ctx, owner, name, workflowPath); err != nil {
		add("⑥ workflow_dispatch", statusWarn, "无法读取 workflow 内容", hintOf(err))
	} else if ok {
		add("⑥ workflow_dispatch", statusOK, workflowPath+" 含 workflow_dispatch", "")
	} else {
		add("⑥ workflow_dispatch", statusFail, workflowPath+" 没有 workflow_dispatch 触发器", "手动加 on: workflow_dispatch（igmeek 绝不代改 workflow）")
	}

	// ⑧ attachment channel. A static judgement by default; --probe-image burns
	// one real upload to prove it.
	stateDir := cfg.StateDir(ws)
	images, _ := store.LoadImages(stateDir)
	history := 0
	if images != nil {
		history = len(images.Repos[repoKey])
	}
	if probeImage {
		if err := a.probeImageUpload(ctx, c, repo.ID); err != nil {
			add("⑧ 附件通道", statusFail, "探针上传失败: "+err.Error(), hintOf(err))
		} else {
			add("⑧ 附件通道", statusOK, "探针上传成功（1×1 PNG 已进附件存储）", "")
		}
	} else if !repo.Permissions.CanWrite() {
		add("⑧ 附件通道", statusWarn, "无写权限，附件上传必失败（该端点无权限时返回 404）", "修好③之后再用 --probe-image 验证")
	} else if history > 0 {
		add("⑧ 附件通道", statusOK, fmt.Sprintf("静态判断可用（本仓库已有 %d 条成功上传记录）", history), "")
	} else {
		add("⑧ 附件通道", statusWarn, "没有上传历史，静态判断无法证明可用", "跑一次 igmeek doctor --probe-image（会消耗一次上传额度）")
	}

	if note := auth.SourceNote(a.cred.Source); note != "" {
		add("说明", statusOK, note, "")
	}
	return checks, nil
}

func (a *App) printChecks(checks []Check) {
	a.IO.Emit(map[string]any{"checks": checks}, func() {
		rows := make([][]string, 0, len(checks))
		for _, c := range checks {
			rows = append(rows, []string{symbol(c.Status), c.Name, c.Detail})
		}
		a.IO.Table([]string{"", "项目", "结果"}, rows)
		for _, c := range checks {
			if c.Hint != "" && c.Status != statusOK {
				fmt.Fprintf(a.IO.Out, "\n%s → %s\n", c.Name, c.Hint)
			}
		}
	})
}

func symbol(status string) string {
	switch status {
	case statusOK:
		return "✓"
	case statusWarn:
		return "!"
	case statusFail:
		return "✗"
	default:
		return "-"
	}
}

func firstFailure(checks []Check) error {
	var names []string
	for _, c := range checks {
		if c.Status == statusFail {
			names = append(names, c.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	return &gh.Error{
		Kind:    gh.KindLocal,
		Message: "体检未通过: " + strings.Join(names, "、"),
		Hint:    "按上面的箭头提示逐项修复后重跑 igmeek doctor",
	}
}

func (a *App) applyFixes(ctx context.Context, ws string, cfg *config.Config, checks []Check) []Check {
	// ⑨ with only stale index entries is repairable: the files are the truth.
	for i, ch := range checks {
		if ch.Name != "⑨ 本地文件一致性" || ch.Status != statusWarn {
			continue
		}
		idx, err := store.LoadIndex(cfg.StateDir(ws))
		if err != nil {
			continue
		}
		kept := idx.Posts[:0]
		removed := 0
		for _, e := range idx.Posts {
			if e.File == "" || !fileExists(filepath.Join(ws, filepath.FromSlash(e.File))) {
				removed++
				continue
			}
			kept = append(kept, e)
		}
		idx.Posts = kept
		if removed == 0 {
			continue
		}
		if a.DryRun {
			checks[i] = Check{Name: ch.Name, Status: statusOK, Detail: fmt.Sprintf("[dry-run] 将清理 %d 条失效索引", removed)}
			continue
		}
		if err := idx.Save(); err == nil {
			checks[i] = Check{Name: ch.Name, Status: statusOK, Detail: fmt.Sprintf("已清理 %d 条失效索引", removed)}
		}
	}

	c, err := a.github()
	if err != nil {
		return checks
	}
	owner, name, err := a.ownerRepo(cfg)
	if err != nil {
		return checks
	}
	for i, ch := range checks {
		if ch.Name != "⑤ label 集合" || ch.Status != statusWarn {
			continue
		}
		labels, err := c.Labels(ctx, owner, name)
		if err != nil {
			continue
		}
		have := map[string]bool{}
		usedColors := make([]string, 0, len(labels))
		for _, l := range labels {
			have[l.Name] = true
			usedColors = append(usedColors, l.Color)
		}
		var created []string
		for _, want := range cfg.Publish.DefaultLabels {
			if have[want] {
				continue
			}
			color := newLabelColor(usedColors)
			if a.DryRun {
				created = append(created, fmt.Sprintf("%s（#%s，dry-run）", want, color))
				usedColors = append(usedColors, color)
				continue
			}
			if _, err := c.Post(ctx, "/repos/"+owner+"/"+name+"/labels",
				map[string]string{"name": want, "color": color}, nil); err != nil {
				continue
			}
			usedColors = append(usedColors, color)
			created = append(created, fmt.Sprintf("%s（#%s）", want, color))
		}
		if len(created) > 0 {
			checks[i] = Check{Name: ch.Name, Status: statusOK, Detail: "已创建标签: " + strings.Join(created, "、")}
		}
	}
	return checks
}

// onePixelPNG is a 1×1 transparent PNG.
const onePixelPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func (a *App) probeImageUpload(ctx context.Context, c *gh.Client, repoID int64) error {
	dir, err := os.MkdirTemp("", "igmeek-probe")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "igmeek-probe.png")
	data, err := base64.StdEncoding.DecodeString(onePixelPNG)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	_, err = c.UploadAsset(ctx, repoID, path, "image/png")
	return err
}

func hintOf(err error) string {
	var e *gh.Error
	if ok := asError(err, &e); ok && e.Hint != "" {
		return e.Hint
	}
	return ""
}

func quotaNote(c *gh.Client) string {
	if r := c.Remaining(); r >= 0 {
		return fmt.Sprintf("（剩余配额 %d）", r)
	}
	return ""
}
