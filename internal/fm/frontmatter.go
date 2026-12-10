package fm

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Doc is one markdown file's metadata plus the body that ships to GitHub.
type Doc struct {
	Title  string
	Labels []string
	Date   string // as the user wrote it; empty means "now"
	Pin    bool
	Issue  int
	State  string // read-only, written by pull
	Style  string
	Script string

	// MagicRaw is the untouched <!-- ##{...}## --> comment pulled from a remote
	// issue. It is re-emitted byte for byte so a pull→publish round trip does
	// not silently drop the timestamp or per-post style.
	MagicRaw string

	// Extra keeps unknown frontmatter keys (Hexo categories, Jekyll tags…) so a
	// user file is never silently stripped down to our own fields.
	Extra map[string]string

	Body string
	// HasFrontmatter records whether the file started with a --- block.
	HasFrontmatter bool
}

var magicRe = regexp.MustCompile(`(?s)<!--\s*##(\{.*?\})##\s*-->`)

// StripFrontmatter returns the body only. It removes the first --- block at the
// top of the file and nothing else, so horizontal rules further down survive.
func StripFrontmatter(src string) (string, bool) {
	lines := strings.Split(src, "\n")
	i := 0
	// Tolerate a UTF-8 BOM and leading blank lines, which editors add.
	if i < len(lines) {
		lines[i] = strings.TrimPrefix(lines[i], "\ufeff")
	}
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	if i >= len(lines) || strings.TrimSpace(lines[i]) != "---" {
		return strings.TrimPrefix(src, "\ufeff"), false
	}
	for j := i + 1; j < len(lines); j++ {
		if strings.TrimSpace(lines[j]) == "---" {
			body := strings.Join(lines[j+1:], "\n")
			return strings.TrimLeft(body, "\n"), true
		}
	}
	return strings.TrimPrefix(src, "\ufeff"), false
}

// BodyFingerprint hashes the body only, ignoring frontmatter and the magic
// comment that publish rewrites on every run. Two files with the same
// fingerprint carry the same article; fields that differ are bookkeeping.
func BodyFingerprint(src string) string {
	body, _ := StripFrontmatter(src)
	body = magicRe.ReplaceAllString(body, "")
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(body), "\n")))
	return hex.EncodeToString(sum[:])
}

// Parse splits a file into metadata and body.
func Parse(src string) (Doc, error) {
	d := Doc{Extra: map[string]string{}}
	src = strings.TrimPrefix(src, "\ufeff")
	lines := strings.Split(src, "\n")

	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	end := -1
	if start < len(lines) && strings.TrimSpace(lines[start]) == "---" {
		d.HasFrontmatter = true
		for j := start + 1; j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == "---" {
				end = j
				break
			}
		}
		if end == -1 {
			return d, fmt.Errorf("frontmatter 未闭合: 第 %d 行的 --- 没有配对的 ---", start+1)
		}
		if err := d.parseBlock(lines[start+1 : end]); err != nil {
			return d, err
		}
		d.Body = strings.Join(lines[end+1:], "\n")
	} else {
		d.Body = strings.Join(lines[start:], "\n")
	}
	d.Body = strings.TrimLeft(d.Body, "\n")

	if m := magicRe.FindString(d.Body); m != "" && d.MagicRaw == "" {
		d.MagicRaw = m
		var payload map[string]any
		if err := json.Unmarshal([]byte(magicRe.FindStringSubmatch(m)[1]), &payload); err == nil {
			d.applyMagic(payload)
		}
	}
	return d, nil
}

func (d *Doc) applyMagic(payload map[string]any) {
	if v, ok := payload["timestamp"].(float64); ok && v > 0 && d.Date == "" {
		d.Date = time.Unix(int64(v), 0).Format("2006-01-02 15:04")
	}
	if v, ok := payload["style"].(string); ok && d.Style == "" {
		d.Style = v
	}
	if v, ok := payload["script"].(string); ok && d.Script == "" {
		d.Script = v
	}
}

func (d *Doc) parseBlock(lines []string) error {
	var lastListKey string
	for idx, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "- ") && lastListKey != "" {
			item := unquote(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- ")))
			if lastListKey == "labels" || lastListKey == "tags" || lastListKey == "categories" {
				d.addLabel(item)
			}
			continue
		}
		colon := strings.Index(line, ":")
		if colon < 0 {
			continue
		}
		key := strings.TrimSpace(line[:colon])
		value := strings.TrimSpace(line[colon+1:])
		lastListKey = ""
		switch key {
		case "title":
			d.Title = scalar(value)
		case "labels", "label", "tags", "categories", "category":
			if value == "" {
				lastListKey = "labels"
				continue
			}
			for _, item := range splitList(value) {
				d.addLabel(item)
			}
		case "date", "published", "created":
			if d.Date == "" {
				d.Date = scalar(value)
			}
		case "pin", "pinned", "top":
			d.Pin = parseBool(scalar(value))
		case "issue":
			if n, err := strconv.Atoi(scalar(value)); err == nil {
				d.Issue = n
			}
		case "state":
			d.State = scalar(value)
		case "style":
			d.Style = scalar(value)
		case "script":
			d.Script = scalar(value)
		case "_raw", "raw_magic":
			raw := scalar(value)
			if strings.Contains(raw, "##") {
				d.MagicRaw = raw
			}
		default:
			d.Extra[key] = scalar(value)
		}
		_ = idx
	}
	return nil
}

func (d *Doc) addLabel(s string) {
	if s == "" {
		return
	}
	for _, existing := range d.Labels {
		if existing == s {
			return
		}
	}
	d.Labels = append(d.Labels, s)
}

// splitList handles both [a, b] and "a, b" forms.
func splitList(v string) []string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "[")
	v = strings.TrimSuffix(v, "]")
	var out []string
	for _, part := range strings.Split(v, ",") {
		item := unquote(strings.TrimSpace(part))
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func scalar(v string) string {
	v = strings.TrimSpace(v)
	// Drop a trailing comment that is not inside quotes.
	if !strings.HasPrefix(v, "\"") && !strings.HasPrefix(v, "'") {
		if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
	}
	return unquote(v)
}

func unquote(v string) string {
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			inner := v[1 : len(v)-1]
			inner = strings.ReplaceAll(inner, `\"`, `"`)
			inner = strings.ReplaceAll(inner, `\'`, `'`)
			return inner
		}
	}
	return v
}

func parseBool(v string) bool {
	switch strings.ToLower(v) {
	case "true", "yes", "1", "on":
		return true
	}
	return false
}

// Timestamp resolves the publish time: the date field if parseable, otherwise
// now. Reported as unix seconds because Gmeek stores it that way.
func (d *Doc) Timestamp(now time.Time) int64 {
	for _, layout := range []string{
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02T15:04:05",
		"2006-01-02",
	} {
		if t, err := time.ParseInLocation(layout, d.Date, time.Local); err == nil {
			return t.Unix()
		}
	}
	return now.Unix()
}

// MagicComment builds the hidden metadata comment Gmeek reads. Key order is
// fixed so round trips stay diff-friendly.
func MagicComment(timestamp int64, style, script string) string {
	parts := []string{fmt.Sprintf(`"timestamp":%d`, timestamp)}
	if style != "" {
		parts = append(parts, `"style":`+jsonString(style))
	}
	if script != "" {
		parts = append(parts, `"script":`+jsonString(script))
	}
	return "<!-- ##{" + strings.Join(parts, ",") + "}## -->"
}

// jsonString encodes a string without HTML escaping: the magic comment holds
// literal <style>/<script> markup, and escaping it makes the payload unreadable
// for anyone inspecting the issue body.
func jsonString(s string) string {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimRight(buf.String(), "\n")
}

// OutgoingBody returns the body to send to GitHub: the author's text with any
// pre-existing magic comment replaced by the current one.
func (d *Doc) OutgoingBody(now time.Time) string {
	body := magicRe.ReplaceAllString(d.Body, "")
	body = strings.TrimRight(body, "\n")
	magic := MagicComment(d.Timestamp(now), d.Style, d.Script)
	if magic == "" {
		return body
	}
	if strings.TrimSpace(body) == "" {
		return magic
	}
	return body + "\n\n" + magic
}

// Render emits the canonical local frontmatter used by pull. Field order is
// stable and the magic comment is kept raw so publish can reproduce it exactly.
func (d *Doc) Render() string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("title: " + quoteIfNeeded(d.Title) + "\n")
	b.WriteString("labels: [" + strings.Join(d.Labels, ", ") + "]\n")
	if d.Date != "" {
		b.WriteString("date: " + d.Date + "\n")
	}
	if d.Pin {
		b.WriteString("pin: true\n")
	}
	if d.Issue > 0 {
		b.WriteString("issue: " + strconv.Itoa(d.Issue) + "\n")
	}
	if d.State != "" {
		b.WriteString("state: " + d.State + "\n")
	}
	if d.Style != "" {
		b.WriteString("style: " + quoteIfNeeded(d.Style) + "\n")
	}
	if d.Script != "" {
		b.WriteString("script: " + quoteIfNeeded(d.Script) + "\n")
	}
	if d.MagicRaw != "" {
		b.WriteString("_raw: " + strconv.Quote(d.MagicRaw) + "\n")
	}
	for _, k := range sortedKeys(d.Extra) {
		b.WriteString(k + ": " + quoteIfNeeded(d.Extra[k]) + "\n")
	}
	b.WriteString("---\n\n")
	body := strings.TrimLeft(d.Body, "\n")
	if body == "" {
		return b.String()
	}
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	b.WriteString(body)
	return b.String()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

func quoteIfNeeded(s string) string {
	if s == "" {
		return `""`
	}
	if strings.ContainsAny(s, ":#[]{}\"'") || strings.HasPrefix(s, " ") || strings.HasSuffix(s, " ") {
		return strconv.Quote(s)
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return strconv.Quote(s)
	}
	return s
}
