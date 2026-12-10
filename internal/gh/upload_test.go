package gh

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTempPNG(t *testing.T, size int) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(p, []byte(strings.Repeat("x", size)), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func newUploadClient(srv *httptest.Server) *Client {
	c := New("test-token")
	c.UploadBase = srv.URL
	c.HTTP = srv.Client()
	return c
}

// 现场 bug：GitHub 边缘偶发空 body 的 5xx，一次就判死，整篇发布白做。
func TestUploadRetriesOnceOnTransient5xx(t *testing.T) {
	p := writeTempPNG(t, 32)
	var calls int
	var notes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusBadGateway) // 空 body，和现场一致
			return
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"url":"https://assets.test/ok.png"}`)
	}))
	defer srv.Close()

	c := newUploadClient(srv)
	c.SetNote(func(format string, a ...any) { notes = append(notes, fmt.Sprintf(format, a...)) })

	url, err := c.UploadAsset(context.Background(), 1, p, "image/png")
	if err != nil {
		t.Fatalf("a transient 502 must be retried, got %v", err)
	}
	if url != "https://assets.test/ok.png" {
		t.Fatalf("url = %q", url)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want exactly 2", calls)
	}
	if joined := strings.Join(notes, "\n"); !strings.Contains(joined, "502") || !strings.Contains(joined, "重试") {
		t.Fatalf("the retry should be announced, notes = %v", notes)
	}
}

func TestUploadGivesUpAfterOneRetryWithStatusInMessage(t *testing.T) {
	p := writeTempPNG(t, 32)
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	_, err := newUploadClient(srv).UploadAsset(context.Background(), 1, p, "image/png")
	if err == nil {
		t.Fatal("expected failure after the retry")
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
	msg := err.Error()
	if !strings.Contains(msg, "HTTP 503") {
		t.Fatalf("status code missing from %q", msg)
	}
	e, ok := err.(*Error)
	if !ok || e.Status != http.StatusServiceUnavailable {
		t.Fatalf("error should carry the status, got %#v", err)
	}
	if strings.Contains(msg, ": server") {
		t.Fatalf("the old bare-kind message is back: %q", msg)
	}
}

func TestUploadDoesNotRetryClientErrors(t *testing.T) {
	p := writeTempPNG(t, 32)
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusUnprocessableEntity)
		fmt.Fprint(w, `{"message":"file too large"}`)
	}))
	defer srv.Close()

	_, err := newUploadClient(srv).UploadAsset(context.Background(), 1, p, "image/png")
	if err == nil {
		t.Fatal("422 must fail")
	}
	if calls != 1 {
		t.Fatalf("a 4xx must not be retried, calls = %d", calls)
	}
	if !strings.Contains(err.Error(), "file too large") {
		t.Fatalf("server message lost: %v", err)
	}
}

func TestParseRetryAfter(t *testing.T) {
	h := http.Header{}
	h.Set("Retry-After", "7")
	if d := parseRetryAfter(h); d != 7*time.Second {
		t.Fatalf("d = %v", d)
	}
	h.Set("Retry-After", time.Now().Add(3*time.Second).UTC().Format(http.TimeFormat))
	if d := parseRetryAfter(h); d <= 0 || d > 4*time.Second {
		t.Fatalf("date form d = %v", d)
	}
	h.Set("Retry-After", "9999")
	if d := retryAfter(parseRetryAfter(h)); d != 10*time.Second {
		t.Fatalf("wait should be clamped, got %v", d)
	}
}
