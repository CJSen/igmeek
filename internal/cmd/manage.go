package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CJSen/igmeek/internal/config"
	"github.com/CJSen/igmeek/internal/fname"
	"github.com/CJSen/igmeek/internal/gh"
	"github.com/CJSen/igmeek/internal/store"
)

func (a *App) newCloseCmd() *cobra.Command {
	return a.newStateCmd("close", "下架（关闭 issue），文件移到 closed/", "closed")
}

func (a *App) newReopenCmd() *cobra.Command {
	return a.newStateCmd("reopen", "重新上线（打开 issue），文件移回 posts/", "open")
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
			idx, err := a.index(ws, cfg)
			if err != nil {
				return err
			}
			for _, n := range numbers {
				issue, err := c.UpdateIssue(cmd.Context(), owner, name, n, gh.IssueWrite{State: state})
				if err != nil {
					return err
				}
				a.applyStateLocally(ws, cfg, idx, issue)
				a.IO.Step("✓ #%d → %s", n, issue.State)
			}
			_ = idx.Save()
			a.remindBuild()
			a.IO.Emit(map[string]any{"state": state, "issues": numbers}, func() {
				a.IO.Printf("已完成：%d 篇置为 %s\n", len(numbers), state)
			})
			return nil
		},
	}
}

// applyStateLocally keeps the workspace in step with the remote: closing an
// issue moves its file to closed/, reopening moves it back where its labels
// say it belongs. The frontmatter is rewritten first, because that field is
// what every later command uses to decide the directory.
func (a *App) applyStateLocally(ws string, cfg *config.Config, idx *store.Index, issue *gh.Issue) {
	p, ok := findAnyByIssue(ws, cfg, issue.Number)
	if !ok {
		if entry, found := idx.FindByIssue(issue.Number); found {
			entry.State = issue.State
			idx.Upsert(entry)
		}
		return
	}
	if data, err := os.ReadFile(p); err == nil {
		if updated := setField(string(data), "state", issue.State); updated != string(data) {
			if err := os.WriteFile(p, []byte(updated), 0o644); err != nil {
				a.IO.Warnf("回写 state 失败: %v", err)
			}
		}
	}
	doc := parseFile(p)
	if doc.Issue <= 0 {
		doc.Issue = issue.Number
	}
	doc.State = issue.State
	if labels := issue.LabelNames(); len(labels) > 0 {
		doc.Labels = labels
	}
	title := firstNonEmpty(doc.Title, fname.SlugFromPostName(filepath.Base(p)))
	finalPath, err := a.placeFile(ws, cfg, p, doc, title, false)
	if err != nil {
		a.IO.Warnf("本地文件归位失败（下次运行会自动重试）: %v", err)
		finalPath = p
	}
	entry, found := idx.FindByIssue(issue.Number)
	if !found {
		entry = store.Entry{Issue: issue.Number, Title: issue.Title, URL: issue.HTMLURL}
	}
	entry.File = fname.Relative(ws, finalPath)
	entry.State = issue.State
	entry.Labels = issue.LabelNames()
	idx.Upsert(entry)
}

// syncLocalFile mirrors the remote labels into the local file and puts it in the
// directory they dictate: the first label is what turns a draft into a visible
// post, so the file must leave drafts/. Without the write-back the local file
// keeps saying "no labels" and the next publish would ask again.
func (a *App) syncLocalFile(ws string, cfg *config.Config, issue int, labels []string) {
	p, ok := findAnyByIssue(ws, cfg, issue)
	if !ok {
		return
	}
	if len(labels) > 0 {
		if data, err := os.ReadFile(p); err == nil {
			if updated := setLabels(string(data), labels); updated != string(data) {
				if err := os.WriteFile(p, []byte(updated), 0o644); err != nil {
					a.IO.Warnf("回写 labels 失败: %v", err)
				}
			}
		}
	}
	doc := parseFile(p)
	if doc.Issue <= 0 {
		doc.Issue = issue
	}
	title := firstNonEmpty(doc.Title, fname.SlugFromPostName(filepath.Base(p)))
	if _, err := a.placeFile(ws, cfg, p, doc, title, false); err != nil {
		a.IO.Warnf("本地文件归位失败（下次运行会自动重试）: %v", err)
	}
}

func (a *App) newPinCmd(unpin bool) *cobra.Command {
	use := "pin"
	short := "置顶"
	if unpin {
		use = "unpin"
		short = "取消置顶"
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
			a.remindBuild()
			a.IO.Emit(map[string]any{"issue": n, "pinned": !unpin}, func() {
				a.IO.Println("完成")
			})
			return nil
		},
	}
}

func (a *App) newLabelCmd() *cobra.Command {
	var sync bool
	cmd := &cobra.Command{
		Use:   "label <issue号> +随笔 -技术",
		Short: "增删标签（+ 加，- 减）",
		Args:  cobra.MinimumNArgs(2),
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
			if err := a.ensureLabels(cmd.Context(), c, owner, name, result); err != nil {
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
			a.syncLocalFile(ws, cfg, n, result)
			a.remindBuild()
			a.IO.Emit(map[string]any{"issue": n, "labels": result}, func() {
				a.IO.Println("完成")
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
