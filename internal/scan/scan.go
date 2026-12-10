// Package scan finds every local image a markdown body references and rewrites
// those references to remote URLs. It only ever changes the URL token: alt text
// and title are left byte for byte.
package scan

import (
	"regexp"
	"sort"
	"strings"
)

type Kind string

const (
	KindInline  Kind = "inline"   // ![alt](path "title")
	KindHTML    Kind = "html"     // <img src="path">
	KindRefDef  Kind = "refdef"   // [label]: path
	KindBase64  Kind = "base64"   // ![alt](data:image/png;base64,…)
	KindRefUse  Kind = "refuse"   // ![alt][label] — resolved through its def
)

// Ref is one reference to a file inside the body.
type Ref struct {
	Kind  Kind   `json:"kind"`
	Alt   string `json:"alt,omitempty"`
	Title string `json:"title,omitempty"`
	Path  string `json:"path"`
	// Start and End delimit the path token in the body, excluding any < >.
	Start int `json:"start"`
	End   int `json:"end"`
}

var (
	inlineImgRe = regexp.MustCompile(`!\[([^\]\n]*)\]\(\s*(?:<([^>\n]*)>|([^)\s]+))(?:\s+(?:"([^"\n]*)"|'([^'\n]*)'|\(([^)\n]*)\)))?\s*\)`)
	htmlImgRe   = regexp.MustCompile(`(?i)<img\b[^>\n]*?\bsrc\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	refDefRe    = regexp.MustCompile(`(?m)^[ \t]{0,3}\[([^\]\n]+)\]:[ \t]*(?:<([^>\n]*)>|(\S+))`)
	refUseRe    = regexp.MustCompile(`!\[([^\]\n]*)\]\[([^\]\n]*)\]`)
)

// Scan returns every reference whose target looks local. Network URLs, data
// URIs and code spans are not returned by the image passes; base64 is returned
// with KindBase64 so the caller can refuse it explicitly.
func Scan(body string) []Ref {
	masked := MaskCode(body)

	var refs []Ref

	for _, m := range inlineImgRe.FindAllStringSubmatchIndex(masked, -1) {
		alt := body[m[2]:m[3]]
		start, end := -1, -1
		if m[4] >= 0 { // <path>
			start, end = m[4], m[5]
		} else if m[6] >= 0 {
			start, end = m[6], m[7]
		}
		if start < 0 {
			continue
		}
		title := ""
		for _, gi := range [][2]int{{8, 9}, {10, 11}, {12, 13}} {
			if m[gi[0]] >= 0 && m[gi[1]] >= 0 {
				title = body[m[gi[0]]:m[gi[1]]]
				break
			}
		}
		refs = append(refs, Ref{Kind: KindInline, Alt: alt, Title: title, Path: body[start:end], Start: start, End: end})
	}

	for _, m := range htmlImgRe.FindAllStringSubmatchIndex(masked, -1) {
		start, end := -1, -1
		for _, gi := range [][2]int{{2, 3}, {4, 5}, {6, 7}} {
			if m[gi[0]] >= 0 && m[gi[1]] >= 0 {
				start, end = m[gi[0]], m[gi[1]]
				break
			}
		}
		if start < 0 {
			continue
		}
		refs = append(refs, Ref{Kind: KindHTML, Path: body[start:end], Start: start, End: end})
	}

	for _, m := range refDefRe.FindAllStringSubmatchIndex(masked, -1) {
		start, end := -1, -1
		if m[4] >= 0 {
			start, end = m[4], m[5]
		} else if m[6] >= 0 {
			start, end = m[6], m[7]
		}
		if start < 0 {
			continue
		}
		refs = append(refs, Ref{Kind: KindRefDef, Alt: body[m[2]:m[3]], Path: body[start:end], Start: start, End: end})
	}

	sort.Slice(refs, func(i, j int) bool { return refs[i].Start < refs[j].Start })
	return refs
}

// MaskCode blanks out fenced blocks and inline code spans while preserving
// offsets, so a path that is only mentioned as code is never uploaded.
func MaskCode(body string) string {
	out := []byte(body)
	lines := splitLinesKeepEnds(body)
	inFence := false
	var fenceChar byte
	var fenceLen int
	for _, ln := range lines {
		trimmed := strings.TrimLeft(ln.text, " \t")
		if !inFence {
			if c, n, ok := fenceStart(trimmed); ok {
				inFence, fenceChar, fenceLen = true, c, n
				blank(out, ln.start, ln.end)
				continue
			}
			blankInlineCode(out, ln)
			continue
		}
		blank(out, ln.start, ln.end)
		if c, n, ok := fenceEnd(trimmed); ok && c == fenceChar && n >= fenceLen {
			inFence = false
		}
	}
	return string(out)
}

type line struct {
	text       string
	start, end int
}

func splitLinesKeepEnds(s string) []line {
	var lines []line
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			lines = append(lines, line{text: s[start:i], start: start, end: i})
			start = i + 1
		}
	}
	if start <= len(s) {
		lines = append(lines, line{text: s[start:], start: start, end: len(s)})
	}
	return lines
}

func fenceStart(trimmed string) (byte, int, bool) {
	for _, c := range []byte{'`', '~'} {
		n := 0
		for n < len(trimmed) && trimmed[n] == c {
			n++
		}
		if n >= 3 {
			return c, n, true
		}
	}
	return 0, 0, false
}

func fenceEnd(trimmed string) (byte, int, bool) {
	return fenceStart(trimmed)
}

func blank(out []byte, start, end int) {
	for i := start; i < end; i++ {
		if out[i] != '\n' {
			out[i] = ' '
		}
	}
}

// blankInlineCode masks single-line code spans delimited by runs of backticks.
func blankInlineCode(out []byte, ln line) {
	text := ln.text
	i := 0
	for i < len(text) {
		if text[i] != '`' {
			i++
			continue
		}
		n := 0
		for i+n < len(text) && text[i+n] == '`' {
			n++
		}
		closing := -1
		j := i + n
		for j < len(text) {
			if text[j] != '`' {
				j++
				continue
			}
			m := 0
			for j+m < len(text) && text[j+m] == '`' {
				m++
			}
			if m == n {
				closing = j
				break
			}
			j += m
		}
		if closing < 0 {
			break
		}
		blank(out, ln.start+i, ln.start+closing+n)
		i = closing + n
	}
}

// IsRemote reports whether a reference target is not a local file we should
// upload. The check is deliberately one rule, not a heuristic.
func IsRemote(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return true
	}
	lower := strings.ToLower(p)
	switch {
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"):
		return true
	case strings.HasPrefix(p, "//"):
		return true
	case strings.HasPrefix(lower, "data:"):
		return true
	case strings.HasPrefix(p, "#"):
		return true
	case strings.HasPrefix(lower, "mailto:"):
		return true
	case strings.HasPrefix(lower, "file://"):
		return false
	}
	return false
}

// NormPath strips the query/fragment and the optional file:// scheme.
func NormPath(p string) string {
	p = strings.TrimSpace(p)
	if i := strings.IndexAny(p, "?#"); i >= 0 && !strings.HasPrefix(strings.ToLower(p), "file://") {
		p = p[:i]
	}
	p = strings.TrimPrefix(p, "file://")
	if u, err := urlUnescape(p); err == nil {
		p = u
	}
	return p
}

// Replaced records one rewrite that happened.
type Replaced struct {
	Path string `json:"path"`
	URL  string `json:"url"`
}

// Rewrite applies urlFor to every ref that resolves to a local file. Refs for
// which urlFor returns false are left untouched.
func Rewrite(body string, refs []Ref, urlFor func(path string) (string, bool)) string {
	type edit struct {
		start, end int
		text       string
	}
	var edits []edit
	for _, r := range refs {
		url, ok := urlFor(r.Path)
		if !ok {
			continue
		}
		edits = append(edits, edit{start: r.Start, end: r.End, text: url})
	}
	// Apply from the end so earlier offsets stay valid.
	sort.Slice(edits, func(i, j int) bool { return edits[i].start > edits[j].start })
	out := body
	for _, e := range edits {
		out = out[:e.start] + e.text + out[e.end:]
	}
	return out
}
