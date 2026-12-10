package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/CJSen/igmeek/internal/auth"
	"github.com/CJSen/igmeek/internal/config"
	"github.com/CJSen/igmeek/internal/gh"
	"github.com/CJSen/igmeek/internal/store"
	"github.com/CJSen/igmeek/internal/ui"
)

// Version is injected by the release build.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

type App struct {
	IO *ui.Printer

	Workdir      string
	RepoOverride string
	JSON         bool
	DryRun       bool
	Yes          bool
	NoWait       bool
	Verbose      bool
	Timeout      int

	ws     string
	cfg    *config.Config
	client *gh.Client
	cred   auth.Credential
}

func Execute() error {
	app := &App{IO: ui.New()}
	root := app.root()
	if err := root.Execute(); err != nil {
		app.report(err)
		return err
	}
	return nil
}

// ExitCode maps failure kinds onto stable shell codes so scripts can branch.
func ExitCode(err error) int {
	var e *gh.Error
	if !errors.As(err, &e) {
		return 1
	}
	switch e.Kind {
	case gh.KindLocal:
		return 2
	case gh.KindAuth:
		return 3
	case gh.KindPermission:
		return 4
	case gh.KindRateLimit:
		return 5
	case gh.KindNotFound:
		return 6
	}
	return 1
}

func (a *App) root() *cobra.Command {
	root := &cobra.Command{
		Use:   "igmeek",
		Short: "Gmeek 的 GitHub 适配层：校验 → 发布 → 触发构建 → 告诉你成没成",
		Long: `igmeek 把一篇 markdown 发到一个 Gmeek 站点仓库的 issue，并等构建结果。

三条立场：不做编辑器（调用 $EDITOR）、不碰本地 git（全程 GitHub API）、
不做自动发布（必须手动触发，规避账号风控）。`,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("未知命令 %q", args[0])
			}
			cmd.Help()
			a.printSummary()
			return nil
		},
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			a.IO.JSON = a.JSON
			a.IO.Verbose = a.Verbose
			return nil
		},
	}

	pf := root.PersistentFlags()
	pf.StringVarP(&a.Workdir, "directory", "C", "", "指定工作区目录（默认从当前目录向上找 igmeek.toml）")
	pf.StringVar(&a.RepoOverride, "repo", "", "覆盖 igmeek.toml 里的站点仓库（owner/name）")
	pf.BoolVar(&a.JSON, "json", false, "机器可读输出")
	pf.BoolVar(&a.DryRun, "dry-run", false, "只打印将执行的动作，不写任何东西")
	pf.BoolVar(&a.Yes, "yes", false, "跳过所有交互确认")
	pf.BoolVar(&a.NoWait, "no-wait", false, "触发构建后立即返回，不等结果")
	pf.BoolVar(&a.Verbose, "verbose", false, "打印每个 HTTP 请求")
	pf.IntVar(&a.Timeout, "timeout", 180, "等待构建超时（秒）")

	root.AddCommand(
		a.newVersionCmd(),
		a.newLoginCmd(),
		a.newLogoutCmd(),
		a.newWhoamiCmd(),
		a.newInitCmd(),
		a.newDoctorCmd(),
		a.newNewCmd(),
		a.newPublishCmd(),
		a.newListCmd(),
		a.newPullCmd(),
		a.newCloseCmd(),
		a.newReopenCmd(),
		a.newPinCmd(false),
		a.newPinCmd(true),
		a.newLabelCmd(),
		a.newBuildCmd(),
	)
	return root
}

func (a *App) report(err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	var e *gh.Error
	if errors.As(err, &e) {
		if a.JSON {
			a.IO.EmitJSON(map[string]any{"error": e})
			return
		}
		a.IO.Errorf("%s", e.Error())
		if e.Hint != "" {
			fmt.Fprintf(a.IO.Err, "  → %s\n", e.Hint)
		}
		return
	}
	if a.JSON {
		a.IO.EmitJSON(map[string]any{"error": map[string]string{"kind": "internal", "message": err.Error()}})
		return
	}
	a.IO.Errorf("%v", err)
}

// workspace resolves the working directory and its config.
func (a *App) workspace() (string, *config.Config, error) {
	if a.ws != "" && a.cfg != nil {
		return a.ws, a.cfg, nil
	}
	start := a.Workdir
	if start == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", nil, err
		}
		start = cwd
	}
	ws, err := config.FindWorkspace(start)
	if err != nil {
		return "", nil, err
	}
	cfg, err := config.Load(ws)
	if err != nil {
		return "", nil, err
	}
	if a.RepoOverride != "" {
		cfg.Site.Repo = a.RepoOverride
	}
	a.ws, a.cfg = ws, cfg
	return ws, cfg, nil
}

func (a *App) ownerRepo(cfg *config.Config) (string, string, error) {
	if a.RepoOverride != "" {
		cfg.Site.Repo = a.RepoOverride
	}
	return cfg.OwnerRepo()
}

// github returns a client with the resolved token, or an error that says how to
// fix it. Nothing here ever asks the user to install another binary.
func (a *App) github() (*gh.Client, error) {
	if a.client != nil {
		return a.client, nil
	}
	cred, err := auth.Resolve()
	if err != nil {
		return nil, &gh.Error{
			Kind:    gh.KindAuth,
			Message: err.Error(),
			Hint:    "运行 igmeek login 粘贴 fine-grained PAT（需 Contents / Issues / Actions 三项 Read and write）",
		}
	}
	a.cred = cred
	c := gh.New(cred.Token)
	if a.Verbose {
		c.SetVerbose(a.IO.Debugf)
	}
	a.client = c
	return c, nil
}

func (a *App) stateDir(ws string, cfg *config.Config) string {
	return cfg.StateDir(ws)
}

// waitProgress reports build polling without spamming.
func (a *App) waitProgress(format string, args ...any) {
	a.IO.Step(format, args...)
}

func (a *App) printSummary() {
	ws, cfg, err := a.workspace()
	if err != nil {
		return
	}
	idx, _ := store.LoadIndex(cfg.StateDir(ws))
	drafts := countMarkdown(cfg.DraftsDir(ws))
	fmt.Fprintf(a.IO.Err, "\n工作区: %s\n", ws)
	fmt.Fprintf(a.IO.Err, "站点:   %s  (%s)\n", cfg.Site.Repo, cfg.SiteURL())
	fmt.Fprintf(a.IO.Err, "草稿:   %d 篇    已发布记录: %d 条\n", drafts, len(idx.Posts))
	fmt.Fprintf(a.IO.Err, "\n下一步: igmeek new \"标题\"  或  igmeek list\n")
}

func countMarkdown(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && hasSuffix(e.Name(), ".md") {
			n++
		}
	}
	return n
}

func hasSuffix(s, suffix string) bool {
	return len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix
}

func (a *App) timeout() time.Duration {
	secs := a.Timeout
	if secs <= 0 {
		secs = 180
	}
	return time.Duration(secs) * time.Second
}

// asError is errors.As with a call shape that reads better in if-statements.
func asError(err error, target any) bool { return errors.As(err, target) }
