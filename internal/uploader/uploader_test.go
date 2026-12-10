package uploader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CJSen/igmeek/internal/gh"
	"github.com/CJSen/igmeek/internal/store"
)

func TestPrepareBodyReusesCacheAndLogs(t *testing.T) {
	dir := t.TempDir()
	data := []byte("fake-png-bytes")
	if err := os.WriteFile(filepath.Join(dir, "a.png"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])

	im := &store.Images{Repos: map[string]map[string]store.ImageRecord{}, Daily: map[string]int{}}
	im.Put("o/n", sha, store.ImageRecord{URL: "https://example.test/a.png"})

	var logs []string
	u := &Uploader{
		RepoKey:  "o/n",
		Cache:    im,
		MDDir:    dir,
		WorkRoot: dir,
		Logf:     func(format string, a ...any) { logs = append(logs, fmt.Sprintf(format, a...)) },
	}
	out, stats, err := u.PrepareBody(context.Background(), "![](a.png)\n", false)
	if err != nil {
		t.Fatalf("PrepareBody: %v", err)
	}
	if !strings.Contains(out, "https://example.test/a.png") {
		t.Fatalf("url not rewritten: %q", out)
	}
	if stats.Total != 1 || stats.Reused != 1 || stats.Uploaded != 0 {
		t.Fatalf("stats = %+v", stats)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "本地图片 1 张") || !strings.Contains(joined, "复用缓存 a.png") {
		t.Fatalf("logs missing progress lines:\n%s", joined)
	}
}

func TestPrepareBodyReportsMissingImage(t *testing.T) {
	dir := t.TempDir()
	u := &Uploader{
		RepoKey:  "o/n",
		Cache:    &store.Images{Repos: map[string]map[string]store.ImageRecord{}, Daily: map[string]int{}},
		MDDir:    dir,
		WorkRoot: dir,
	}
	_, _, err := u.PrepareBody(context.Background(), "![](nope.png)\n", false)
	if err == nil {
		t.Fatal("expected an error for a missing image")
	}
	if !strings.Contains(err.Error(), "nope.png") {
		t.Fatalf("error does not name the file: %v", err)
	}
}

func TestHumanSize(t *testing.T) {
	cases := map[int64]string{
		512:             "512 B",
		2048:            "2 KB",
		3 * 1024 * 1024: "3.0 MB",
	}
	for in, want := range cases {
		if got := humanSize(in); got != want {
			t.Errorf("humanSize(%d) = %q want %q", in, got, want)
		}
	}
}

// fakeUpload serves one 201 per request until the failAt-th call.
// fakeUpload answers 201 until call failAt, then 500 for every later call, so a
// retry cannot rescue the batch (5xx is retried once by the client).
func fakeUpload(t *testing.T, failAt int) (*httptest.Server, *int) {
	t.Helper()
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if failAt > 0 && calls >= failAt {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"boom"}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, `{"url":"https://assets.test/%s"}`, filepath.Base(r.URL.Query().Get("name")))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func newTestClient(t *testing.T, srv *httptest.Server) *gh.Client {
	t.Helper()
	c := gh.New("test-token")
	c.UploadBase = srv.URL
	return c
}

func putImage(t *testing.T, dir, name, body string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func TestPrepareBodySavesEachUpload(t *testing.T) {
	dir := t.TempDir()
	shaA := putImage(t, dir, "a.png", "first")
	_ = putImage(t, dir, "b.png", "second")

	srv, _ := fakeUpload(t, 2) // a.png succeeds, b.png fails (and its retry too)
	im, err := store.LoadImages(dir)
	if err != nil {
		t.Fatal(err)
	}
	u := &Uploader{
		Client:   newTestClient(t, srv),
		RepoID:   1,
		RepoKey:  "o/n",
		Cache:    im,
		MDDir:    dir,
		WorkRoot: dir,
	}
	if _, _, err := u.PrepareBody(context.Background(), "![](a.png)\n![](b.png)\n", false); err == nil {
		t.Fatal("expected the second upload to fail")
	}

	// The point: a.png is already on disk even though the batch aborted.
	reloaded, err := store.LoadImages(dir)
	if err != nil {
		t.Fatal(err)
	}
	if rec, ok := reloaded.Get("o/n", shaA); !ok || rec.URL == "" {
		t.Fatalf("first image was not persisted: %+v ok=%v", rec, ok)
	}
}

func TestPrepareBodyDetectsChangedImage(t *testing.T) {
	dir := t.TempDir()
	oldSha := putImage(t, dir, "a.png", "v1")

	im, err := store.LoadImages(dir)
	if err != nil {
		t.Fatal(err)
	}
	im.Put("o/n", oldSha, store.ImageRecord{URL: "https://assets.test/old.png"})
	im.PutPath("o/n", "a.png", oldSha)
	if err := im.Save(); err != nil {
		t.Fatal(err)
	}

	newSha := putImage(t, dir, "a.png", "v2-with-more-bytes")
	srv, calls := fakeUpload(t, 0)
	im2, err := store.LoadImages(dir)
	if err != nil {
		t.Fatal(err)
	}
	var logs []string
	u := &Uploader{
		Client:   newTestClient(t, srv),
		RepoID:   1,
		RepoKey:  "o/n",
		Cache:    im2,
		MDDir:    dir,
		WorkRoot: dir,
		Logf:     func(format string, a ...any) { logs = append(logs, fmt.Sprintf(format, a...)) },
	}
	out, stats, err := u.PrepareBody(context.Background(), "![](a.png)\n", false)
	if err != nil {
		t.Fatalf("PrepareBody: %v", err)
	}
	if *calls != 1 {
		t.Fatalf("changed image should be uploaded once, calls = %d", *calls)
	}
	if stats.Changed != 1 || stats.Uploaded != 1 {
		t.Fatalf("stats = %+v", stats)
	}
	if !strings.Contains(out, "https://assets.test/a.png") {
		t.Fatalf("url not rewritten: %q", out)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "内容已变 a.png") || !strings.Contains(joined, "已缓存") {
		t.Fatalf("logs missing change/cache lines:\n%s", joined)
	}
	if sha, ok := im2.PathSha("o/n", "a.png"); !ok || sha != newSha {
		t.Fatalf("path history not updated: %q ok=%v want %q", sha, ok, newSha)
	}
}

func TestPrepareBodySkipsReuploadAfterChangeReverted(t *testing.T) {
	dir := t.TempDir()
	sha := putImage(t, dir, "a.png", "same-bytes")

	im, err := store.LoadImages(dir)
	if err != nil {
		t.Fatal(err)
	}
	im.Put("o/n", sha, store.ImageRecord{URL: "https://assets.test/a.png"})
	im.PutPath("o/n", "a.png", sha)

	srv, calls := fakeUpload(t, 0)
	u := &Uploader{
		Client:   newTestClient(t, srv),
		RepoID:   1,
		RepoKey:  "o/n",
		Cache:    im,
		MDDir:    dir,
		WorkRoot: dir,
	}
	if _, stats, err := u.PrepareBody(context.Background(), "![](a.png)\n", false); err != nil {
		t.Fatal(err)
	} else if stats.Uploaded != 0 || stats.Changed != 0 {
		t.Fatalf("stats = %+v", stats)
	}
	if *calls != 0 {
		t.Fatalf("identical content must not be uploaded, calls = %d", *calls)
	}
}
