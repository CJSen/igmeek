package cmd

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CJSen/igmeek/internal/config"
	"github.com/CJSen/igmeek/internal/fm"
	"github.com/CJSen/igmeek/internal/ui"
)

func TestEnsureIssueFieldInserts(t *testing.T) {
	src := "---\ntitle: x\nlabels: [随笔]\n---\n\n正文\n"
	out := ensureIssueField(src, 42, "x", []string{"随笔"})
	if !strings.Contains(out, "issue: 42") {
		t.Fatalf("missing issue: %q", out)
	}
	if strings.Count(out, "---") != 2 {
		t.Fatalf("frontmatter broken: %q", out)
	}
	if !strings.Contains(out, "正文") {
		t.Fatal("body lost")
	}
}

func TestEnsureIssueFieldReplaces(t *testing.T) {
	src := "---\ntitle: x\nissue: 7\n---\n\n正文\n"
	out := ensureIssueField(src, 9, "x", nil)
	if strings.Contains(out, "issue: 7") {
		t.Fatalf("old issue kept: %q", out)
	}
	if !strings.Contains(out, "issue: 9") {
		t.Fatalf("new issue missing: %q", out)
	}
}

func TestEnsureIssueFieldCreatesBlock(t *testing.T) {
	out := ensureIssueField("裸正文\n", 3, "标题", []string{"随笔"})
	if !strings.HasPrefix(out, "---\n") {
		t.Fatalf("no frontmatter created: %q", out)
	}
	if !strings.Contains(out, "issue: 3") || !strings.Contains(out, "裸正文") {
		t.Fatalf("bad output: %q", out)
	}
}

func TestMergeLabels(t *testing.T) {
	got := mergeLabels([]string{"随笔", "技术"}, []string{"GitHub"}, []string{"技术"}, false)
	want := []string{"随笔", "GitHub"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v want %v", got, want)
	}
	synced := mergeLabels([]string{"随笔", "技术"}, []string{"GitHub"}, nil, true)
	if strings.Join(synced, ",") != "GitHub" {
		t.Fatalf("sync got %v", synced)
	}
}

func TestExtForMIME(t *testing.T) {
	cases := map[string]string{
		"data:image/png;base64":  ".png",
		"data:image/jpeg;base64": ".jpg",
		"data:image/gif;base64":  ".gif",
	}
	for in, want := range cases {
		if got := extForMIME(in); got != want {
			t.Errorf("extForMIME(%q) = %q want %q", in, got, want)
		}
	}
}

func TestPublishResultPromptsToCloseDraft(t *testing.T) {
	var buf bytes.Buffer
	app := &App{IO: &ui.Printer{Out: &buf, Err: &buf}}
	app.printPublishResult(publishResult{
		Issue: 42, Title: "标题", Created: true,
		File: "posts/0042-标题.md", FileDir: "/w/posts",
		Previous: "drafts/标题.md",
	})
	out := buf.String()
	if !strings.Contains(out, "请关闭草稿文件 drafts/标题.md") {
		t.Fatalf("missing close-draft prompt: %q", out)
	}
	if !strings.Contains(out, "/w/posts") {
		t.Fatalf("missing new directory: %q", out)
	}
	if !strings.Contains(out, "posts/0042-标题.md") {
		t.Fatalf("missing new file: %q", out)
	}
}

func TestPublishResultInPlaceHasNoCloseHint(t *testing.T) {
	var buf bytes.Buffer
	app := &App{IO: &ui.Printer{Out: &buf, Err: &buf}}
	app.printPublishResult(publishResult{
		Issue: 42, Title: "标题",
		File: "posts/0042-标题.md", FileDir: "/w/posts",
	})
	out := buf.String()
	if strings.Contains(out, "请关闭草稿文件") {
		t.Fatalf("in-place update must not ask to close a draft: %q", out)
	}
	if !strings.Contains(out, "继续改它即可") {
		t.Fatalf("missing in-place hint: %q", out)
	}
}

func TestSetFieldReplacesAndInserts(t *testing.T) {
	src := "---\ntitle: x\nstate: open\n---\n\n正文\n"
	out := setField(src, "state", "closed")
	if strings.Count(out, "state:") != 1 || !strings.Contains(out, "state: closed") {
		t.Fatalf("state not replaced: %q", out)
	}
	noState := "---\ntitle: x\n---\n\n正文\n"
	out = setField(noState, "state", "closed")
	if !strings.Contains(out, "state: closed") || strings.Count(out, "---") != 2 {
		t.Fatalf("state not inserted: %q", out)
	}
}

func bufferedApp(out *bytes.Buffer) *App {
	return &App{IO: &ui.Printer{Out: out, Err: out}}
}

func TestResolveMissingLabelsUsesDefaultsWithAllowMissing(t *testing.T) {
	var buf bytes.Buffer
	app := bufferedApp(&buf)
	cfg := config.Default()
	got, noLabels, err := app.resolveMissingLabels(context.Background(), "标题", cfg, 0, publishOptions{AllowMissing: true})
	if err != nil {
		t.Fatal(err)
	}
	if noLabels || len(got) == 0 {
		t.Fatalf("allow-missing should fall back to default labels, got %v (noLabels=%v)", got, noLabels)
	}
}

func TestResolveMissingLabelsAsksAndCancels(t *testing.T) {
	var buf bytes.Buffer
	app := bufferedApp(&buf)
	cfg := config.Default()
	// 测试环境下 stdin 不是终端，带默认值 false 的提问取默认值 → 取消。
	_, _, err := app.resolveMissingLabels(context.Background(), "标题", cfg, 0, publishOptions{})
	if err == nil {
		t.Fatal("expected cancel error when there is no label and no confirmation")
	}
	if !strings.Contains(err.Error(), "没有标签") {
		t.Fatalf("cancel error should name the cause: %v", err)
	}
	if !strings.Contains(buf.String(), "站点上也看不到") {
		t.Fatalf("user must be told an unlabeled issue is invisible: %q", buf.String())
	}
}

func TestResolveMissingLabelsDryRunKeepsEmptyLabels(t *testing.T) {
	var buf bytes.Buffer
	app := bufferedApp(&buf)
	app.DryRun = true
	got, noLabels, err := app.resolveMissingLabels(context.Background(), "标题", config.Default(), 0, publishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 || !noLabels {
		t.Fatalf("dry-run should plan an unlabeled publish, got %v", got)
	}
}

func TestNewLeavesDraftUnlabeledWithHint(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, config.FileName), []byte("[site]\nrepo = \"a/b\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	app := &App{IO: &ui.Printer{Out: &buf, Err: &buf}, Workdir: dir}
	cmd := app.newNewCmd()
	cmd.SetArgs([]string{"记一次封号"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "drafts", "记一次封号.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	if !strings.Contains(src, "labels: []") {
		t.Fatalf("new must not invent a label: %q", src)
	}
	if !strings.Contains(src, "igmeek:no-label") {
		t.Fatalf("new must leave the hint in the body: %q", src)
	}
	doc, err := fm.Parse(fm.StripNoLabelHint(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Labels) != 0 {
		t.Fatalf("labels = %v", doc.Labels)
	}
	if strings.Contains(doc.Body, "igmeek:no-label") {
		t.Fatalf("hint leaked into the publishable body: %q", doc.Body)
	}
}

func TestNewWithLabelHasNoHint(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, config.FileName), []byte("[site]\nrepo = \"a/b\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	app := &App{IO: &ui.Printer{Out: &buf, Err: &buf}, Workdir: dir}
	cmd := app.newNewCmd()
	cmd.SetArgs([]string{"-l", "随笔", "标题"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "drafts", "标题.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "igmeek:no-label") {
		t.Fatalf("labelled draft should not carry the hint: %q", data)
	}
}

func TestSetLabelsRewritesFrontmatter(t *testing.T) {
	src := "---\ntitle: x\nlabels: []\n---\n\n正文\n"
	out := setLabels(src, []string{"随笔", "技术"})
	if !strings.Contains(out, "labels: [随笔, 技术]") {
		t.Fatalf("labels not rewritten: %q", out)
	}
	doc, err := fm.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Labels) != 2 || doc.Labels[0] != "随笔" {
		t.Fatalf("parsed labels = %v", doc.Labels)
	}
	inserted := setLabels("---\ntitle: x\n---\n\n正文\n", []string{"随笔"})
	if !strings.Contains(inserted, "labels: [随笔]") {
		t.Fatalf("labels not inserted: %q", inserted)
	}
}

// 用户照抄 publish 自己打印的路径（posts/0037-标题.md）必须能发。
func TestResolveTargetAcceptsPrintedPath(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	post := filepath.Join(ws, "posts", "0037-测试5-newigmeek.md")
	writeFile(t, post, fmDoc("测试5-newigmeek", 37, "正文"))
	app := testApp()

	for _, arg := range []string{
		"posts/0037-测试5-newigmeek.md",
		"posts/0037-测试5-newigmeek",
		"./posts/0037-测试5-newigmeek.md",
		post,
	} {
		got, issue, err := app.resolveTarget(arg, ws, cfg)
		if err != nil {
			t.Fatalf("%s: %v", arg, err)
		}
		if got != post || issue != 37 {
			t.Fatalf("%s → %s (#%d), want the posts file with #37", arg, got, issue)
		}
	}
}

func TestResolveTargetReportsMissingPath(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	writeFile(t, filepath.Join(ws, "posts", "0037-标题.md"), fmDoc("标题", 37, "正文"))

	_, _, err := testApp().resolveTarget("posts/9999-不存在.md", ws, cfg)
	if err == nil {
		t.Fatal("a wrong path must fail")
	}
	if !strings.Contains(err.Error(), "9999-不存在.md") {
		t.Fatalf("error should echo the path asked for: %v", err)
	}
}

// 裸文件名仍然要走三目录查找，不能被路径分支吃掉。
func TestResolveTargetStillAcceptsBareName(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	post := filepath.Join(ws, "posts", "0037-测试5-newigmeek.md")
	writeFile(t, post, fmDoc("测试5-newigmeek", 37, "正文"))

	got, issue, err := testApp().resolveTarget("0037-测试5-newigmeek.md", ws, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got != post || issue != 37 {
		t.Fatalf("got %s (#%d)", got, issue)
	}
}
