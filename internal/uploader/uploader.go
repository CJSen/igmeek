// Package uploader turns local image references in a body into asset URLs.
// It is the only place that talks to the attachment channel.
package uploader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/CJSen/igmeek/internal/gh"
	"github.com/CJSen/igmeek/internal/scan"
	"github.com/CJSen/igmeek/internal/store"
)

// Base64Error is returned when a body embeds data: URIs. Publishing those
// as-is makes an enormous issue body, so the caller must confirm first.
type Base64Error struct {
	Count int
	Bytes int64
}

func (e *Base64Error) Error() string {
	return fmt.Sprintf("正文含 %d 处内嵌 base64 图片，解码后约 %.1f MB", e.Count, float64(e.Bytes)/(1024*1024))
}

// ResidualError means the rewrite left a local path behind: a scanner bug, and
// publishing it would silently break images.
type ResidualError struct {
	Paths []string
}

func (e *ResidualError) Error() string {
	return "替换后正文仍残留本地图片路径: " + strings.Join(e.Paths, ", ")
}

type Uploader struct {
	Client  *gh.Client
	RepoID  int64
	RepoKey string // owner/name, the cache partition
	Cache   *store.Images
	// MDDir is the directory of the markdown file; WorkRoot is the workspace.
	MDDir    string
	WorkRoot string
	Delay    time.Duration
	// Logf receives one line per uploaded file.
	Logf func(format string, a ...any)

	uploaded   int
	reused     int
	saveWarned bool
}

type Stats struct {
	Total    int `json:"total"`
	Uploaded int `json:"uploaded"`
	Reused   int `json:"reused"`
	// Changed counts the images whose bytes differ from the last upload of the
	// same path — the reason they were sent again.
	Changed int `json:"changed,omitempty"`
}

func (u *Uploader) logf(format string, a ...any) {
	if u.Logf != nil {
		u.Logf(format, a...)
	}
}

// Resolve maps a markdown path to a file on disk. Relative paths are resolved
// against the markdown file first, then the workspace root, because a pasted
// "images/a.png" is ambiguous between the two.
func (u *Uploader) Resolve(ref string) (string, bool) {
	p := scan.NormPath(ref)
	if p == "" {
		return "", false
	}
	candidates := []string{p}
	if !filepath.IsAbs(p) {
		candidates = []string{filepath.Join(u.MDDir, p), filepath.Join(u.WorkRoot, p)}
	}
	for _, c := range candidates {
		info, err := os.Stat(c)
		if err == nil && info.Mode().IsRegular() {
			return c, true
		}
	}
	return "", false
}

// PrepareBody rewrites every local image reference to its asset URL. It is
// all-or-nothing: one failed upload means no issue is created.
func (u *Uploader) PrepareBody(ctx context.Context, body string, allowBase64 bool) (string, Stats, error) {
	refs := scan.Scan(body)

	var base64Refs []scan.Ref
	for _, r := range refs {
		if strings.HasPrefix(strings.ToLower(r.Path), "data:") {
			base64Refs = append(base64Refs, r)
		}
	}
	if len(base64Refs) > 0 && !allowBase64 {
		var bytes int64
		for _, r := range base64Refs {
			if i := strings.Index(r.Path, ","); i > 0 {
				bytes += int64(len(r.Path)-i-1) * 3 / 4
			}
		}
		return "", Stats{}, &Base64Error{Count: len(base64Refs), Bytes: bytes}
	}

	type job struct {
		ref       string
		key       string // workspace-relative path, the per-path memory key
		disk      string
		sha       string
		prevSha   string
		url       string
		fromCache bool
	}
	var jobs []*job
	byPath := map[string]*job{}

	for _, r := range refs {
		if scan.IsRemote(r.Path) || strings.HasPrefix(strings.ToLower(r.Path), "data:") {
			continue
		}
		if _, ok := byPath[r.Path]; ok {
			continue
		}
		disk, ok := u.Resolve(r.Path)
		if !ok {
			return "", Stats{}, gh.LocalError(
				"路径写错了，或图片不在工作区内；网络图片请用 https:// 开头",
				"找不到本地图片 %s", r.Path)
		}
		sha, size, err := hashFile(disk)
		if err != nil {
			return "", Stats{}, err
		}
		if err := validate(disk, size); err != nil {
			return "", Stats{}, err
		}
		key := u.cacheKey(disk)
		j := &job{ref: r.Path, key: key, disk: disk, sha: sha}
		// Same path, different bytes: the image was edited. Say why it goes up
		// again rather than looking like the cache failed.
		if prev, ok := u.Cache.PathSha(u.RepoKey, key); ok && prev != sha {
			j.prevSha = prev
		}
		if rec, ok := u.Cache.Get(u.RepoKey, sha); ok {
			j.url = rec.URL
			j.fromCache = true
		}
		jobs = append(jobs, j)
		byPath[r.Path] = j
	}

	stats := Stats{Total: len(jobs)}
	pending := 0
	changed := 0
	for _, j := range jobs {
		if j.url == "" {
			pending++
		}
		if j.prevSha != "" && j.url == "" {
			changed++
		}
	}
	if len(jobs) > 0 {
		u.logf("· 本地图片 %d 张（上传 %d，命中缓存 %d）", len(jobs), pending, len(jobs)-pending)
	}
	if changed > 0 {
		u.logf("· 其中 %d 张内容已变（对比上次上传的 hash），会重新上传", changed)
	}
	// Strictly serial with a floor of one second: this channel is the same one
	// the web uploader uses, and burst uploads are the fastest way to a ban.
	for idx, j := range jobs {
		label := fmt.Sprintf("[%d/%d]", idx+1, len(jobs))
		if j.url != "" {
			stats.Reused++
			u.logf("%s 复用缓存 %s", label, filepath.Base(j.disk))
			continue
		}
		ct, ok := gh.ContentTypeFor(j.disk)
		if !ok {
			return "", stats, gh.LocalError("先转成 png/jpg/gif/webp/svg 再发",
				"%s 不是可上传的图片类型", filepath.Base(j.disk))
		}
		var size int64
		if info, err := os.Stat(j.disk); err == nil {
			size = info.Size()
		}
		if j.prevSha != "" {
			stats.Changed++
			u.logf("%s 内容已变 %s（%s → %s）", label, filepath.Base(j.disk),
				shortSHA(j.prevSha), shortSHA(j.sha))
		}
		u.logf("%s 上传 %s（%s）…", label, filepath.Base(j.disk), humanSize(size))
		started := time.Now()
		url, err := u.Client.UploadAsset(ctx, u.RepoID, j.disk, ct)
		if err != nil {
			u.logf("%s ✗ %s 上传失败", label, filepath.Base(j.disk))
			return "", stats, err
		}
		j.url = url
		stats.Uploaded++
		u.uploaded++
		u.Cache.Put(u.RepoKey, j.sha, store.ImageRecord{
			URL:        url,
			Size:       size,
			Repo:       u.RepoKey,
			UploadedAt: time.Now().Format(time.RFC3339),
		})
		u.Cache.PutPath(u.RepoKey, j.key, j.sha)
		// Persist per image, not at the end of the batch: if image 9 of 10
		// fails the process exits, and an unsaved cache means re-uploading the
		// 8 that already succeeded.
		note := ""
		if u.persist() {
			note = "，已缓存"
		}
		u.logf("%s ✓ %s → %s（%s%s）", label, filepath.Base(j.disk), url,
			time.Since(started).Round(time.Millisecond), note)
		if j != jobs[len(jobs)-1] && u.Delay > 0 {
			select {
			case <-ctx.Done():
				return "", stats, ctx.Err()
			case <-time.After(u.Delay):
			}
		}
	}
	if stats.Uploaded > 0 {
		u.logf("· 图片完成: 上传 %d，复用 %d", stats.Uploaded, stats.Reused)
	}

	out := scan.Rewrite(body, refs, func(ref string) (string, bool) {
		j, ok := byPath[ref]
		if !ok || j.url == "" {
			return "", false
		}
		return j.url, true
	})

	// Self-check: a leftover local path means the scanner or the rewriter
	// missed something, and shipping that loses the image silently.
	var residual []string
	for _, r := range scan.Scan(out) {
		if scan.IsRemote(r.Path) || strings.HasPrefix(strings.ToLower(r.Path), "data:") {
			continue
		}
		residual = append(residual, r.Path)
	}
	if len(residual) > 0 {
		return "", stats, &ResidualError{Paths: residual}
	}
	return out, stats, nil
}

// persist writes the cache to disk right away and reports whether it worked.
// A failed write is warned once: repeating it per image would bury the actual
// upload lines.
func (u *Uploader) persist() bool {
	if u.Cache == nil {
		return false
	}
	if err := u.Cache.Save(); err != nil {
		if !u.saveWarned {
			u.saveWarned = true
			u.logf("· 警告: 图片缓存写入失败（%v），本次已传的图下次可能重传", err)
		}
		return false
	}
	return true
}

// cacheKey names a file inside the workspace so the same image referenced as
// "images/a.png" and "./images/a.png" shares one history entry.
func (u *Uploader) cacheKey(disk string) string {
	if rel, err := filepath.Rel(u.WorkRoot, disk); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(disk)
}

func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// humanSize renders a byte count the way the upload log reads best.
func humanSize(n int64) string {
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.0f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func validate(path string, size int64) error {
	ct, ok := gh.ContentTypeFor(path)
	if !ok {
		return gh.LocalError("先转成 png/jpg/gif/webp/svg 再发",
			"%s 不是可上传的图片类型", filepath.Base(path))
	}
	limit := gh.MaxImageBytes
	if strings.HasPrefix(ct, "video/") {
		limit = gh.MaxVideoBytes
	}
	if size > limit {
		return gh.LocalError("压缩到 10MB 以内再发（GitHub 附件通道的图片上限）",
			"%s 有 %.1f MB，超过 %d MB 上限", filepath.Base(path), float64(size)/(1024*1024), limit/(1024*1024))
	}
	if size == 0 {
		return errors.New(filepath.Base(path) + " 是空文件")
	}
	return nil
}
