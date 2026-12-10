package fm

import (
	"regexp"
	"strings"
)

// The markers below wrap the hint that new leaves in an unlabeled draft. HTML
// comments: invisible in a rendered preview, greppable in the source, and
// removed by one regex when the draft is published.
const (
	hintOpen  = "<!-- igmeek:no-label -->"
	hintClose = "<!-- /igmeek:no-label -->"
)

var hintRe = regexp.MustCompile(`(?s)<!--\s*igmeek:no-label\s*-->.*?<!--\s*/igmeek:no-label\s*-->\n*`)

// NoLabelHint is the block an unlabeled draft shows its author. It sits in the
// body on purpose: the frontmatter is easy to scroll past, the first lines of
// the article are not. available lists the labels the repo already has, so the
// example is one the user can copy without inventing a name.
func NoLabelHint(available []string) string {
	example := "随笔"
	line := "在 frontmatter 里补一行标签再发布，例如 `labels: [" + example + "]`。"
	if len(available) > 0 {
		example = available[0]
		line = "在 frontmatter 里补一行标签再发布，例如 `labels: [" + example + "]`。"
		if len(available) > 1 {
			line += "仓库里已有：" + strings.Join(available, "、") + "。"
		}
	}
	return strings.Join([]string{
		hintOpen,
		"> ⚠️ **这篇还没有标签，Gmeek 不会在站点上显示没有标签的 issue。**",
		">",
		"> " + line,
		">",
		"> 也可以先落一个 issue：`igmeek publish` 会问一次，答 y 才发布，",
		"> 但站点上同样看不到，补上标签后再 `igmeek label <号> +" + example + "`。",
		">",
		"> 这段提示由 publish 自动删除，手工删掉也一样。",
		hintClose,
	}, "\n")
}

// StripNoLabelHint removes every hint block, whether src is a body or a whole
// file. Label added by hand → the hint is dead weight and must not reach the
// issue that readers see.
func StripNoLabelHint(src string) string {
	if !strings.Contains(src, "igmeek:no-label") {
		return src
	}
	out := hintRe.ReplaceAllString(src, "")
	return strings.TrimLeft(out, "\n")
}
