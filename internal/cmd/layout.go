package cmd

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/CJSen/igmeek/internal/config"
	"github.com/CJSen/igmeek/internal/fm"
	"github.com/CJSen/igmeek/internal/fname"
)

// relation answers "is this the same article as that one?" without trusting
// filenames, which are exactly what went wrong before.
type relation int

const (
	dstMissing relation = iota
	sameContent
	differentContent
)

// layoutReport records what normalization changed, so every caller can say it
// out loud instead of silently rewriting the user's workspace.
type layoutReport struct {
	Moved     int      // draft → posts / closed, or closed → posts
	Renamed   int      // same directory, canonical name
	Deduped   int      // one of two identical copies removed
	Conflicts []string // same identity, different bodies: left untouched

	// Moves maps the absolute path a file had before this heal to the path it
	// has now, "" when the file was removed as a duplicate. A caller that
	// picked a file before healing (publish does) follows this instead of
	// re-resolving: after the move the draft directory can be empty, which
	// used to turn a valid publish into "drafts/ 里没有 .md 文件".
	Moves map[string]string
}

func (r *layoutReport) add(o layoutReport) {
	r.Moved += o.Moved
	r.Renamed += o.Renamed
	r.Deduped += o.Deduped
	r.Conflicts = append(r.Conflicts, o.Conflicts...)
	for from, to := range o.Moves {
		r.record(from, to)
	}
}

// record remembers one relocation, lazily creating the map.
func (r *layoutReport) record(from, to string) {
	if r.Moves == nil {
		r.Moves = map[string]string{}
	}
	r.Moves[from] = to
}

func (r layoutReport) Empty() bool {
	return r.Moved == 0 && r.Renamed == 0 && r.Deduped == 0 && len(r.Conflicts) == 0
}

// homeDir answers "which directory does this article belong in?" from the
// remote state, which is the truth: a closed issue is archived, an open issue
// without a label is invisible on the site and therefore still a draft.
func homeDir(workspace string, cfg *config.Config, issue int, state string, labels []string) string {
	switch {
	case issue <= 0:
		return cfg.DraftsDir(workspace)
	case strings.EqualFold(state, "closed"):
		return cfg.ClosedDir(workspace)
	case len(labels) == 0:
		return cfg.DraftsDir(workspace)
	default:
		return cfg.PostsDir(workspace)
	}
}

// wantPath is the canonical path of one article: directory from state, name
// from identity. Drafts keep the bare slug on purpose — a file that still
// needs work should not look published just because it carries an issue number.
func wantPath(workspace string, cfg *config.Config, doc fm.Doc, title string) string {
	dir := homeDir(workspace, cfg, doc.Issue, doc.State, doc.Labels)
	if dir == cfg.DraftsDir(workspace) {
		return filepath.Join(dir, fname.PostFileName(0, title))
	}
	return filepath.Join(dir, fname.PostFileName(doc.Issue, title))
}

func homeReason(doc fm.Doc) string {
	switch {
	case strings.EqualFold(doc.State, "closed"):
		return "已下架"
	case len(doc.Labels) == 0:
		return "没有标签，站点上看不到"
	default:
		return "已发布"
	}
}

// follow returns where this heal put a file the caller picked beforehand.
func (r layoutReport) follow(path string) string {
	if to, ok := r.Moves[path]; ok && to != "" {
		return to
	}
	return path
}

// normalizeLayout enforces the single-entity invariant: one article, one file,
// one path derived from its issue number and remote state. It runs before
// every command that reads or writes articles, so a workspace created by an
// older version heals itself instead of staying ambiguous.
func (a *App) normalizeLayout(ws string, cfg *config.Config) layoutReport {
	var rep layoutReport
	if a.DryRun {
		return rep
	}
	for _, dir := range cfg.ArticleDirs(ws) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return rep
		}
	}

	for _, dir := range cfg.ArticleDirs(ws) {
		for _, p := range markdownFiles(dir) {
			if !fileExists(p) {
				continue
			}
			doc := parseFile(p)
			// A draft without an issue number is the user's own file: never
			// rename it, only published identities have a canonical name.
			if doc.Issue <= 0 {
				continue
			}
			title := firstNonEmpty(doc.Title, fname.SlugFromPostName(filepath.Base(p)))
			want := wantPath(ws, cfg, doc, title)
			if want == p {
				continue
			}
			moved := filepath.Dir(p) != filepath.Dir(want)
			switch classify(p, want) {
			case sameContent:
				if err := os.Remove(p); err != nil {
					a.IO.Warnf("删除重复副本 %s 失败: %v", fname.Relative(ws, p), err)
					continue
				}
				rep.Deduped++
				// The body now lives at want: a caller holding p follows the
				// move to the copy that survived.
				rep.record(p, want)
				a.IO.Step("· 已删除重复副本 %s（与 %s 正文相同）",
					fname.Relative(ws, p), fname.Relative(ws, want))
			case differentContent:
				rep.Conflicts = append(rep.Conflicts, fname.Relative(ws, p)+" ≠ "+fname.Relative(ws, want))
			default:
				if err := os.MkdirAll(filepath.Dir(want), 0o755); err != nil {
					a.IO.Warnf("创建 %s 失败: %v", filepath.Dir(want), err)
					continue
				}
				if err := os.Rename(p, want); err != nil {
					a.IO.Warnf("把 %s 归位到 %s 失败: %v",
						fname.Relative(ws, p), fname.Relative(ws, want), err)
					continue
				}
				rep.record(p, want)
				if moved {
					rep.Moved++
					a.IO.Step("· 已归位 %s → %s（#%d %s）",
						fname.Relative(ws, p), fname.Relative(ws, want), doc.Issue, homeReason(doc))
				} else {
					rep.Renamed++
					a.IO.Step("· 已改写文件名 %s → %s", fname.Relative(ws, p), fname.Relative(ws, want))
				}
			}
		}
	}
	for _, c := range rep.Conflicts {
		a.IO.Warnf("同一篇存在两个不同版本，已自动处理: %s（igmeek doctor 可查看）", c)
	}
	return rep
}

// placeFile moves one article to the directory its state dictates and folds
// away older copies of the same issue. It is what publish and close/reopen use
// after the remote state changed, and it is a no-op when the file is already
// where it belongs.
//
// authoritative means "the body of this file is what the remote now holds", so
// any other file claiming the same issue carries a stale body and is removed.
// publish sets it; label/close only mirror remote metadata and stay
// conservative, because they never rewrote anyone's text.
func (a *App) placeFile(ws string, cfg *config.Config, path string, doc fm.Doc, title string, authoritative bool) (string, error) {
	if path == "" {
		return "", nil
	}
	if title == "" {
		title = firstNonEmpty(doc.Title, fname.SlugFromPostName(filepath.Base(path)))
	}
	want := wantPath(ws, cfg, doc, title)
	if a.DryRun {
		if want != path {
			a.IO.Step("[dry-run] 将把 %s 归位到 %s", fname.Relative(ws, path), fname.Relative(ws, want))
		}
		return path, nil
	}
	if want != path {
		if err := os.MkdirAll(filepath.Dir(want), 0o755); err != nil {
			return path, err
		}
		if err := os.Rename(path, want); err != nil {
			// Windows refuses to rename onto an existing file; the one there
			// is an older copy of this same issue, so replacing it is intent.
			if fileExists(want) && os.Remove(want) == nil {
				err = os.Rename(path, want)
			}
			if err != nil {
				return path, err
			}
		}
		a.IO.Step("· %s → %s（#%d %s）",
			fname.Relative(ws, path), fname.Relative(ws, want), doc.Issue, homeReason(doc))
	}
	a.foldCopies(ws, cfg, want, doc.Issue, authoritative)
	return want, nil
}

// foldCopies removes other files for the same issue once the canonical one has
// just been written. Identical bodies are dropped silently. A different body is
// deleted when the caller knows this file won (authoritative): keeping a second
// version forever is what made a published post look "not updated" — the copy
// in posts/ still held yesterday's text. Otherwise it is reported, because
// guessing which version the user meant is not ours to do.
func (a *App) foldCopies(ws string, cfg *config.Config, keep string, issue int, authoritative bool) {
	for _, dir := range cfg.ArticleDirs(ws) {
		for _, old := range markdownFiles(dir) {
			if old == keep {
				continue
			}
			if parseFile(old).Issue != issue {
				continue
			}
			if sameBody(keep, old) {
				if err := os.Remove(old); err == nil {
					a.IO.Step("· 删除 #%d 的旧副本 %s", issue, fname.Relative(ws, old))
				}
				continue
			}
			if authoritative {
				if err := os.Remove(old); err == nil {
					a.IO.Step("· 删除 #%d 的旧副本 %s（本次发布的正文已覆盖远端）", issue, fname.Relative(ws, old))
				} else {
					a.IO.Warnf("删除 #%d 的旧副本 %s 失败: %v", issue, fname.Relative(ws, old), err)
				}
				continue
			}
			a.IO.Warnf("#%d 另有一份内容不同的文件 %s，保留待你确认", issue, fname.Relative(ws, old))
		}
	}
}

// findAnyByIssue locates an article in drafts, posts or closed. Identity lives
// in the frontmatter, so a bare-named draft is found as reliably as a
// published file.
func findAnyByIssue(ws string, cfg *config.Config, issue int) (string, bool) {
	for _, dir := range []string{cfg.PostsDir(ws), cfg.ClosedDir(ws), cfg.DraftsDir(ws)} {
		if p, ok := findPostByIssue(dir, issue); ok {
			return p, true
		}
	}
	return "", false
}

// issueDuplicates lists issues that still own more than one file, which is the
// one condition normalization refuses to resolve on its own.
func issueDuplicates(dirs ...string) []string {
	byIssue := map[int][]string{}
	for _, dir := range dirs {
		for _, p := range markdownFiles(dir) {
			if issue := parseFile(p).Issue; issue > 0 {
				byIssue[issue] = append(byIssue[issue], filepath.Base(p))
			}
		}
	}
	var out []string
	for issue, files := range byIssue {
		if len(files) > 1 {
			sort.Strings(files)
			out = append(out, "#"+strconv.Itoa(issue)+": "+strings.Join(files, "、"))
		}
	}
	sort.Strings(out)
	return out
}

// findPostByIssue locates a published post by number. Identity lives in the
// frontmatter, so a lost index is not fatal and a date-like filename can never
// be mistaken for an issue.
func findPostByIssue(dir string, issue int) (string, bool) {
	for _, p := range markdownFiles(dir) {
		if parseFile(p).Issue == issue {
			return p, true
		}
	}
	return "", false
}

// findPostBySlug lets the user type the bare title even though the file is now
// named 0042-标题.md.
func findPostBySlug(dir, name string) (string, bool) {
	want := fname.Sanitize(strings.TrimSuffix(name, ".md"))
	for _, p := range markdownFiles(dir) {
		base := filepath.Base(p)
		if fname.SlugFromPostName(base) == want {
			return p, true
		}
		if fname.Sanitize(strings.TrimSuffix(base, ".md")) == want {
			return p, true
		}
	}
	return "", false
}

func classify(src, dst string) relation {
	if !fileExists(dst) {
		return dstMissing
	}
	a, okA := fingerprintOf(src)
	b, okB := fingerprintOf(dst)
	if okA && okB && a == b {
		return sameContent
	}
	return differentContent
}

func sameBody(a, b string) bool {
	fa, okA := fingerprintOf(a)
	fb, okB := fingerprintOf(b)
	return okA && okB && fa == fb
}

func fingerprintOf(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return fm.BodyFingerprint(string(data)), true
}

func markdownFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		out = append(out, filepath.Join(dir, e.Name()))
	}
	sort.Strings(out)
	return out
}
