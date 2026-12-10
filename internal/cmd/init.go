package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CJSen/igmeek/internal/auth"
	"github.com/CJSen/igmeek/internal/config"
	"github.com/CJSen/igmeek/internal/gh"
)

func (a *App) newInitCmd() *cobra.Command {
	var noDoctor, forcePull, noPull bool
	cmd := &cobra.Command{
		Use:   "init [dir]",
		Short: "绑定站点仓库、体检、生成 igmeek.toml",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := "."
			if len(args) == 1 {
				dir = args[0]
			}
			abs, err := filepath.Abs(dir)
			if err != nil {
				return err
			}
			return a.runInit(cmd.Context(), abs, noDoctor, forcePull, noPull)
		},
	}
	cmd.Flags().BoolVar(&noDoctor, "no-doctor", false, "跳过首次体检")
	cmd.Flags().BoolVar(&forcePull, "pull", false, "强制拉取历史文章")
	cmd.Flags().BoolVar(&noPull, "no-pull", false, "不拉取历史文章")
	return cmd
}

type initReport struct {
	Workspace string   `json:"workspace"`
	Repo      string   `json:"repo"`
	SiteURL   string   `json:"site_url"`
	Branch    string   `json:"branch"`
	Login     string   `json:"login"`
	Pulled    int      `json:"pulled"`
	NextSteps []string `json:"next_steps"`
}

func (a *App) runInit(ctx context.Context, dir string, noDoctor, forcePull, noPull bool) error {
	ws := dir
	if _, err := os.Stat(filepath.Join(ws, config.FileName)); err == nil {
		loaded, err := config.Load(ws)
		if err != nil {
			return err
		}
		a.cfg = loaded
	}
	cfg := a.cfg
	if cfg == nil {
		cfg = config.Default()
		a.cfg = cfg
	}
	a.ws = ws

	// 1. Which repo.
	repoSpec := a.RepoOverride
	if repoSpec == "" {
		repoSpec = cfg.Site.Repo
	}
	if repoSpec == "" {
		if a.Yes {
			return gh.LocalError("非交互模式必须给出仓库", "缺少 --repo owner/name")
		}
		answer, err := a.IO.Ask("站点仓库（owner/name）")
		if err != nil || answer == "" {
			return gh.LocalError("仓库是必填项", "没有输入仓库")
		}
		repoSpec = answer
	}
	cfg.Site.Repo = repoSpec
	owner, name, err := cfg.OwnerRepo()
	if err != nil {
		return gh.LocalError("格式应为 owner/name", "%v", err)
	}

	c, err := a.github()
	if err != nil {
		a.printTokenGuide()
		return err
	}

	// 2. Exists, visible, and actually a Gmeek site. init never writes remotely.
	repo, err := c.Repo(ctx, owner, name)
	if err != nil {
		return err
	}
	a.IO.Step("✓ 仓库可达: %s", repo.FullName)

	workflow, wfErr := c.PickWorkflow(ctx, owner, name)
	var missing []string
	if !c.FileExists(ctx, owner, name, "config.json") {
		missing = append(missing, "config.json")
	}
	if !c.FileExists(ctx, owner, name, "docs") {
		missing = append(missing, "docs/")
	}
	if wfErr != nil || workflow == nil {
		missing = append(missing, ".github/workflows/Gmeek.yml")
	}
	if len(missing) > 0 {
		return &gh.Error{
			Kind:    gh.KindValidation,
			Message: "这不是 Gmeek 站点，缺少: " + strings.Join(missing, "、"),
			Hint:    "换成 Gmeek 模板仓库，或到 Gmeek 仓库用模板新建一个；也可以加 --repo 换仓库后重试",
		}
	}
	a.IO.Step("✓ Gmeek 模板三件套齐全（%s）", workflow.Path)

	// 3. Identity and permission.
	me, err := c.Me(ctx)
	if err != nil {
		return err
	}
	if note := auth.SourceNote(a.cred.Source); note != "" {
		a.IO.Step("· %s", note)
	}
	if !repo.Permissions.CanWrite() {
		return &gh.Error{
			Kind:    gh.KindPermission,
			Message: "token 对 " + repo.FullName + " 没有写权限",
			Hint:    "fine-grained token 的 Repository access 必须包含该仓库，并勾 Contents / Issues / Actions: Read and write",
		}
	}
	if !strings.EqualFold(repo.Owner.Login, me.Login) {
		a.IO.Warnf("当前账号 %s 不是仓库 owner（%s）：能建成功，但 Gmeek 的 workflow 会静默跳过协作者触发的构建", me.Login, repo.Owner.Login)
	}
	a.IO.Step("✓ 身份确认: %s（已验证 token 有效、可访问 %s）", me.Login, repo.FullName)

	// 4. Pages source: report only, never change it.
	if pages, err := c.Pages(ctx, owner, name); err != nil {
		a.IO.Step("· Pages 未启用或不可读，请到 Settings → Pages 确认 Source 为 GitHub Actions")
	} else if pages.BuildType != "workflow" {
		a.IO.Warnf("Pages Source 不是 GitHub Actions（当前 %s），构建产物可能不会发布", pages.BuildType)
	} else {
		a.IO.Step("✓ Pages Source: GitHub Actions")
	}

	// 5. Site profile.
	if _, content, err := c.FileContents(ctx, owner, name, "config.json"); err == nil {
		var profile map[string]any
		if json.Unmarshal([]byte(content), &profile) == nil {
			if title, ok := profile["title"].(string); ok && title != "" {
				a.IO.Step("✓ 站点标题: %s", title)
			}
		}
	}
	if cfg.Site.Branch == "" {
		cfg.Site.Branch = repo.DefaultBranch
	}
	if cfg.Site.URL == "" {
		cfg.Site.URL = cfg.SiteURL()
	}
	if cfg.Site.Author == "" {
		cfg.Site.Author = repo.Owner.Login
	}

	// 6. Local workspace. Existing directories are left alone.
	for _, d := range []string{cfg.DraftsDir(ws), cfg.PostsDir(ws), cfg.ImagesDir(ws), cfg.StateDir(ws)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return gh.LocalError("检查目录权限", "创建 %s 失败: %v", d, err)
		}
	}
	if err := ensureGitignore(ws); err != nil {
		a.IO.Warnf("写入 .gitignore 失败: %v", err)
	}
	if !a.DryRun {
		if err := cfg.Save(ws); err != nil {
			return gh.LocalError("检查目录权限", "写入 igmeek.toml 失败: %v", err)
		}
	}
	a.IO.Step("✓ 工作区已就绪: %s", ws)

	// 7. Editor integration, best effort.
	if err := ensureVSCodeSettings(ws, cfg.Paths.Images); err != nil {
		a.IO.Warnf("写入 .vscode/settings.json 失败: %v", err)
	} else {
		a.IO.Step("· 已配置 VS Code 粘贴图片落点: %s/", cfg.Paths.Images)
	}

	// 8. History.
	pulled := 0
	shouldPull := !noPull && !a.Yes && !a.JSON
	if forcePull {
		shouldPull = true
	}
	if shouldPull && !noPull {
		shouldPull = a.IO.Confirm("拉取站点已有文章到 posts/ ?", a.Yes)
	}
	if shouldPull {
		stats, err := a.pullAll(ctx, ws, cfg, pullOptions{force: false})
		if err != nil {
			a.IO.Warnf("拉取历史文章失败（不阻断 init）: %v", err)
		} else {
			pulled = stats.Written
			a.IO.Step("✓ 已拉取 %d 篇（跳过 %d 篇本地已存在）", stats.Written, stats.Skipped)
		}
	}

	report := initReport{
		Workspace: ws,
		Repo:      repo.FullName,
		SiteURL:   cfg.SiteURL(),
		Branch:    cfg.Branch(),
		Login:     me.Login,
		Pulled:    pulled,
		NextSteps: []string{`igmeek new "我的第一篇"`, "igmeek publish", "igmeek list"},
	}

	// 9. First checkup.
	if !noDoctor {
		checks, err := a.runDoctor(ctx, ws, cfg, false)
		if err == nil {
			a.printChecks(checks)
		}
	}

	a.IO.Emit(report, func() {
		a.IO.Printf("\n工作区: %s\n站点:   %s\n", report.Workspace, report.SiteURL)
		a.IO.Println("下一步: igmeek new \"标题\"")
	})
	return nil
}

func (a *App) printTokenGuide() {
	a.IO.Step("%s", tokenGuide)
}

// ensureGitignore appends .igmeek/ once.
func ensureGitignore(ws string) error {
	path := filepath.Join(ws, ".gitignore")
	content, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if strings.Contains(string(content), ".igmeek/") {
		return nil
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if len(content) > 0 && !strings.HasSuffix(string(content), "\n") {
		if _, err := f.WriteString("\n"); err != nil {
			return err
		}
	}
	_, err = f.WriteString(".igmeek/\n")
	return err
}

// ensureVSCodeSettings points image paste at the workspace images directory,
// which is the one thing that makes "paste a screenshot" land in the right place.
func ensureVSCodeSettings(ws, imagesRel string) error {
	dir := filepath.Join(ws, ".vscode")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, "settings.json")
	settings := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &settings)
	}
	dest, ok := settings["markdown.copyFiles.destination"].(map[string]any)
	if !ok {
		dest = map[string]any{}
	}
	if _, exists := dest["**/*"]; !exists {
		dest["**/*"] = imagesRel + "/${fileName}"
	}
	settings["markdown.copyFiles.destination"] = dest
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
