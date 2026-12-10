package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/CJSen/igmeek/internal/config"
	"github.com/CJSen/igmeek/internal/fm"
	"github.com/CJSen/igmeek/internal/fname"
	"github.com/CJSen/igmeek/internal/gh"
	"github.com/CJSen/igmeek/internal/store"
)

type pullOptions struct {
	force bool
}

type pullStats struct {
	Fetched   int `json:"fetched"`
	Written   int `json:"written"`
	Skipped   int `json:"skipped"`
	Untouched int `json:"not_articles"`
}

func (a *App) newPullCmd() *cobra.Command {
	var all, force bool
	cmd := &cobra.Command{
		Use:   "pull",
		Short: "远端全量同步到 posts/",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws, cfg, err := a.workspace()
			if err != nil {
				return err
			}
			_ = all // 全量是唯一形态；保留参数只为与文档一致
			stats, err := a.pullAll(cmd.Context(), ws, cfg, pullOptions{force: force})
			if err != nil {
				return err
			}
			a.IO.Emit(stats, func() {
				a.IO.Printf("拉取 %d 篇，写入 %d 篇，跳过 %d 篇（本地已有且内容不同）\n",
					stats.Fetched, stats.Written, stats.Skipped)
			})
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", true, "全量（唯一形态）")
	cmd.Flags().BoolVar(&force, "force", false, "本地已有同 issue 文件时覆盖")
	return cmd
}

// pullAll mirrors publish: the field mapping must be exactly reversible or a
// pull→publish round trip silently deforms the post.
func (a *App) pullAll(ctx context.Context, ws string, cfg *config.Config, opt pullOptions) (pullStats, error) {
	var stats pullStats
	c, err := a.github()
	if err != nil {
		return stats, err
	}
	owner, name, err := a.ownerRepo(cfg)
	if err != nil {
		return stats, err
	}
	issues, err := c.ListIssues(ctx, owner, name, gh.IssueListOptions{State: "all"})
	if err != nil {
		return stats, err
	}
	stats.Fetched = len(issues)

	idx, err := store.LoadIndex(cfg.StateDir(ws))
	if err != nil {
		return stats, err
	}
	postsDir := cfg.PostsDir(ws)
	if err := os.MkdirAll(postsDir, 0o755); err != nil {
		return stats, err
	}

	claimed := map[string]int{}
	for _, issue := range issues {
		if issue.IsPullRequest() || len(issue.Labels) == 0 {
			stats.Untouched++
			continue
		}
		title := issue.Title
		if strings.TrimSpace(title) == "" {
			title = fmt.Sprintf("issue-%d", issue.Number)
		}

		var target string
		if entry, ok := idx.FindByIssue(issue.Number); ok && entry.File != "" {
			target = filepath.Join(ws, filepath.FromSlash(entry.File))
		} else {
			target = fname.Reserve(postsDir, title, ".md")
		}
		if other, ok := claimed[target]; ok && other != issue.Number {
			target = fname.Reserve(postsDir, title, ".md")
		}
		claimed[target] = issue.Number

		doc := docFromIssue(issue)
		content := doc.Render()

		if existing, err := os.ReadFile(target); err == nil {
			if string(existing) == content {
				stats.Skipped++
				if !a.DryRun {
					idx.Upsert(entryFor(ws, target, issue))
					_ = idx.Save()
				}
				continue
			}
			if !opt.force {
				stats.Skipped++
				a.IO.Step("跳过（本地内容不同，加 --force 覆盖）: %s", filepath.Base(target))
				if !a.DryRun {
					idx.Upsert(entryFor(ws, target, issue))
					_ = idx.Save()
				}
				continue
			}
		}
		if a.DryRun {
			a.IO.Step("[dry-run] 将写入 %s（issue #%d）", fname.Relative(ws, target), issue.Number)
			stats.Written++
			continue
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			return stats, gh.LocalError("检查 posts/ 目录权限", "写入 %s 失败: %v", target, err)
		}
		idx.Upsert(entryFor(ws, target, issue))
		if err := idx.Save(); err != nil {
			return stats, err
		}
		stats.Written++
	}

	if !a.DryRun {
		cfg.Site.LastSyncedAt = time.Now().Format(time.RFC3339)
		_ = cfg.Save(ws)
	}
	return stats, nil
}

// docFromIssue keeps every field publish needs to reproduce the issue: the
// magic comment is stored raw, never re-serialised.
func docFromIssue(issue gh.Issue) fm.Doc {
	doc := fm.Doc{
		Title:  issue.Title,
		Labels: issue.LabelNames(),
		Issue:  issue.Number,
		State:  issue.State,
		Body:   issue.Body,
		Extra:  map[string]string{},
	}
	parsed, err := fm.Parse(issue.Body)
	if err == nil {
		doc.MagicRaw = parsed.MagicRaw
		doc.Style = parsed.Style
		doc.Script = parsed.Script
		doc.Date = parsed.Date
		doc.Body = parsed.Body
	}
	if doc.Labels == nil {
		doc.Labels = []string{}
	}
	return doc
}

func entryFor(ws, target string, issue gh.Issue) store.Entry {
	return store.Entry{
		Issue:  issue.Number,
		File:   fname.Relative(ws, target),
		Title:  issue.Title,
		Labels: issue.LabelNames(),
		State:  issue.State,
		URL:    issue.HTMLURL,
	}
}
