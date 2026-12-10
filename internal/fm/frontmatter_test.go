package fm

import (
	"strings"
	"testing"
	"time"
)

const sample = `---
title: 记一次封号
labels: [随笔, GitHub]
date: 2026-12-10 20:30
pin: true
---

正文第一段。

---

中间的分隔线不能误伤。
`

func TestParseFrontmatter(t *testing.T) {
	doc, err := Parse(sample)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "记一次封号" {
		t.Fatalf("title = %q", doc.Title)
	}
	if len(doc.Labels) != 2 || doc.Labels[1] != "GitHub" {
		t.Fatalf("labels = %v", doc.Labels)
	}
	if !doc.Pin {
		t.Fatal("pin should be true")
	}
	if strings.Contains(doc.Body, "title:") {
		t.Fatal("body still contains frontmatter")
	}
	if !strings.Contains(doc.Body, "中间的分隔线不能误伤") {
		t.Fatal("horizontal rule was eaten")
	}
	if strings.HasPrefix(doc.Body, "\n") {
		t.Fatal("body should not start with newline")
	}
}

func TestParseForeignFrontmatter(t *testing.T) {
	src := `---
title: "Hexo 文章"
date: 2026-01-02 03:04
categories:
  - 技术
  - Go
tags: [笔记]
---
正文
`
	doc, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Labels) != 3 {
		t.Fatalf("labels = %v", doc.Labels)
	}
	if doc.Date != "2026-01-02 03:04" {
		t.Fatalf("date = %q", doc.Date)
	}
	if doc.Title != "Hexo 文章" {
		t.Fatalf("title = %q", doc.Title)
	}
}

func TestStripFrontmatter(t *testing.T) {
	body, had := StripFrontmatter(sample)
	if !had {
		t.Fatal("frontmatter not detected")
	}
	if strings.Contains(body, "labels:") || strings.HasPrefix(body, "---") {
		t.Fatalf("body = %q", body)
	}
	// A file with only a horizontal rule at the top keeps it.
	ruleOnly := "---\njust text\n---\n"
	body2, had2 := StripFrontmatter(ruleOnly)
	if !had2 {
		t.Fatal("should detect frontmatter")
	}
	if body2 != "" {
		t.Fatalf("body = %q", body2)
	}
}

func TestMagicCommentRoundTrip(t *testing.T) {
	doc := Doc{Body: "正文\n", Style: "<style>.a{}</style>", Date: "2026-12-10 20:30"}
	out := doc.OutgoingBody(time.Now())

	if !strings.Contains(out, `"timestamp"`) {
		t.Fatalf("no timestamp: %q", out)
	}
	if !strings.Contains(out, "<style>.a{}</style>") {
		t.Fatalf("style lost: %q", out)
	}

	// Parsing it back must not duplicate the magic comment.
	parsed, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.MagicRaw == "" {
		t.Fatal("magic raw not captured")
	}
	if parsed.Style != "<style>.a{}</style>" {
		t.Fatalf("style = %q", parsed.Style)
	}
	again := parsed.OutgoingBody(time.Now())
	if strings.Count(again, "<!-- ##") != 1 {
		t.Fatalf("magic comment duplicated: %q", again)
	}
}

func TestPullRenderIsStable(t *testing.T) {
	src := "---\ntitle: 标题\nlabels: [随笔]\nissue: 332\nstate: open\n---\n\n正文\n"
	doc, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	rendered := doc.Render()
	again, err := Parse(rendered)
	if err != nil {
		t.Fatal(err)
	}
	if again.Title != doc.Title || again.Issue != 332 || again.State != "open" {
		t.Fatalf("round trip lost fields: %+v", again)
	}
	if strings.TrimSpace(again.Body) != strings.TrimSpace(doc.Body) {
		t.Fatalf("body changed: %q vs %q", again.Body, doc.Body)
	}
}

func TestTimestampFallsBackToNow(t *testing.T) {
	doc := Doc{}
	now := time.Unix(1765000000, 0)
	if got := doc.Timestamp(now); got != now.Unix() {
		t.Fatalf("got %d want %d", got, now.Unix())
	}
}
