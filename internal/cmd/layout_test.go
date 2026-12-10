package cmd

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/CJSen/igmeek/internal/config"
	"github.com/CJSen/igmeek/internal/gh"
	"github.com/CJSen/igmeek/internal/store"
	"github.com/CJSen/igmeek/internal/ui"
)

func testApp() *App {
	return &App{IO: &ui.Printer{Out: io.Discard, Err: io.Discard, Quiet: true}}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fmDoc(title string, issue int, body string) string {
	s := "---\ntitle: " + title + "\nlabels: [随笔]\n"
	if issue > 0 {
		s += "issue: " + strconv.Itoa(issue) + "\n"
	}
	return s + "---\n\n" + body + "\n"
}

func TestNormalizeMovesPublishedOutOfDrafts(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	writeFile(t, filepath.Join(ws, "drafts", "标题.md"), fmDoc("标题", 42, "正文"))

	rep := testApp().normalizeLayout(ws, cfg)
	if rep.Moved != 1 {
		t.Fatalf("moved = %d, want 1", rep.Moved)
	}
	if !fileExists(filepath.Join(ws, "posts", "0042-标题.md")) {
		t.Fatal("published file was not moved into posts/ with the issue prefix")
	}
	if fileExists(filepath.Join(ws, "drafts", "标题.md")) {
		t.Fatal("draft copy survived the move")
	}
}

func TestNormalizeRenamesLegacyPost(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	writeFile(t, filepath.Join(ws, "posts", "老标题.md"), fmDoc("老标题", 7, "内容"))

	rep := testApp().normalizeLayout(ws, cfg)
	if rep.Renamed != 1 {
		t.Fatalf("renamed = %d, want 1", rep.Renamed)
	}
	if !fileExists(filepath.Join(ws, "posts", "0007-老标题.md")) {
		t.Fatal("legacy filename was not upgraded")
	}
	if fileExists(filepath.Join(ws, "posts", "老标题.md")) {
		t.Fatal("legacy file still there")
	}
}

func TestNormalizeDropsIdenticalDuplicate(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	writeFile(t, filepath.Join(ws, "drafts", "dup.md"), fmDoc("dup", 5, "同一段正文"))
	writeFile(t, filepath.Join(ws, "posts", "0005-dup.md"), fmDoc("dup", 5, "同一段正文"))

	rep := testApp().normalizeLayout(ws, cfg)
	if rep.Deduped != 1 {
		t.Fatalf("deduped = %d, want 1", rep.Deduped)
	}
	if fileExists(filepath.Join(ws, "drafts", "dup.md")) {
		t.Fatal("identical draft copy should be gone")
	}
	if !fileExists(filepath.Join(ws, "posts", "0005-dup.md")) {
		t.Fatal("posts copy must survive")
	}
}

func TestNormalizeLeavesConflicts(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	writeFile(t, filepath.Join(ws, "drafts", "conf.md"), fmDoc("conf", 6, "草稿区版本"))
	writeFile(t, filepath.Join(ws, "posts", "0006-conf.md"), fmDoc("conf", 6, "已发布版本"))

	rep := testApp().normalizeLayout(ws, cfg)
	if len(rep.Conflicts) != 1 {
		t.Fatalf("conflicts = %v, want exactly one", rep.Conflicts)
	}
	if !fileExists(filepath.Join(ws, "drafts", "conf.md")) || !fileExists(filepath.Join(ws, "posts", "0006-conf.md")) {
		t.Fatal("differing bodies must both be kept for the user to decide")
	}
}

func TestNormalizeKeepsSameTitleDifferentIssues(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	writeFile(t, filepath.Join(ws, "posts", "0001-同名.md"), fmDoc("同名", 1, "第一篇"))
	writeFile(t, filepath.Join(ws, "posts", "0002-同名.md"), fmDoc("同名", 2, "第二篇"))

	rep := testApp().normalizeLayout(ws, cfg)
	if !rep.Empty() {
		t.Fatalf("nothing should change, got %+v", rep)
	}
	if !fileExists(filepath.Join(ws, "posts", "0001-同名.md")) || !fileExists(filepath.Join(ws, "posts", "0002-同名.md")) {
		t.Fatal("two issues with the same title must both survive")
	}
}

func TestMoveToPostsNeverCollides(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	src := filepath.Join(ws, "drafts", "标题.md")
	writeFile(t, src, fmDoc("标题", 9, "第九篇"))
	// An unrelated post that happens to have the same title must not be hit.
	writeFile(t, filepath.Join(ws, "posts", "标题.md"), fmDoc("标题", 3, "第三篇"))

	doc := parseFile(src)
	dest, err := testApp().placeFile(ws, cfg, src, doc, "标题", false)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dest) != "0009-标题.md" {
		t.Fatalf("dest = %s, want 0009-标题.md", filepath.Base(dest))
	}
	if !fileExists(filepath.Join(ws, "posts", "标题.md")) {
		t.Fatal("a different issue's file was damaged")
	}
}

func TestIssueDuplicates(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "0001-a.md"), fmDoc("a", 1, "x"))
	writeFile(t, filepath.Join(dir, "0001-b.md"), fmDoc("b", 1, "y"))
	writeFile(t, filepath.Join(dir, "0002-c.md"), fmDoc("c", 2, "z"))

	got := issueDuplicates(dir)
	if len(got) != 1 {
		t.Fatalf("got %v, want one duplicate report", got)
	}
}

// fmDocState lets a test pin the state and label set, which is what decides
// the directory now.
func fmDocState(title string, issue int, labels, state, body string) string {
	s := "---\ntitle: " + title + "\nlabels: [" + labels + "]\n"
	if issue > 0 {
		s += "issue: " + itoa(issue) + "\n"
	}
	if state != "" {
		s += "state: " + state + "\n"
	}
	return s + "---\n\n" + body + "\n"
}

func TestNormalizeMovesClosedPostToClosedDir(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	writeFile(t, filepath.Join(ws, "posts", "0042-标题.md"),
		fmDocState("标题", 42, "随笔", "closed", "下架了"))

	rep := testApp().normalizeLayout(ws, cfg)
	if rep.Moved != 1 {
		t.Fatalf("moved = %d, want 1", rep.Moved)
	}
	if !fileExists(filepath.Join(ws, "closed", "0042-标题.md")) {
		t.Fatal("closed issue should land in closed/")
	}
	if fileExists(filepath.Join(ws, "posts", "0042-标题.md")) {
		t.Fatal("posts/ still holds the archived copy")
	}
}

func TestNormalizeKeepsLabelLessIssueInDrafts(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	// An open issue without labels is invisible on the site: it stays a draft,
	// with the bare name, even though it already owns an issue number.
	writeFile(t, filepath.Join(ws, "drafts", "标题.md"),
		fmDocState("标题", 7, "", "open", "还没加标签"))

	rep := testApp().normalizeLayout(ws, cfg)
	if !rep.Empty() {
		t.Fatalf("label-less draft should be left alone, got %+v", rep)
	}
	if !fileExists(filepath.Join(ws, "drafts", "标题.md")) {
		t.Fatal("draft was moved out of drafts/")
	}
}

func TestNormalizeMovesFirstLabelDraftIntoPosts(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	writeFile(t, filepath.Join(ws, "drafts", "标题.md"),
		fmDocState("标题", 7, "随笔", "open", "加上标签了"))

	rep := testApp().normalizeLayout(ws, cfg)
	if rep.Moved != 1 {
		t.Fatalf("moved = %d, want 1", rep.Moved)
	}
	if !fileExists(filepath.Join(ws, "posts", "0007-标题.md")) {
		t.Fatal("labeled draft should be published under posts/")
	}
}

func TestNormalizeReopenMovesBackToPosts(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	writeFile(t, filepath.Join(ws, "closed", "0042-标题.md"),
		fmDocState("标题", 42, "随笔", "open", "重新上线"))

	rep := testApp().normalizeLayout(ws, cfg)
	if rep.Moved != 1 {
		t.Fatalf("moved = %d, want 1", rep.Moved)
	}
	if !fileExists(filepath.Join(ws, "posts", "0042-标题.md")) {
		t.Fatal("reopened post should return to posts/")
	}
}

func TestApplyStateLocallyMovesFileAndRewritesState(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	writeFile(t, filepath.Join(ws, "posts", "0042-标题.md"),
		fmDocState("标题", 42, "随笔", "open", "正文"))
	idx := &store.Index{}

	testApp().applyStateLocally(ws, cfg, idx, &gh.Issue{
		Number: 42, Title: "标题", State: "closed",
		Labels: []gh.Label{{Name: "随笔"}},
	})

	moved := filepath.Join(ws, "closed", "0042-标题.md")
	if !fileExists(moved) {
		t.Fatal("close should move the file to closed/")
	}
	if fileExists(filepath.Join(ws, "posts", "0042-标题.md")) {
		t.Fatal("posts/ still holds the closed file")
	}
	doc := parseFile(moved)
	if doc.State != "closed" {
		t.Fatalf("frontmatter state = %q, want closed", doc.State)
	}
	entry, ok := idx.FindByIssue(42)
	if !ok || entry.File != "closed/0042-标题.md" {
		t.Fatalf("index entry = %+v", entry)
	}
}

// 用户报告的场景：drafts 里一篇 issue 号已存在、标签为空，posts 里还有旧版本。
// publish 是权威的（正文已覆盖远端），所以不能再留一份"内容不同"的旧文件。
func TestPlaceFileAuthoritativeOverwritesStalePost(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	src := filepath.Join(ws, "drafts", "测试.md")
	writeFile(t, src, fmDoc("测试", 36, "新写的正文"))
	stale := filepath.Join(ws, "posts", "0036-测试.md")
	writeFile(t, stale, fmDoc("测试", 36, "上一版正文"))

	doc := parseFile(src)
	dest, err := testApp().placeFile(ws, cfg, src, doc, "测试", true)
	if err != nil {
		t.Fatal(err)
	}
	if dest != stale {
		t.Fatalf("dest = %s, want the canonical posts file", dest)
	}
	data, err := os.ReadFile(stale)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "新写的正文") {
		t.Fatalf("posts file was not updated with the published body: %s", data)
	}
	if fileExists(src) {
		t.Fatal("draft copy survived the move")
	}
}

func TestPlaceFileAuthoritativeDropsStaleCopyForLabelLessIssue(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	src := filepath.Join(ws, "drafts", "无标签.md")
	writeFile(t, src, "---\ntitle: 无标签\nlabels: []\nissue: 36\n---\n\n草稿正文\n")
	stale := filepath.Join(ws, "posts", "0036-无标签.md")
	writeFile(t, stale, fmDoc("无标签", 36, "旧正文"))

	doc := parseFile(src)
	dest, err := testApp().placeFile(ws, cfg, src, doc, "无标签", true)
	if err != nil {
		t.Fatal(err)
	}
	if dest != src {
		t.Fatalf("label-less issue belongs in drafts, got %s", dest)
	}
	if fileExists(stale) {
		t.Fatal("stale posts copy must be dropped once publish overwrote the remote")
	}
}

func TestPlaceFileConservativeKeepsConflictForManualCommands(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	src := filepath.Join(ws, "drafts", "conf2.md")
	writeFile(t, src, fmDoc("conf2", 6, "草稿区版本"))
	stale := filepath.Join(ws, "posts", "0006-conf2.md")
	writeFile(t, stale, fmDoc("conf2", 6, "已发布版本"))

	doc := parseFile(src)
	if _, err := testApp().placeFile(ws, cfg, src, doc, "conf2", false); err != nil {
		t.Fatal(err)
	}
	if !fileExists(stale) {
		t.Fatal("label/close must not delete a differing file on its own")
	}
}
