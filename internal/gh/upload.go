package gh

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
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
)

// ContentTypeFor returns the upload content type for a path.
func ContentTypeFor(path string) (string, bool) {
	ct, ok := ContentTypes[filepath.Ext(path)]
	return ct, ok
}

// UploadAsset sends one file to the user-attachments endpoint and returns the
// asset URL. This is the undocumented channel the web uploader uses: one POST,
// repo-scoped by numeric repository id, no issue required.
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

	f, err := os.Open(path)
	if err != nil {
		return "", &Error{Kind: KindLocal, Message: err.Error(), Hint: "图片文件不存在或不可读"}
	}
	defer f.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"?"+q.Encode(), f)
	if err != nil {
		return "", err
	}
	req.ContentLength = info.Size()
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "igmeek")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	// Without GetBody a redirect re-reads an exhausted reader.
	req.GetBody = func() (io.ReadCloser, error) { return os.Open(path) }

	start := time.Now()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", &Error{Kind: KindNetwork, Op: "upload " + filepath.Base(path), Err: err,
			Hint: "上传失败（网络）；若在代理后面，确认 https_proxy 可用"}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	c.trackLimit(resp.Header)
	c.trace("POST", endpoint, resp.StatusCode, start)

	var payload struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(body, &payload)

	switch {
	case resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK:
		if payload.URL == "" {
			return "", &Error{Kind: KindServer, Status: resp.StatusCode, Op: "upload",
				Message: "服务端没有返回资源 URL", Hint: "重试一次；仍失败则改用 Plan B（图片走仓库 contents）"}
		}
		return payload.URL, nil
	case resp.StatusCode == http.StatusNotFound:
		// The endpoint answers 404, not 403, when the token cannot write.
		return "", &Error{Kind: KindPermission, Status: 404, Op: "upload " + filepath.Base(path),
			Message: "404",
			Hint:    "附件上传要求对该仓库有写权限：fine-grained token 需勾选该仓库 + Contents/Issues: Read and write"}
	case resp.StatusCode == http.StatusUnprocessableEntity:
		return "", &Error{Kind: KindValidation, Status: 422, Op: "upload " + filepath.Base(path),
			Message: githubMessage(body),
			Hint:    "服务端拒绝了这个文件（可能是体积或类型限制），压缩后再试"}
	case resp.StatusCode == http.StatusTooManyRequests:
		return "", &Error{Kind: KindRateLimit, Status: 429, Op: "upload " + filepath.Base(path),
			Message: githubMessage(body), Hint: rateHint(resp.Header) + "（附件通道与网页上传同源，高频是风控主因）"}
	case resp.StatusCode == http.StatusUnauthorized:
		return "", &Error{Kind: KindAuth, Status: 401, Op: "upload",
			Message: githubMessage(body), Hint: "token 无效或已过期，重新生成后 igmeek login"}
	}

	return "", &Error{Kind: KindServer, Status: resp.StatusCode, Op: "upload " + filepath.Base(path),
		Message: githubMessage(body), Hint: "上传失败，稍后重试"}
}

// UploadFailsWithoutWrite explains the 404-as-permission quirk when a probe
// upload is not desired.
func UploadFailsWithoutWrite() string {
	return "附件上传需要仓库写权限（该端点无写权限时返回 404 而不是 403）"
}
