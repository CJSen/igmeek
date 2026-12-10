package gh

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ContentTypes maps the extensions the attachment endpoint accepts onto the
// content_type it expects. Extension is the only check GitHub makes; mislabeled
// bytes still upload.
var ContentTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".svg":  "image/svg+xml",
	".mp4":  "video/mp4",
	".mov":  "video/quicktime",
	".webm": "video/webm",
}

const (
	// MaxImageBytes mirrors gh's image bound (10 MiB, inclusive).
	MaxImageBytes int64 = 10 * 1024 * 1024
	// MaxVideoBytes is plan-dependent server side; this is the generous bound.
	MaxVideoBytes int64 = 100 * 1024 * 1024

	// uploadAttempts is one try plus one retry. GitHub's edge answers the
	// attachment endpoint with an empty-bodied 5xx now and then; the request is
	// fine and succeeds a second later, so failing the whole publish on the
	// first blip wastes an entire article.
	uploadAttempts = 2
)

// ContentTypeFor returns the upload content type for a path.
func ContentTypeFor(path string) (string, bool) {
	ct, ok := ContentTypes[filepath.Ext(path)]
	return ct, ok
}

// UploadAsset sends one file to the user-attachments endpoint and returns the
// asset URL. This is the undocumented channel the web uploader uses: one POST,
// repo-scoped by numeric repository id, no issue required.
//
// A transient failure is retried once. Retrying is safe in the sense that
// matters here: the caller only reaches this point after checking the sha256
// cache, and a request that never got a 2xx left no asset behind.
func (c *Client) UploadAsset(ctx context.Context, repoID int64, path, contentType string) (string, error) {
	if repoID <= 0 {
		return "", LocalError("先取仓库的数字 id（GET /repos/{o}/{r} 的 id 字段）", "缺少 repository_id")
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", &Error{Kind: KindLocal, Message: err.Error(), Hint: "图片文件不存在或不可读"}
	}

	endpoint := c.UploadBase + "/user-attachments/assets"
	q := url.Values{}
	q.Set("name", filepath.Base(path))
	q.Set("content_type", contentType)
	q.Set("repository_id", strconv.FormatInt(repoID, 10))
	target := endpoint + "?" + q.Encode()

	var last error
	for attempt := 1; attempt <= uploadAttempts; attempt++ {
		url, err := c.uploadOnce(ctx, target, path, info.Size())
		if err == nil {
			return url, nil
		}
		last = err
		var e *Error
		if attempt == uploadAttempts || !errors.As(err, &e) || !e.Retryable() {
			break
		}
		wait := time.Second
		if e.Status == http.StatusTooManyRequests {
			wait = retryAfter(e.RetryAfter)
		}
		status := e.Status
		if status == 0 {
			status = http.StatusRequestTimeout
		}
		c.note("· %s 上传遇到 HTTP %d，%s后重试一次…", filepath.Base(path), status, shortWait(wait))
		select {
		case <-ctx.Done():
			return "", err
		case <-time.After(wait):
		}
	}
	return "", last
}

// uploadOnce performs a single POST. Errors carry the status code and a body
// excerpt, because "server" alone tells nobody anything.
func (c *Client) uploadOnce(ctx context.Context, target, path string, size int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", &Error{Kind: KindLocal, Message: err.Error(), Hint: "图片文件不存在或不可读"}
	}
	defer f.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, f)
	if err != nil {
		return "", err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "igmeek")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	// Without GetBody a redirect re-reads an exhausted reader.
	req.GetBody = func() (io.ReadCloser, error) { return os.Open(path) }

	name := filepath.Base(path)
	start := time.Now()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", &Error{Kind: KindNetwork, Op: "upload " + name, Err: err,
			Hint: "上传失败（网络）；若在代理后面，确认 https_proxy 可用"}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	c.trackLimit(resp.Header)
	c.trace("POST", target, resp.StatusCode, start)

	var payload struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(body, &payload)
	op := "upload " + name

	switch {
	case resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK:
		if payload.URL == "" {
			return "", &Error{Kind: KindServer, Status: resp.StatusCode, Op: op,
				Message: "服务端没有返回资源 URL", Hint: "重试一次；仍失败则改用 Plan B（图片走仓库 contents）"}
		}
		return payload.URL, nil
	case resp.StatusCode == http.StatusNotFound:
		// The endpoint answers 404, not 403, when the token cannot write.
		return "", &Error{Kind: KindPermission, Status: 404, Op: op,
			Message: "404",
			Hint:    "附件上传要求对该仓库有写权限：fine-grained token 需勾选该仓库 + Contents/Issues: Read and write"}
	case resp.StatusCode == http.StatusUnauthorized:
		return "", &Error{Kind: KindAuth, Status: 401, Op: op,
			Message: statusMessage(resp.StatusCode, body), Hint: "token 无效或已过期，重新生成后 igmeek login"}
	case resp.StatusCode == http.StatusForbidden:
		return "", &Error{Kind: KindPermission, Status: 403, Op: op,
			Message: statusMessage(resp.StatusCode, body),
			Hint:    "被 GitHub 拒绝：确认 token 对该仓库有写权限；若权限没问题，多半是风控/组织策略，隔几分钟再发"}
	case resp.StatusCode == http.StatusUnprocessableEntity:
		return "", &Error{Kind: KindValidation, Status: 422, Op: op,
			Message: statusMessage(resp.StatusCode, body),
			Hint:    "服务端拒绝了这个文件（可能是体积或类型限制），压缩后再试"}
	case resp.StatusCode == http.StatusRequestEntityTooLarge:
		return "", &Error{Kind: KindValidation, Status: 413, Op: op,
			Message: statusMessage(resp.StatusCode, body),
			Hint:    "文件超过通道上限：图片 10 MiB、视频 100 MiB（含）"}
	case resp.StatusCode == http.StatusUnsupportedMediaType:
		return "", &Error{Kind: KindValidation, Status: 415, Op: op,
			Message: statusMessage(resp.StatusCode, body),
			Hint:    "这个扩展名不在白名单：png/jpg/jpeg/gif/webp/svg/mp4/mov/webm"}
	case resp.StatusCode == http.StatusTooManyRequests:
		return "", &Error{Kind: KindRateLimit, Status: 429, Op: op,
			Message: statusMessage(resp.StatusCode, body), RetryAfter: parseRetryAfter(resp.Header),
			Hint: rateHint(resp.Header) + "（附件通道与网页上传同源，高频是风控主因）"}
	case resp.StatusCode >= 500:
		return "", &Error{Kind: KindServer, Status: resp.StatusCode, Op: op,
			Message: statusMessage(resp.StatusCode, body),
			Hint:    "GitHub 侧瞬时错误（已自动重试一次）；仍失败就隔一会儿再发，与本地文件和 token 无关"}
	}

	return "", &Error{Kind: KindServer, Status: resp.StatusCode, Op: op,
		Message: statusMessage(resp.StatusCode, body),
		Hint:    "上传失败：响应状态码不在预期内，带 --verbose 可看完整请求"}
}

// statusMessage is what a user sees for an unexpected status: the JSON message
// when GitHub gave one, otherwise "HTTP 502" plus whatever the body said, so an
// empty-bodied edge error is still identifiable instead of being reported as
// the bare word "server".
func statusMessage(status int, body []byte) string {
	if msg := githubMessage(body); msg != "" && !strings.HasPrefix(strings.TrimSpace(msg), "<") {
		return msg
	}
	excerpt := bodyExcerpt(body)
	if excerpt == "" {
		return "HTTP " + strconv.Itoa(status) + "（响应体为空）"
	}
	return "HTTP " + strconv.Itoa(status) + ": " + excerpt
}

// bodyExcerpt flattens an error body into one short line. HTML shows up when a
// gateway answers instead of GitHub; the tag soup is useless but the title is
// not.
func bodyExcerpt(body []byte) string {
	s := strings.TrimSpace(string(body))
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "<") {
		var kept strings.Builder
		inTag := false
		for _, r := range s {
			switch {
			case r == '<':
				inTag = true
			case r == '>':
				inTag = false
				kept.WriteByte(' ')
			case !inTag:
				kept.WriteRune(r)
			}
		}
		s = kept.String()
	}
	s = strings.Join(strings.Fields(s), " ")
	if runes := []rune(s); len(runes) > 160 {
		s = string(runes[:160]) + "…"
	}
	return s
}

// parseRetryAfter reads Retry-After (seconds or an HTTP date) as a duration.
func parseRetryAfter(h http.Header) time.Duration {
	raw := strings.TrimSpace(h.Get("Retry-After"))
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// shortWait renders a wait for a one-line log: "1 秒" not "1.000s".
func shortWait(d time.Duration) string {
	if d < time.Second {
		return d.Round(100 * time.Millisecond).String()
	}
	return strconv.Itoa(int(d.Round(time.Second)/time.Second)) + " 秒"
}

// retryAfter clamps the server hint: a long Retry-After must not hang the CLI,
// and "0" still deserves a beat before the retry.
func retryAfter(d time.Duration) time.Duration {
	switch {
	case d <= 0:
		return time.Second
	case d > 10*time.Second:
		return 10 * time.Second
	}
	return d
}

// UploadFailsWithoutWrite explains the 404-as-permission quirk when a probe
// upload is not desired.
func UploadFailsWithoutWrite() string {
	return "附件上传需要仓库写权限（该端点无写权限时返回 404 而不是 403）"
}
