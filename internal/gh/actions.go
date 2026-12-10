package gh

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

func (c *Client) Workflows(ctx context.Context, owner, name string) ([]Workflow, error) {
	var out struct {
		Workflows []Workflow `json:"workflows"`
	}
	path := "/repos/" + owner + "/" + name + "/actions/workflows"
	if _, err := c.Get(ctx, path, &out); err != nil {
		return nil, err
	}
	return out.Workflows, nil
}

// PickWorkflow finds the workflow that publishes the site. Gmeek's file is
// Gmeek.yml; a renamed copy is matched by name prefix instead of guessing.
func (c *Client) PickWorkflow(ctx context.Context, owner, name string) (*Workflow, error) {
	list, err := c.Workflows(ctx, owner, name)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if strings.Contains(strings.ToLower(list[i].Path), "gmeek") {
			return &list[i], nil
		}
	}
	for i := range list {
		if strings.Contains(strings.ToLower(list[i].Name), "gmeek") {
			return &list[i], nil
		}
	}
	if len(list) == 1 {
		return &list[0], nil
	}
	return nil, &Error{
		Kind:    KindNotFound,
		Op:      "定位构建 workflow",
		Message: fmt.Sprintf("找到 %d 个 workflow，无法判断哪个是 Gmeek 构建", len(list)),
		Hint:    "确认 .github/workflows/ 下有 Gmeek.yml",
	}
}

// Dispatch triggers a build. The API returns 204 with no run id, so the caller
// must locate the run by timestamp.
func (c *Client) Dispatch(ctx context.Context, owner, name, workflowPath, ref string) (time.Time, error) {
	t0 := time.Now().UTC()
	file := workflowPath
	if i := strings.LastIndex(file, "/"); i >= 0 {
		file = file[i+1:]
	}
	path := "/repos/" + owner + "/" + name + "/actions/workflows/" + url.PathEscape(file) + "/dispatches"
	_, err := c.Post(ctx, path, map[string]string{"ref": ref}, nil)
	if err != nil {
		return t0, err
	}
	return t0, nil
}

type RunList struct {
	Runs []Run `json:"workflow_runs"`
}

func (c *Client) Runs(ctx context.Context, owner, name, event string, perPage int) ([]Run, error) {
	q := url.Values{}
	q.Set("per_page", fmt.Sprintf("%d", perPage))
	if event != "" {
		q.Set("event", event)
	}
	path := "/repos/" + owner + "/" + name + "/actions/runs?" + q.Encode()
	var out RunList
	if _, err := c.Get(ctx, path, &out); err != nil {
		return nil, err
	}
	return out.Runs, nil
}

func (c *Client) Run(ctx context.Context, owner, name string, id int64) (*Run, error) {
	var r Run
	path := fmt.Sprintf("/repos/%s/%s/actions/runs/%d", owner, name, id)
	if _, err := c.Get(ctx, path, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// FindRun locates the run our action created. Taking "the newest run" reports
// someone else's build as ours when two actions overlap, so candidates are
// filtered by event and creation time.
func (c *Client) FindRun(ctx context.Context, owner, name, event string, since time.Time) (*Run, error) {
	runs, err := c.Runs(ctx, owner, name, event, 20)
	if err != nil {
		return nil, err
	}
	cutoff := since.Add(-10 * time.Second)
	var candidates []Run
	for _, r := range runs {
		if r.CreatedAt.Before(cutoff) {
			continue
		}
		candidates = append(candidates, r)
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].CreatedAt.Before(candidates[j].CreatedAt) })
	return &candidates[0], nil
}
