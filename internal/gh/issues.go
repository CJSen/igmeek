package gh

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

type IssueListOptions struct {
	State  string // open | closed | all
	Labels []string
	Limit  int // 0 = no limit
}

// ListIssues walks every page. Pull requests are filtered out because the
// issues endpoint returns them too.
func (c *Client) ListIssues(ctx context.Context, owner, name string, opt IssueListOptions) ([]Issue, error) {
	if opt.State == "" {
		opt.State = "all"
	}
	var all []Issue
	page := 1
	for {
		q := url.Values{}
		q.Set("state", opt.State)
		q.Set("per_page", "100")
		q.Set("page", strconv.Itoa(page))
		q.Set("sort", "created")
		q.Set("direction", "desc")
		if len(opt.Labels) > 0 {
			q.Set("labels", strings.Join(opt.Labels, ","))
		}
		path := "/repos/" + owner + "/" + name + "/issues?" + q.Encode()
		var batch []Issue
		resp, err := c.Get(ctx, path, &batch)
		if err != nil {
			return nil, err
		}
		for i := range batch {
			if batch[i].IsPullRequest() {
				continue
			}
			all = append(all, batch[i])
			if opt.Limit > 0 && len(all) >= opt.Limit {
				return all, nil
			}
		}
		next := resp.Header.Get("Link")
		if !hasNext(next) || len(batch) == 0 {
			break
		}
		page++
	}
	return all, nil
}

func hasNext(link string) bool {
	for _, part := range strings.Split(link, ",") {
		if strings.Contains(part, `rel="next"`) {
			return true
		}
	}
	return false
}

func (c *Client) Issue(ctx context.Context, owner, name string, number int) (*Issue, error) {
	var i Issue
	path := fmt.Sprintf("/repos/%s/%s/issues/%d", owner, name, number)
	if _, err := c.Get(ctx, path, &i); err != nil {
		return nil, err
	}
	return &i, nil
}

type IssueWrite struct {
	Title  string   `json:"title,omitempty"`
	Body   string   `json:"body,omitempty"`
	Labels []string `json:"labels,omitempty"`
	State  string   `json:"state,omitempty"`
	// Assignees etc intentionally unsupported: the spec has no user to assign.
}

func (c *Client) CreateIssue(ctx context.Context, owner, name string, w IssueWrite) (*Issue, error) {
	var i Issue
	path := "/repos/" + owner + "/" + name + "/issues"
	if _, err := c.Post(ctx, path, w, &i); err != nil {
		return nil, err
	}
	return &i, nil
}

func (c *Client) UpdateIssue(ctx context.Context, owner, name string, number int, w IssueWrite) (*Issue, error) {
	var i Issue
	path := fmt.Sprintf("/repos/%s/%s/issues/%d", owner, name, number)
	if _, err := c.Patch(ctx, path, w, &i); err != nil {
		return nil, err
	}
	return &i, nil
}

// Pin pins or unpins an issue. REST has no field for this, so it goes over
// GraphQL with the issue's node id.
func (c *Client) Pin(ctx context.Context, nodeID string, pin bool) error {
	if nodeID == "" {
		return LocalError("先取到 issue 的 node_id 再置顶", "issue 缺少 node_id")
	}
	mutation := "mutation($id:ID!){pinIssue(input:{issueId:$id}){issue{id}}}"
	if !pin {
		mutation = "mutation($id:ID!){unpinIssue(input:{issueId:$id}){issue{id}}}"
	}
	payload := map[string]any{
		"query":     mutation,
		"variables": map[string]any{"id": nodeID},
	}
	var out struct {
		Data   map[string]any `json:"data"`
		Errors []struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"errors"`
	}
	resp, err := c.Post(ctx, "/graphql", payload, &out)
	if err != nil {
		return err
	}
	if len(out.Errors) > 0 {
		return &Error{
			Kind:    KindValidation,
			Status:  resp.Status,
			Op:      "graphql pin",
			Message: out.Errors[0].Message,
			Hint:    "置顶失败：确认对仓库有 push 权限，且 issue 未被锁定",
		}
	}
	if out.Data == nil {
		return &Error{Kind: KindValidation, Op: "graphql pin", Message: "返回数据为空", Hint: "置顶失败，重试或到网页手动置顶"}
	}
	return nil
}
