package fname

import (
	"strings"
	"testing"
)

func TestPostFileName(t *testing.T) {
	cases := []struct {
		issue int
		title string
		want  string
	}{
		{42, "记一次封号", "0042-记一次封号.md"},
		{7, "a/b", "0007-a-b.md"},
		{0, "草稿", "草稿.md"},
		{12345, "长号", "12345-长号.md"},
	}
	for _, c := range cases {
		got := PostFileName(c.issue, c.title)
		if got != c.want {
			t.Errorf("PostFileName(%d, %q) = %q, want %q", c.issue, c.title, got, c.want)
		}
	}
	// Two posts sharing a title must never produce the same path.
	if PostFileName(1, "同一个标题") == PostFileName(2, "同一个标题") {
		t.Error("same title, different issues produced the same filename")
	}
}

func TestParseIssue(t *testing.T) {
	cases := map[string]struct {
		issue int
		ok    bool
	}{
		"0042-标题.md":     {42, true},
		"12345-长号.md":    {12345, true},
		"标题.md":          {0, false},
		"未命名-1699999.md": {0, false},
	}
	for name, want := range cases {
		got, ok := ParseIssue(name)
		if ok != want.ok || got != want.issue {
			t.Errorf("ParseIssue(%q) = %d,%v want %d,%v", name, got, ok, want.issue, want.ok)
		}
	}
}

func TestSlugFromPostName(t *testing.T) {
	cases := map[string]string{
		"0042-记一次封号.md": "记一次封号",
		"记一次封号.md":      "记一次封号",
	}
	for in, want := range cases {
		if got := SlugFromPostName(in); got != want {
			t.Errorf("SlugFromPostName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSanitizeNoLongerCollides(t *testing.T) {
	// The old failure: publishing "标题" then another "标题" produced
	// "标题 (2).md". With the issue in the name that cannot happen.
	first := PostFileName(10, "标题")
	second := PostFileName(11, "标题")
	if first == second || strings.Contains(second, "(2)") {
		t.Fatalf("collision: %q vs %q", first, second)
	}
}

func TestSanitize(t *testing.T) {
	cases := map[string]string{
		"记一次封号":              "记一次封号",
		"a/b:c*d?e\"f<g>h|i": "a-b-c-d-e-f-g-h-i",
		"  前后空格  ":           "前后空格",
		"末尾的点.":              "末尾的点",
		"多个   空白":            "多个 空白",
	}
	for in, want := range cases {
		if got := Sanitize(in); got != want {
			t.Errorf("Sanitize(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Sanitize(""); !strings.HasPrefix(got, "未命名-") {
		t.Errorf("empty title should fall back, got %q", got)
	}
	long := strings.Repeat("字", 100)
	got := Sanitize(long)
	if len([]rune(got)) != 80 {
		t.Errorf("truncate length = %d, want 80", len([]rune(got)))
	}
	if !strings.HasSuffix(got, "...") {
		t.Errorf("truncate should end with ..., got %q", got[len(got)-3:])
	}
}
