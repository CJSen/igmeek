package cmd

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/CJSen/igmeek/internal/gh"
)

func (a *App) newBuildCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "build",
		Short: "手动全局重建并等待结果",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, cfg, err := a.workspace()
			if err != nil {
				return err
			}
			c, err := a.github()
			if err != nil {
				return err
			}
			owner, name, err := a.ownerRepo(cfg)
			if err != nil {
				return err
			}
			if a.DryRun {
				a.IO.Step("[dry-run] 将触发 %s/%s 的 workflow_dispatch", owner, name)
				return nil
			}
			run, err := a.dispatchAndWait(cmd.Context(), c, owner, name, cfg)
			if err != nil {
				return err
			}
			a.IO.Emit(run, func() {
				if run == nil {
					a.IO.Println("已触发构建（未等待）")
					return
				}
				a.IO.Printf("构建成功: %s\n", run.HTMLURL)
			})
			return nil
		},
	}
}

// dispatchAndWait triggers a workflow_dispatch build and follows the run. It is
// the only place igmeek starts a build: management commands just remind.
func (a *App) dispatchAndWait(ctx context.Context, c *gh.Client, owner, name string, cfg interface{ Branch() string }) (*gh.Run, error) {
	wf, err := c.PickWorkflow(ctx, owner, name)
	if err != nil {
		return nil, err
	}
	t0, err := c.Dispatch(ctx, owner, name, wf.Path, cfg.Branch())
	if err != nil {
		return nil, err
	}
	a.IO.Step("✓ 已触发构建（%s，ref=%s）", wf.Path, cfg.Branch())
	// dispatch returns 204 with no run id; the run is found by timestamp.
	return a.waitForRun(ctx, c, owner, name, "workflow_dispatch", t0)
}

// waitForRun polls by creation time, never by "newest run", which would report
// someone else's build as ours under concurrency.
func (a *App) waitForRun(ctx context.Context, c *gh.Client, owner, name, event string, since time.Time) (*gh.Run, error) {
	if a.NoWait {
		return nil, nil
	}
	timeout := a.timeout()
	deadline := time.Now().Add(timeout)
	var run *gh.Run
	wait := 8 * time.Second

	for {
		select {
		case <-ctx.Done():
			return run, ctx.Err()
		case <-time.After(wait):
		}
		wait = 15 * time.Second

		if run == nil {
			r, err := c.FindRun(ctx, owner, name, event, since)
			if err == nil && r != nil {
				run = r
				a.IO.Step("· 已定位构建: %s", r.HTMLURL)
			}
		} else {
			cur, err := c.Run(ctx, owner, name, run.ID)
			if err == nil {
				run = cur
				if cur.Status == "completed" {
					if cur.Conclusion == "success" {
						return cur, nil
					}
					return cur, &gh.Error{
						Kind:    gh.KindServer,
						Message: fmt.Sprintf("构建失败（%s）", cur.Conclusion),
						Hint:    "打开 " + cur.HTMLURL + " 看 Actions 日志：失败发生在 Action 内的 Python，没有状态码可翻译，igmeek 只报结论",
					}
				}
			}
		}

		if time.Now().After(deadline) {
			hint := "构建仍在进行，稍后到仓库 Actions 页面查看"
			if run != nil {
				hint = run.HTMLURL
			}
			return run, &gh.Error{
				Kind:    gh.KindServer,
				Message: fmt.Sprintf("等待构建超时（%s）", timeout),
				Hint:    hint,
			}
		}
		if run == nil {
			a.IO.Step("· 等待构建启动…")
		} else {
			a.IO.Step("· 构建中（%s）…", run.Status)
		}
	}
}

// remindBuild is the shared tail of every management command. They used to
// dispatch a build; that is what gets accounts rate-limited, so now they only
// say what changed and what to run instead. --no-wait no longer has anything
// to suppress here.
func (a *App) remindBuild() {
	a.IO.Step("· 未触发构建：远端已改，站点仍是旧的。要更新执行 igmeek build（或到仓库 Actions 手动 Run workflow）")
}
