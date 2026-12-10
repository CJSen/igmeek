package gh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultAPIBase    = "https://api.github.com"
	DefaultUploadBase = "https://uploads.github.com"
	// lowWaterMark is the remaining-quota threshold below which we stop writing.
	// Hitting 429 first is a gamble; reading the header is not.
	lowWaterMark = 50
)

type Client struct {
	HTTP       *http.Client
	Token      string
	APIBase    string
	UploadBase string

	mu        sync.Mutex
	remaining int
	resetAt   time.Time
	verbose   bool
	logf      func(format string, a ...any)
	// noteF carries user-visible one-liners that are not debug detail but
	// explain a pause (a retry, a rate-limit wait).
	noteF func(format string, a ...any)
}

func New(token string) *Client {
	return &Client{
		HTTP:       &http.Client{Timeout: 60 * time.Second},
		Token:      token,
		APIBase:    DefaultAPIBase,
		UploadBase: DefaultUploadBase,
		remaining:  -1,
	}
}

// SetNote routes one-line user-facing remarks (retries, waits) somewhere
// visible without --verbose.
func (c *Client) SetNote(logf func(format string, a ...any)) { c.noteF = logf }

func (c *Client) note(format string, a ...any) {
	if c.noteF != nil {
		c.noteF(format, a...)
	}
}

// SetVerbose routes one line per request to logf.
func (c *Client) SetVerbose(logf func(string, ...any)) {
	c.verbose = true
	c.logf = logf
}

func (c *Client) Remaining() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.remaining
}

func (c *Client) ResetAt() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resetAt
}

type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

func (r *Response) decode(out any) error {
	if out == nil || len(r.Body) == 0 {
		return nil
	}
	return json.Unmarshal(r.Body, out)
}

func (c *Client) Get(ctx context.Context, path string, out any) (*Response, error) {
	return c.do(ctx, http.MethodGet, path, nil, nil, out)
}

func (c *Client) Post(ctx context.Context, path string, in, out any) (*Response, error) {
	body, err := encode(in)
	if err != nil {
		return nil, err
	}
	return c.do(ctx, http.MethodPost, path, body, nil, out)
}

func (c *Client) Patch(ctx context.Context, path string, in, out any) (*Response, error) {
	body, err := encode(in)
	if err != nil {
		return nil, err
	}
	return c.do(ctx, http.MethodPatch, path, body, nil, out)
}

func (c *Client) Put(ctx context.Context, path string, in, out any) (*Response, error) {
	body, err := encode(in)
	if err != nil {
		return nil, err
	}
	return c.do(ctx, http.MethodPut, path, body, nil, out)
}

func (c *Client) Delete(ctx context.Context, path string) (*Response, error) {
	return c.do(ctx, http.MethodDelete, path, nil, nil, nil)
}

func encode(in any) ([]byte, error) {
	if in == nil {
		return nil, nil
	}
	return json.Marshal(in)
}

// url builds an absolute URL for a path that may already be absolute.
func (c *Client) url(path string) string {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path
	}
	if strings.HasPrefix(path, "/") {
		return c.APIBase + path
	}
	return c.APIBase + "/" + path
}

func (c *Client) do(ctx context.Context, method, path string, body []byte, hdr map[string]string, out any) (*Response, error) {
	// Writes are serialized: concurrent writes are the fastest route to a
	// secondary-rate-limit ban.
	if method != http.MethodGet {
		if err := c.writeGate(); err != nil {
			return nil, err
		}
	}

	full := c.url(path)
	start := time.Now()
	var reader io.Reader
	if body != nil {
		reader = strings.NewReader(string(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, full, reader)
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req, method)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, &Error{Kind: KindNetwork, Op: method + " " + path, Err: err,
			Hint: "网络请求失败（若需要代理，先导出 https_proxy/http_proxy）"}
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &Error{Kind: KindNetwork, Op: method + " " + path, Err: err, Hint: "读取响应失败"}
	}

	c.trackLimit(resp.Header)
	c.trace(method, full, resp.StatusCode, start)

	r := &Response{Status: resp.StatusCode, Header: resp.Header, Body: data}
	if resp.StatusCode >= 400 {
		return r, c.classify(method, path, r)
	}
	if err := r.decode(out); err != nil {
		return r, &Error{Kind: KindValidation, Status: resp.StatusCode, Op: method + " " + path + " 响应解析", Err: err,
			Hint: "GitHub 返回了无法解析的响应"}
	}
	return r, nil
}

func (c *Client) applyHeaders(req *http.Request, method string) {
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "igmeek")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if method == http.MethodPost || method == http.MethodPatch || method == http.MethodPut {
		req.Header.Set("Content-Type", "application/json")
	}
}

func (c *Client) trace(method, full string, status int, start time.Time) {
	if !c.verbose || c.logf == nil {
		return
	}
	c.logf("%s %s %d (%s)", method, redact(full), status, time.Since(start).Round(time.Millisecond))
}

func redact(u string) string {
	parsed, err := url.Parse(u)
	if err != nil {
		return u
	}
	q := parsed.Query()
	if q.Get("token") != "" {
		q.Set("token", "***")
		parsed.RawQuery = q.Encode()
	}
	return parsed.String()
}

func (c *Client) trackLimit(h http.Header) {
	raw := h.Get("X-RateLimit-Remaining")
	if raw == "" {
		return
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return
	}
	c.mu.Lock()
	c.remaining = n
	if reset := h.Get("X-RateLimit-Reset"); reset != "" {
		if secs, err := strconv.ParseInt(reset, 10, 64); err == nil {
			c.resetAt = time.Unix(secs, 0)
		}
	}
	c.mu.Unlock()
}

// writeGate refuses writes when the remaining quota is already dangerous.
func (c *Client) writeGate() error {
	c.mu.Lock()
	remaining, resetAt := c.remaining, c.resetAt
	c.mu.Unlock()
	if remaining < 0 || remaining > lowWaterMark {
		return nil
	}
	hint := "API 配额即将耗尽，稍后再试"
	if !resetAt.IsZero() {
		hint = fmt.Sprintf("API 配额仅剩 %d 次，%s 后恢复", remaining, time.Until(resetAt).Round(time.Minute))
	}
	return &Error{Kind: KindRateLimit, Hint: hint}
}

func (c *Client) classify(method, path string, r *Response) *Error {
	msg := githubMessage(r.Body)
	e := &Error{Kind: KindServer, Status: r.Status, Op: method + " " + path, Message: msg}

	// A 404 on a repo the token can't see is the single most common setup
	// error, and its text never says so.
	isRepoPath := strings.HasPrefix(path, "/repos/")

	switch r.Status {
	case http.StatusUnauthorized:
		e.Kind = KindAuth
		e.Hint = "token 无效或已过期：重新生成 fine-grained PAT 后运行 igmeek login --token <新token>"
	case http.StatusForbidden:
		if r.Header.Get("X-RateLimit-Remaining") == "0" || r.Header.Get("Retry-After") != "" {
			e.Kind = KindRateLimit
			e.Hint = rateHint(r.Header)
			break
		}
		e.Kind = KindPermission
		e.Hint = "权限不足：" + permissionHint(method, path)
	case http.StatusNotFound:
		e.Kind = KindNotFound
		if isRepoPath {
			e.Hint = "仓库不存在或 token 没有该仓库的访问权（fine-grained token 必须勾选这个仓库）"
		} else {
			e.Hint = "资源不存在（编号错、或已被删除）"
		}
	case http.StatusConflict:
		e.Kind = KindConflict
		e.Hint = "内容冲突（config.json 的 sha 已变化），重试即可"
	case http.StatusUnprocessableEntity:
		e.Kind = KindValidation
		e.Hint = "GitHub 拒绝了请求内容：" + firstLine(msg)
	case http.StatusTooManyRequests:
		e.Kind = KindRateLimit
		e.Hint = rateHint(r.Header)
	}
	if e.Status >= 500 {
		e.Kind = KindServer
		e.Hint = "GitHub 服务端错误，稍后重试"
	}
	return e
}

func rateHint(h http.Header) string {
	if ra := h.Get("Retry-After"); ra != "" {
		return "触发限流，请等待 " + ra + " 秒后重试"
	}
	reset := h.Get("X-RateLimit-Reset")
	if secs, err := strconv.ParseInt(reset, 10, 64); err == nil {
		return fmt.Sprintf("触发限流，配额将在 %s 恢复", time.Unix(secs, 0).Format("15:04"))
	}
	return "触发限流，请稍后重试"
}

// permissionHint names the missing PAT permission from the request itself,
// because GitHub's 403 body never does.
func permissionHint(method, path string) string {
	switch {
	case strings.Contains(path, "/actions/"):
		return "缺少 Actions: Read and write（否则文章能建但站点不更新）"
	case strings.Contains(path, "/contents/"):
		return "缺少 Contents: Read and write"
	case strings.Contains(path, "/issues"):
		return "缺少 Issues: Read and write"
	case strings.HasPrefix(path, "/graphql"):
		return "仓库写权限不足（置顶需要 push 权限）"
	}
	return "fine-grained token 需对本站点仓库勾选 Contents / Issues / Actions 三项 Read and write"
}

// githubMessage digs the human text out of a GitHub error body.
func githubMessage(body []byte) string {
	var payload struct {
		Message string `json:"message"`
		Errors  []struct {
			Message string `json:"message"`
			Code    string `json:"code"`
			Field   string `json:"field"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return strings.TrimSpace(string(body))
	}
	parts := []string{}
	if payload.Message != "" {
		parts = append(parts, payload.Message)
	}
	for _, e := range payload.Errors {
		if e.Message != "" {
			parts = append(parts, e.Message)
		}
	}
	return strings.Join(parts, "; ")
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// IsNotFound reports whether err is a 404 from this package.
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Kind == KindNotFound
}
