package cmd

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CJSen/igmeek/internal/gh"
	"github.com/CJSen/igmeek/internal/store"
)

func (a *App) newCloseCmd() *cobra.Command {
	return a.newStateCmd("close", "下架（关闭 issue）并触发构建", "closed")
}

func (a *App) newReopenCmd() *cobra.Command {
	return a.newStateCmd("reopen", "重新上线（打开 issue）并触发构建", "open")
}

func (a *App) newStateCmd(use, short, state string) *cobra.Command {
	return &cobra.Command{
		Use:   use + " <issue号...>",
		Short: short,
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ws, cfg, err := a.workspace()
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
			numbers, err := parseIssues(args)
			if err != nil {
				return err
			}
			if a.DryRun {
				a.IO.Step("[dry-run] 将把这些 issue 置为 %s: %v", state, numbers)
				return nil
			}
			idx, _ := store.LoadIndex(cfg.StateDir(ws))
			for _, n := range numbers {
				issue, err := c.UpdateIssue(cmd.Context(), owner, name, n, gh.IssueWrite{State: state})
				if err != nil {
					return err
				}
				if entry, ok := idx.FindByIssue(n); ok {
					entry.State = issue.State
					idx.Upsert(entry)
				}
				a.IO.Step("✓ #%d → %s", n, issue.State)
			}
			_ = idx.Save()
			if err := a.afterWrite(cmd.Context(), c, owner, name, cfg); err != nil {
				return err
			}
			a.IO.Emit(map[string]any{"state": state, "issues": numbers}, func() {
				a.IO.Printf("已完成：%d 篇置为 %s，并触发了一次构建\n", len(numbers), state)
			})
			return nil
		},
	}
}

func (a *App) newPinCmd(unpin bool) *cobra.Command {
	use := "pin"
	short := "置顶并触发构建"
	if unpin {
		use = "unpin"
		short = "取消置顶并触发构建"
	}
	return &cobra.Command{
		Use:   use + " <issue号>",
		Short: short,
		Args:  cobra.ExactArgs(1),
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
			n, err := strconv.Atoi(args[0])
			if err != nil {
				return gh.LocalError("传入 issue 编号", "%q 不是编号", args[0])
			}
			if a.DryRun {
				a.IO.Step("[dry-run] 将 %s #%d", use, n)
				return nil
			}
			issue, err := c.Issue(cmd.Context(), owner, name, n)
			if err != nil {
				return err
			}
			if err := c.Pin(cmd.Context(), issue.NodeID, !unpin); err != nil {
				return err
			}
			a.IO.Step("✓ 已%s #%d", map[bool]string{true: "置顶", false: "取消置顶"}[!unpin], n)
			if err := a.afterWrite(cmd.Context(), c, owner, name, cfg); err != nil {
				return err
			}
			a.IO.Emit(map[string]any{"issue": n, "pinned": !unpin}, func() {
				a.IO.Println("完成，站点会随构建更新")
			})
			return nil
		},
	}
}

func (a *App) newLabelCmd() *cobra.Command {
	var sync bool
	cmd := &cobra.Command{
		Use:   "label <issue号> +随笔 -技术",
		Short: "增删标签并触发构建（+ 加，- 减）",
		Args:  cobra.MinimumNArgs(2),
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
			n, err := strconv.Atoi(args[0])
			if err != nil {
				return gh.LocalError("第一个参数是 issue 编号", "%q 不是编号", args[0])
			}
			var add, remove []string
			for _, arg := range args[1:] {
				switch {
				case strings.HasPrefix(arg, "+"):
					add = append(add, strings.TrimPrefix(arg, "+"))
				case strings.HasPrefix(arg, "-"):
					remove = append(remove, strings.TrimPrefix(arg, "-"))
				default:
					add = append(add, arg)
				}
			}
			issue, err := c.Issue(cmd.Context(), owner, name, n)
			if err != nil {
				return err
			}
			result := mergeLabels(issue.LabelNames(), add, remove, sync)
			if len(result) == 0 {
				return gh.LocalError("Gmeek 缺 label 会构建失败，至少要留一个", "标签被删空了")
			}
			if err := a.checkLabelsExist(cmd.Context(), c, owner, name, result); err != nil {
				return err
			}
			if a.DryRun {
				a.IO.Step("[dry-run] #%d 标签将变为 %s", n, strings.Join(result, "、"))
				return nil
			}
			if _, err := c.UpdateIssue(cmd.Context(), owner, name, n, gh.IssueWrite{Labels: result}); err != nil {
				return err
			}
			a.IO.Step("✓ #%d 标签: %s", n, strings.Join(result, "、"))
			if err := a.afterWrite(cmd.Context(), c, owner, name, cfg); err != nil {
				return err
			}
			a.IO.Emit(map[string]any{"issue": n, "labels": result}, func() {
				a.IO.Println("完成，站点会随构建更新")
			})
			return nil
		},
	}
	cmd.Flags().BoolVar(&sync, "sync", false, "以本次给出的标签为准，替换原有标签")
	return cmd
}

// mergeLabels applies +tag / -tag onto the current set, preserving order.
func mergeLabels(current, add, remove []string, sync bool) []string {
	base := current
	if sync {
		base = nil
	}
	out := make([]string, 0, len(base)+len(add))
	seen := map[string]bool{}
	for _, l := range base {
		if contains(remove, l) || seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, l)
	}
	for _, l := range add {
		if l == "" || seen[l] || contains(remove, l) {
			continue
		}
		seen[l] = true
		out = append(out, l)
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func parseIssues(args []string) ([]int, error) {
	var out []int
	for _, a := range args {
		a = strings.TrimPrefix(a, "#")
		n, err := strconv.Atoi(a)
		if err != nil {
			return nil, fmt.Errorf("%q 不是 issue 编号", a)
		}
		out = append(out, n)
	}
	return out, nil
}
