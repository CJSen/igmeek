package cmd

import (
	"context"
	"fmt"
	"os"
	"sort"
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
	Published int `json:"published"`
	Closed    int `json:"closed"`
	Drafted   int `json:"drafted"`
	Skipped   int `json:"skipped"`
	Untouched int `json:"not_articles"`
	Labels    int `json:"labels"`
}

func (a *App) newPullCmd() *cobra.Command {
	var all, force bool
	cmd := &cobra.Command{
		Use:   "pull",
		Short: "远端全量同步（分类到 posts/、closed/、drafts/）",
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
				a.IO.Printf("拉取 %d 篇，写入 %d 篇（已发布 %d、已下架 %d、草稿 %d），跳过 %d 篇（本地已有且内容不同）\n",
					stats.Fetched, stats.Written, stats.Published, stats.Closed, stats.Drafted, stats.Skipped)
				if stats.Labels > 0 {
					a.IO.Printf("标签: %d 个可用，已写入 igmeek.toml [labels]\n", stats.Labels)
				}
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

	idx, err := a.index(ws, cfg)
	if err != nil {
		return stats, err
	}
	a.normalizeLayout(ws, cfg)
	if !a.DryRun {
		for _, dir := range cfg.ArticleDirs(ws) {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return stats, err
			}
		}
	}

	for _, issue := range issues {
		if issue.IsPullRequest() {
			stats.Untouched++
			continue
		}
		title := issue.Title
		if strings.TrimSpace(title) == "" {
			title = fmt.Sprintf("issue-%d", issue.Number)
		}

		// State decides the directory, the issue number decides the name:
		// closed → closed/, open with labels → posts/, open without labels →
		// drafts/ (Gmeek skips label-less issues, so it is still a draft even
		// though it already has a number).
		doc := docFromIssue(issue)
		target := wantPath(ws, cfg, doc, title)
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
				a.IO.Step("跳过（本地内容不同，加 --force 覆盖）: %s", fname.Relative(ws, target))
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
			countByState(&stats, issue)
			continue
		}
		// An issue that was opened/closed on the web still has its file in the
		// old directory. The freshly pulled copy replaces it when the bodies
		// agree; a real local edit is left alone and reported instead.
		if old, ok := findAnyByIssue(ws, cfg, issue.Number); ok && old != target {
			if sameText(old, content) {
				if err := os.Remove(old); err == nil {
					a.IO.Step("· 删除 #%d 的旧副本 %s（已迁到 %s）",
						issue.Number, fname.Relative(ws, old), fname.Relative(ws, target))
				}
			} else {
				a.IO.Warnf("#%d 在 %s 另有一份内容不同的文件，请比对后删除",
					issue.Number, fname.Relative(ws, old))
			}
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			return stats, gh.LocalError("检查 posts/ 目录权限", "写入 %s 失败: %v", target, err)
		}
		idx.Upsert(entryFor(ws, target, issue))
		if err := idx.Save(); err != nil {
			return stats, err
		}
		stats.Written++
		countByState(&stats, issue)
	}

	if !a.DryRun {
		// Labels live in the remote repo, not in the posts: mirror them so the
		// user can read and reuse them from igmeek.toml without a round trip.
		stats.Labels = a.syncLabels(ctx, c, owner, name, cfg, issues)
		cfg.Site.LastSyncedAt = time.Now().Format(time.RFC3339)
		if err := cfg.Save(ws); err != nil {
			a.IO.Warnf("写回 igmeek.toml 失败: %v", err)
		}
	}
	return stats, nil
}

// syncLabels refreshes cfg.Labels from the repository and from the labels
// actually attached to issues. A failed label read keeps the previous block
// rather than wiping it.
func (a *App) syncLabels(ctx context.Context, c *gh.Client, owner, name string, cfg *config.Config, issues []gh.Issue) int {
	available := cfg.Labels.Available
	if labels, err := c.Labels(ctx, owner, name); err != nil {
		a.IO.Warnf("读取仓库 label 失败，保留 igmeek.toml 里的旧列表: %v", err)
	} else {
		available = make([]string, 0, len(labels))
		for _, l := range labels {
			if l.Name != "" {
				available = append(available, l.Name)
			}
		}
		sort.Strings(available)
	}
	cfg.Labels = config.Labels{
		Available: available,
		Used:      usedLabels(issues),
		UpdatedAt: time.Now().Format(time.RFC3339),
	}
	return len(available)
}

// usedLabels returns every label seen on an issue, most used first.
func usedLabels(issues []gh.Issue) []string {
	count := map[string]int{}
	for _, issue := range issues {
		for _, l := range issue.LabelNames() {
			count[l]++
		}
	}
	out := make([]string, 0, len(count))
	for l := range count {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool {
		if count[out[i]] != count[out[j]] {
			return count[out[i]] > count[out[j]]
		}
		return out[i] < out[j]
	})
	return out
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

// countByState splits written files by where they landed, so the summary tells
// the user how many posts actually appeared on the site.
func countByState(stats *pullStats, issue gh.Issue) {
	switch {
	case strings.EqualFold(issue.State, "closed"):
		stats.Closed++
	case len(issue.Labels) == 0:
		stats.Drafted++
	default:
		stats.Published++
	}
}

// sameText compares a file on disk with the content pull is about to write,
// ignoring frontmatter bookkeeping that changes on every sync.
func sameText(path, content string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return fm.BodyFingerprint(string(data)) == fm.BodyFingerprint(content)
}
