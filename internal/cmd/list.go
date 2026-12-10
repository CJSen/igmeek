package cmd

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CJSen/igmeek/internal/config"
	"github.com/CJSen/igmeek/internal/fm"
	"github.com/CJSen/igmeek/internal/fname"
	"github.com/CJSen/igmeek/internal/gh"
	"github.com/CJSen/igmeek/internal/store"
)

type listRow struct {
	Status string   `json:"status"`
	Issue  int      `json:"issue,omitempty"`
	Title  string   `json:"title"`
	Labels []string `json:"labels,omitempty"`
	File   string   `json:"file,omitempty"`
	State  string   `json:"state,omitempty"`
	Remote string   `json:"remote,omitempty"`
}

func (a *App) newListCmd() *cobra.Command {
	var (
		draftsOnly bool
		labelF     string
		statusF    string
		limit      int
		sortBy     string
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "本地草稿 / 已发布 / 已下架 / 远端差异",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws, cfg, err := a.workspace()
			if err != nil {
				return err
			}
			rows, note, err := a.collectRows(cmd.Context(), ws, cfg, draftsOnly)
			if err != nil {
				return err
			}
			rows = filterRows(rows, labelF, statusF)
			sortRows(rows, sortBy)
			if limit > 0 && len(rows) > limit {
				rows = rows[:limit]
			}
			a.IO.Emit(map[string]any{"posts": rows, "note": note}, func() {
				if len(rows) == 0 {
					a.IO.Println("没有匹配的条目。igmeek new \"标题\" 开始写。")
					return
				}
				table := make([][]string, 0, len(rows))
				for _, r := range rows {
					issue := "-"
					if r.Issue > 0 {
						issue = "#" + itoa(r.Issue)
					}
					table = append(table, []string{statusLabel(r.Status), issue, r.Title, strings.Join(r.Labels, ","), r.File})
				}
				a.IO.Table([]string{"状态", "issue", "标题", "标签", "文件"}, table)
				if note != "" {
					a.IO.Printf("\n%s\n", note)
				}
			})
			return nil
		},
	}
	cmd.Flags().BoolVar(&draftsOnly, "draft", false, "只看草稿")
	cmd.Flags().StringVar(&labelF, "label", "", "按标签过滤")
	cmd.Flags().StringVar(&statusF, "status", "", "按状态过滤: draft / published / closed / remote")
	cmd.Flags().IntVar(&limit, "limit", 0, "最多显示多少条")
	cmd.Flags().StringVar(&sortBy, "sort", "issue", "排序: issue / title / status")
	return cmd
}

func (a *App) collectRows(ctx context.Context, ws string, cfg *config.Config, draftsOnly bool) ([]listRow, string, error) {
	idx, err := a.index(ws, cfg)
	if err != nil {
		return nil, "", err
	}
	a.normalizeLayout(ws, cfg)

	var rows []listRow
	seenIssue := map[int]bool{}
	// drafts
	entries, _ := os.ReadDir(cfg.DraftsDir(ws))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		path := filepath.Join(cfg.DraftsDir(ws), e.Name())
		doc := parseFile(path)
		if doc.Issue > 0 {
			// A remote issue without labels is a draft locally: it owns an
			// issue number but is invisible on the site.
			seenIssue[doc.Issue] = true
		}
		rows = append(rows, listRow{
			Status: "draft",
			Issue:  doc.Issue,
			Title:  firstNonEmpty(doc.Title, strings.TrimSuffix(e.Name(), ".md")),
			Labels: doc.Labels,
			File:   fname.Relative(ws, path),
		})
	}
	if draftsOnly {
		return rows, "", nil
	}

	// published and closed: the directory is the truth now. The issue prefix
	// in the filename carries the identity, so the index is only a cache for
	// the URL and for the state that only the remote knows.
	byIssue := map[int]store.Entry{}
	for _, entry := range idx.Posts {
		byIssue[entry.Issue] = entry
	}
	for _, dir := range []struct {
		path   string
		status string
	}{
		{cfg.PostsDir(ws), "published"},
		{cfg.ClosedDir(ws), "closed"},
	} {
		for _, p := range markdownFiles(dir.path) {
			doc := parseFile(p)
			if doc.Issue <= 0 {
				continue
			}
			seenIssue[doc.Issue] = true
			entry := byIssue[doc.Issue]
			labels := doc.Labels
			if len(labels) == 0 {
				labels = entry.Labels
			}
			state := doc.State
			if state == "" {
				state = entry.State
			}
			rows = append(rows, listRow{
				Status: dir.status,
				Issue:  doc.Issue,
				Title:  firstNonEmpty(doc.Title, fname.SlugFromPostName(filepath.Base(p))),
				Labels: labels,
				File:   fname.Relative(ws, p),
				State:  state,
				Remote: entry.URL,
			})
		}
	}

	note := ""
	c, err := a.github()
	if err != nil {
		note = "（未登录，只显示本地内容；igmeek login 之后可看到远端差异）"
		return rows, note, nil
	}
	owner, name, err := a.ownerRepo(cfg)
	if err != nil {
		note = "（igmeek.toml 未配置 site.repo，只显示本地内容）"
		return rows, note, nil
	}
	issues, err := c.ListIssues(ctx, owner, name, gh.IssueListOptions{State: "all"})
	if err != nil {
		note = "（读取远端失败，只显示本地内容: " + err.Error() + "）"
		return rows, note, nil
	}
	var total, remoteOnly int
	for _, issue := range issues {
		if issue.IsPullRequest() || len(issue.Labels) == 0 {
			continue
		}
		total++
		if seenIssue[issue.Number] {
			// State drift is the thing people miss: a post closed on the web
			// still looks published locally.
			for i := range rows {
				if rows[i].Issue == issue.Number && rows[i].State != "" && rows[i].State != issue.State {
					rows[i].Status = "remote"
					rows[i].State = issue.State
				}
			}
			continue
		}
		remoteOnly++
		rows = append(rows, listRow{
			Status: "remote",
			Issue:  issue.Number,
			Title:  issue.Title,
			Labels: issue.LabelNames(),
			State:  issue.State,
			Remote: issue.HTMLURL,
		})
	}
	if remoteOnly > 0 {
		note = "远端有 " + itoa(remoteOnly) + " 篇本地没有：运行 igmeek pull 同步"
	} else if total > 0 && note == "" {
		note = ""
	}
	return rows, note, nil
}

func parseFile(path string) fm.Doc {
	data, err := os.ReadFile(path)
	if err != nil {
		return fm.Doc{}
	}
	doc, err := fm.Parse(string(data))
	if err != nil {
		return fm.Doc{}
	}
	return doc
}

func filterRows(rows []listRow, label, status string) []listRow {
	var out []listRow
	for _, r := range rows {
		if label != "" && !contains(r.Labels, label) {
			continue
		}
		if status != "" && string(r.Status) != status {
			continue
		}
		out = append(out, r)
	}
	return out
}

func sortRows(rows []listRow, by string) {
	switch by {
	case "title":
		sort.Slice(rows, func(i, j int) bool { return rows[i].Title < rows[j].Title })
	case "status":
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].Status != rows[j].Status {
				return rows[i].Status < rows[j].Status
			}
			return rows[i].Issue > rows[j].Issue
		})
	default:
		sort.Slice(rows, func(i, j int) bool { return rows[i].Issue > rows[j].Issue })
	}
}

func statusLabel(s string) string {
	switch s {
	case "draft":
		return "草稿"
	case "published":
		return "已发布"
	case "closed":
		return "已下架"
	case "remote":
		return "远端差异"
	}
	return s
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
