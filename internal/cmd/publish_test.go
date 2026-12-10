package cmd

import (
	"strings"
	"testing"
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
