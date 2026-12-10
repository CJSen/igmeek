package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeRepoSpec(t *testing.T) {
	cases := map[string]string{
		"owner/name":                                "owner/name",
		"  owner/name/  ":                           "owner/name",
		"https://github.com/owner/name":             "owner/name",
		"https://github.com/owner/name/":            "owner/name",
		"https://github.com/owner/name.git":         "owner/name",
		"https://github.com/owner/name/tree/main":   "owner/name",
		"http://github.com/owner/name":              "owner/name",
		"github.com/owner/name":                     "owner/name",
		"www.github.com/owner/name":                 "owner/name",
		"git@github.com:owner/name.git":             "owner/name",
		"https://github.com/owner/name/issues":      "owner/name",
		"https://github.com/owner/name/issues?q=is": "owner/name",
	}
	for in, want := range cases {
		got, err := NormalizeRepoSpec(in)
		if err != nil {
			t.Fatalf("NormalizeRepoSpec(%q) error: %v", in, err)
		}
		if got != want {
			t.Errorf("NormalizeRepoSpec(%q) = %q want %q", in, got, want)
		}
	}
}

func TestNormalizeRepoSpecRejects(t *testing.T) {
	for _, in := range []string{"", "   ", "justowner", "https://github.com/"} {
		if _, err := NormalizeRepoSpec(in); err == nil {
			t.Errorf("NormalizeRepoSpec(%q) should fail", in)
		}
	}
}

func TestOwnerRepoAcceptsURL(t *testing.T) {
	c := Default()
	c.Site.Repo = "https://github.com/CJSen/cjsen.github.io"
	owner, name, err := c.OwnerRepo()
	if err != nil {
		t.Fatal(err)
	}
	if owner != "CJSen" || name != "cjsen.github.io" {
		t.Fatalf("got %q/%q", owner, name)
	}
	if got := c.SiteURL(); got != "https://cjsen.github.io" {
		t.Fatalf("SiteURL = %q", got)
	}
}

func TestSaveWritesLabelsBlock(t *testing.T) {
	dir := t.TempDir()
	c := Default()
	c.Site.Repo = "o/n"
	c.Labels = Labels{Available: []string{"随笔", "技术"}, Used: []string{"技术"}, UpdatedAt: "2026-12-10T22:00:00+08:00"}
	if err := c.Save(dir); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "[labels]") {
		t.Fatalf("[labels] block missing:\n%s", data)
	}
	loaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(loaded.Labels.Available, ",") != "随笔,技术" || len(loaded.Labels.Used) != 1 {
		t.Fatalf("labels roundtrip failed: %+v", loaded.Labels)
	}
}
