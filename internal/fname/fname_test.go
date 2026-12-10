package fname

import (
	"strings"
	"testing"
)

func TestSanitize(t *testing.T) {
	cases := map[string]string{
		"记一次封号":            "记一次封号",
		"a/b:c*d?e\"f<g>h|i": "a-b-c-d-e-f-g-h-i",
		"  前后空格  ":        "前后空格",
		"末尾的点.":           "末尾的点",
		"多个   空白":          "多个 空白",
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
