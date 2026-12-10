package cmd

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CJSen/igmeek/internal/gh"
	"github.com/CJSen/igmeek/internal/ui"
)

// TestEnsureLabelsAssignsDistinctColors covers the real API interaction: two
// missing labels are created in one publish, and each POST must carry a palette
// color that the repo is not already using.
func TestEnsureLabelsAssignsDistinctColors(t *testing.T) {
	existing := "0e8a16"
	var created []struct {
		Name  string `json:"name"`
		Color string `json:"color"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/labels"):
			_ = json.NewEncoder(w).Encode([]gh.Label{{Name: "随笔", Color: "#" + strings.ToUpper(existing)}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/labels"):
			var body struct {
				Name  string `json:"name"`
				Color string `json:"color"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			created = append(created, struct {
				Name  string `json:"name"`
				Color string `json:"color"`
			}{body.Name, body.Color})
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(body)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	c := gh.New("test-token")
	c.APIBase = srv.URL
	app := &App{IO: &ui.Printer{Out: io.Discard, Err: io.Discard}}

	if err := app.ensureLabels(context.Background(), c, "o", "r", []string{"技术", "生活"}); err != nil {
		t.Fatalf("ensureLabels: %v", err)
	}
	if len(created) != 2 {
		t.Fatalf("应创建 2 个标签，实际 %d", len(created))
	}
	seen := map[string]bool{existing: true}
	for _, l := range created {
		if !inPalette(l.Color) {
			t.Fatalf("%s 的颜色 %q 不在调色板内", l.Name, l.Color)
		}
		if seen[l.Color] {
			t.Fatalf("%s 复用了颜色 %q（已有或同批重复）", l.Name, l.Color)
		}
		seen[l.Color] = true
	}
}

func TestEnsureLabelsKeepsExistingLabelsAlone(t *testing.T) {
	var posts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]gh.Label{{Name: "随笔", Color: "ededed"}})
		case r.Method == http.MethodPost:
			posts++
			w.WriteHeader(http.StatusCreated)
		}
	}))
	defer srv.Close()

	c := gh.New("test-token")
	c.APIBase = srv.URL
	app := &App{IO: &ui.Printer{Out: io.Discard, Err: io.Discard}}
	if err := app.ensureLabels(context.Background(), c, "o", "r", []string{"随笔"}); err != nil {
		t.Fatalf("ensureLabels: %v", err)
	}
	if posts != 0 {
		t.Fatalf("已存在的标签不该重建，实际 POST %d 次", posts)
	}
}
