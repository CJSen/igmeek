package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CJSen/igmeek/internal/config"
	"github.com/CJSen/igmeek/internal/gh"
	"github.com/CJSen/igmeek/internal/ui"
)

// fakeGitHub serves just enough of the issues API for one publish run. It is
// how the reported bug is reproduced without touching a real repository:
// issue #36 exists and already carries 随笔, while the local draft has no
// labels and posts/ holds yesterday's body.
type fakeGitHub struct {
	t            *testing.T
	number       int      // existing issue number, 36 when zero
	labels       []string // labels of the existing issue
	patched      int
	writeBug     string   // last body received by PATCH
	patchedLabel []string // labels the last PATCH sent
}

func (f *fakeGitHub) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/o/n", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"id": 1, "node_id": "R_1", "name": "n", "full_name": "o/n",
			"default_branch": "main", "has_issues": true,
			"permissions": map[string]bool{"push": true},
			"owner":       map[string]any{"login": "o", "id": 1},
		})
	})
	mux.HandleFunc("/repos/o/n/labels", func(w http.ResponseWriter, r *http.Request) {
		out := make([]map[string]string, 0, 2)
		for _, l := range []string{"随笔", "技术"} {
			out = append(out, map[string]string{"name": l, "color": "ededed"})
		}
		writeJSON(w, out)
	})
	number := f.number
	if number == 0 {
		number = 36
	}
	mux.HandleFunc(fmt.Sprintf("/repos/o/n/issues/%d", number), func(w http.ResponseWriter, r *http.Request) {
		f.t.Helper()
		if r.Method == http.MethodPatch {
			f.patched++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if s, ok := body["body"].(string); ok {
				f.writeBug = s
			}
			f.patchedLabel = nil
			if ls, ok := body["labels"].([]any); ok {
				for _, l := range ls {
					if name, ok := l.(string); ok {
						f.patchedLabel = append(f.patchedLabel, name)
					}
				}
			}
		}
		writeJSON(w, issueJSON(number, "测试", f.labels))
	})
	return mux
}

func issueJSON(number int, title string, labels []string) map[string]any {
	ls := make([]map[string]string, 0, len(labels))
	for _, l := range labels {
		ls = append(ls, map[string]string{"name": l})
	}
	return map[string]any{
		"number": number, "node_id": "I_36", "title": title,
		"state": "open", "labels": ls,
		"html_url": "https://github.com/o/n/issues/36",
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// setupPublishWorkspace builds the reported layout: an unlabeled draft carrying
// issue 36 plus an older posts copy of the same issue.
func setupPublishWorkspace(t *testing.T) (string, *App, *fakeGitHub) {
	t.Helper()
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, "igmeek.toml"), "[site]\nrepo = \"o/n\"\n")
	writeFile(t, filepath.Join(ws, "drafts", "测试4-newigmeek.md"),
		"---\ntitle: 测试4-newigmeek\nlabels: []\nissue: 36\n---\n\n新写的正文\n")
	writeFile(t, filepath.Join(ws, "posts", "0036-测试4-newigmeek.md"),
		fmDoc("测试4-newigmeek", 36, "上一版正文"))

	fake := &fakeGitHub{t: t, labels: []string{"随笔"}}
	srv := httptest.NewServer(fake.handler())
	t.Cleanup(srv.Close)

	var out bytes.Buffer
	app := &App{IO: &ui.Printer{Out: &out, Err: &out}, Workdir: ws}
	// gh.New 而不是裸结构体：remaining 的初始值 -1 是"还没读到配额"，0 会被
	// writeGate 当成配额耗尽。
	client := gh.New("t")
	client.HTTP = srv.Client()
	client.APIBase = srv.URL
	client.UploadBase = srv.URL
	app.client = client
	return ws, app, fake
}

// 回归：issue 已有标签时，本地草稿没写标签也不该弹确认、不该留在 drafts。
func TestPublishKeepsRemoteLabelsAndUpdatesPostFile(t *testing.T) {
	ws, app, fake := setupPublishWorkspace(t)

	res, err := app.runPublish(context.Background(), "", publishOptions{})
	if err != nil {
		t.Fatalf("publish failed: %v", err)
	}
	if fake.patched == 0 {
		t.Fatal("issue was never updated")
	}
	if !strings.Contains(fake.writeBug, "新写的正文") {
		t.Fatalf("remote body = %q", fake.writeBug)
	}
	if res.NoLabels {
		t.Fatal("issue already has 随笔, the result must not claim it is invisible")
	}
	if res.File != "posts/0036-测试4-newigmeek.md" {
		t.Fatalf("file landed on %q, want the canonical post path", res.File)
	}
	data, err := os.ReadFile(filepath.Join(ws, "posts", "0036-测试4-newigmeek.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "新写的正文") {
		t.Fatalf("posts file still holds the old version: %s", data)
	}
	if !strings.Contains(string(data), "labels:") || !strings.Contains(string(data), "随笔") {
		t.Fatalf("local labels not healed from remote: %s", data)
	}
	if fileExists(filepath.Join(ws, "drafts", "测试4-newigmeek.md")) {
		t.Fatal("draft copy should be gone after the move")
	}
}

// 远端确实没标签：仍然要问，答 n（非 tty 取默认 N）就什么都不写。
func TestPublishAsksWhenNeitherSideHasLabels(t *testing.T) {
	ws, app, fake := setupPublishWorkspace(t)
	fake.labels = nil

	_, err := app.runPublish(context.Background(), "", publishOptions{})
	if err == nil {
		t.Fatal("expected a cancel error when nobody has labels")
	}
	if !strings.Contains(err.Error(), "没有标签") {
		t.Fatalf("error should name the cause: %v", err)
	}
	if fake.patched != 0 {
		t.Fatal("cancelling must not touch the issue")
	}
	posts, err := os.ReadFile(filepath.Join(ws, "posts", "0036-测试4-newigmeek.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(posts), "上一版正文") {
		t.Fatalf("cancelling must not rewrite local files: %s", posts)
	}
}

// 远端没标签但用户答 y（--yes 等同于答题通过）：issue 建成无标签，文件留在
// drafts，另一份 posts 旧文件必须让位，不能留下"看起来没更新"的僵尸。
func TestPublishWithoutLabelsDropsStaleCopyWhenConfirmed(t *testing.T) {
	ws, app, fake := setupPublishWorkspace(t)
	fake.labels = nil
	app.Yes = true

	res, err := app.runPublish(context.Background(), "", publishOptions{})
	if err != nil {
		t.Fatalf("confirmed unlabeled publish failed: %v", err)
	}
	if fake.patched == 0 {
		t.Fatal("issue was never updated")
	}
	if !res.NoLabels {
		t.Fatal("result must say the post is invisible on the site")
	}
	if res.File != "drafts/测试4-newigmeek.md" {
		t.Fatalf("label-less issue belongs in drafts, got %q", res.File)
	}
	if !strings.Contains(fake.writeBug, "新写的正文") {
		t.Fatalf("remote body = %q", fake.writeBug)
	}
	if fileExists(filepath.Join(ws, "posts", "0036-测试4-newigmeek.md")) {
		t.Fatal("stale posts copy must be dropped, it holds a body the remote no longer has")
	}
}

// setupSecondRunWorkspace is the reported sequence after `igmeek init`:
// publish #37 without a label (file stays in drafts/), then the author adds
// `labels: [test]` and runs `publish` again.
func setupSecondRunWorkspace(t *testing.T) (string, *App, *fakeGitHub) {
	t.Helper()
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, "igmeek.toml"), "[site]\nrepo = \"o/n\"\n")
	writeFile(t, filepath.Join(ws, "drafts", "测试5-newigmeek.md"),
		"---\ntitle: 测试5-newigmeek\nlabels: [test]\nissue: 37\n---\n\n正文\n")

	fake := &fakeGitHub{t: t, number: 37} // 远端此刻还没有标签
	srv := httptest.NewServer(fake.handler())
	t.Cleanup(srv.Close)

	var out bytes.Buffer
	app := &App{IO: &ui.Printer{Out: &out, Err: &out}, Workdir: ws}
	client := gh.New("t")
	client.HTTP = srv.Client()
	client.APIBase = srv.URL
	client.UploadBase = srv.URL
	app.client = client
	return ws, app, fake
}

// 回归：补上标签再 publish 时，归位不能把待发的草稿从 drafts/ 抢走。旧代码
// 先归一化再解析目标，于是先把文件搬到 posts/、再报 "drafts/ 里没有 .md 文件"，
// 标签一次都没发到 GitHub。
func TestPublishAfterAddingLabelFindsTheHealedDraft(t *testing.T) {
	ws, app, fake := setupSecondRunWorkspace(t)

	res, err := app.runPublish(context.Background(), "", publishOptions{})
	if err != nil {
		t.Fatalf("publish must not fail after healing the layout: %v", err)
	}
	if fake.patched == 0 {
		t.Fatal("the issue was never updated: the label never reached GitHub")
	}
	if len(fake.patchedLabel) != 1 || fake.patchedLabel[0] != "test" {
		t.Fatalf("PATCH sent labels %v, want [test]", fake.patchedLabel)
	}
	if res.NoLabels || len(res.Labels) != 1 || res.Labels[0] != "test" {
		t.Fatalf("result labels = %v (noLabels=%v)", res.Labels, res.NoLabels)
	}
	if res.File != "posts/0037-测试5-newigmeek.md" {
		t.Fatalf("file landed on %q", res.File)
	}
	if res.Previous != "drafts/测试5-newigmeek.md" {
		t.Fatalf("Previous = %q: the editor still holds the pre-heal path, it must be named", res.Previous)
	}
	data, err := os.ReadFile(filepath.Join(ws, "posts", "0037-测试5-newigmeek.md"))
	if err != nil {
		t.Fatalf("the published file is missing: %v", err)
	}
	if !strings.Contains(string(data), "labels: [test]") || !strings.Contains(string(data), "issue: 37") {
		t.Fatalf("frontmatter not kept: %s", data)
	}
	if fileExists(filepath.Join(ws, "drafts", "测试5-newigmeek.md")) {
		t.Fatal("the draft copy must not survive the move")
	}
}

// 归位报告要能回答"我刚挑的文件去哪了"，否则 publish 只能靠重扫目录猜。
func TestNormalizeLayoutReportsMoves(t *testing.T) {
	ws := t.TempDir()
	cfg := config.Default()
	draft := filepath.Join(ws, "drafts", "标题.md")
	writeFile(t, draft, "---\ntitle: 标题\nlabels: [随笔]\nissue: 7\n---\n\n正文\n")

	rep := testApp().normalizeLayout(ws, cfg)
	want := filepath.Join(ws, "posts", "0007-标题.md")
	if rep.Moves[draft] != want {
		t.Fatalf("Moves[%s] = %q, want %q", draft, rep.Moves[draft], want)
	}
	if rep.follow(draft) != want {
		t.Fatalf("follow() = %q", rep.follow(draft))
	}
	if rep.follow(want) != want {
		t.Fatal("a path the heal did not touch must be returned unchanged")
	}
}
