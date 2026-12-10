package fm

import (
	"strings"
	"testing"
)

func TestNoLabelHintIsStripped(t *testing.T) {
	body := NoLabelHint([]string{"随笔", "技术"}) + "\n\n正文第一段。\n"
	if !strings.Contains(body, "还没有标签") {
		t.Fatalf("hint missing: %q", body)
	}
	if !strings.Contains(body, "随笔、技术") {
		t.Fatalf("available labels not suggested: %q", body)
	}
	out := StripNoLabelHint(body)
	if strings.Contains(out, "igmeek:no-label") || strings.Contains(out, "还没有标签") {
		t.Fatalf("hint not stripped: %q", out)
	}
	if !strings.HasPrefix(out, "正文第一段。") {
		t.Fatalf("body not kept clean: %q", out)
	}
}

func TestNoLabelHintFallsBackWithoutRepoLabels(t *testing.T) {
	h := NoLabelHint(nil)
	if !strings.Contains(h, "labels: [随笔]") {
		t.Fatalf("no fallback example: %q", h)
	}
}

func TestStripNoLabelHintLeavesCleanFileAlone(t *testing.T) {
	src := "---\ntitle: x\nlabels: [随笔]\n---\n\n正文\n"
	if got := StripNoLabelHint(src); got != src {
		t.Fatalf("stripped a file without hint: %q", got)
	}
}

func TestStripNoLabelHintOnWholeFile(t *testing.T) {
	src := "---\ntitle: 记一次封号\nlabels: []\n---\n\n" + NoLabelHint(nil) + "\n\n正文第一段。\n"
	out := StripNoLabelHint(src)
	if strings.Contains(out, "igmeek:no-label") {
		t.Fatalf("hint survived: %q", out)
	}
	doc, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "记一次封号" {
		t.Fatalf("frontmatter damaged: %q", out)
	}
	if doc.Body != "正文第一段。\n" {
		t.Fatalf("body = %q", doc.Body)
	}
}
