// Package fname turns a post title into a filename a filesystem will accept.
// The title itself is never rewritten: only the display-layer filename is.
package fname

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const maxLen = 80

var (
	illegalRe = regexp.MustCompile(`[/\\:*?"<>|]`)
	spaceRe   = regexp.MustCompile(`\s+`)
)

// Sanitize applies the documented rules in order: illegal characters to "-",
// collapse whitespace, trim edges and a trailing dot, truncate past 80 chars.
func Sanitize(title string) string {
	name := strings.TrimSpace(title)
	if name == "" {
		return "未命名-" + strconv.FormatInt(time.Now().Unix(), 10)
	}
	name = illegalRe.ReplaceAllString(name, "-")
	name = spaceRe.ReplaceAllString(name, " ")
	name = strings.TrimSpace(name)
	name = strings.Trim(name, ".")
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > maxLen {
		runes := []rune(name)
		name = string(runes[:maxLen-3]) + "..."
	}
	if name == "" {
		return "未命名-" + strconv.FormatInt(time.Now().Unix(), 10)
	}
	return name
}

// Reserve returns a path in dir that does not exist yet. With force=false the
// caller decides whether to overwrite; here " (2)", " (3)" suffixes are chosen.
func Reserve(dir, title, ext string) string {
	base := Sanitize(title)
	candidate := filepath.Join(dir, base+ext)
	if !exists(candidate) {
		return candidate
	}
	for i := 2; i < 1000; i++ {
		candidate = filepath.Join(dir, base+" ("+strconv.Itoa(i)+")"+ext)
		if !exists(candidate) {
			return candidate
		}
	}
	return candidate
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// PostFileName is the canonical name of a published post. The issue number
// leads, so the path is a function of the identity: two posts that happen to
// share a title can never collide, and one post can only ever have one path.
// A draft (issue 0) keeps the bare slug.
func PostFileName(issue int, title string) string {
	slug := Sanitize(title)
	if issue <= 0 {
		return slug + ".md"
	}
	return fmt.Sprintf("%04d-%s.md", issue, slug)
}

// ParseIssue reads the leading issue number off a published filename, so a
// file is self-describing even when .igmeek/index.json is gone. The dash must
// come early and the prefix must be all digits, which keeps dates and ordinary
// hyphenated titles from being mistaken for issue numbers.
func ParseIssue(name string) (int, bool) {
	base := strings.TrimSuffix(name, ".md")
	dash := strings.Index(base, "-")
	if dash <= 0 || dash > 8 {
		return 0, false
	}
	n, err := strconv.Atoi(base[:dash])
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// SlugFromPostName drops the issue prefix, giving the title-ish part used for
// display and for matching a name the user typed.
func SlugFromPostName(name string) string {
	base := strings.TrimSuffix(name, ".md")
	if _, ok := ParseIssue(name); ok {
		return base[strings.Index(base, "-")+1:]
	}
	return base
}

// Relative returns rel as a workspace-relative slash path for the index file.
func Relative(root, target string) string {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return target
	}
	return filepath.ToSlash(rel)
}
