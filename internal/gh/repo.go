package gh

import (
	"context"
	"encoding/base64"
	"net/url"
	"strings"
)

func (c *Client) Me(ctx context.Context) (*User, error) {
	var u User
	if _, err := c.Get(ctx, "/user", &u); err != nil {
		return nil, err
	}
	return &u, nil
}

func (c *Client) Repo(ctx context.Context, owner, name string) (*Repo, error) {
	var r Repo
	if _, err := c.Get(ctx, "/repos/"+owner+"/"+name, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func (c *Client) Pages(ctx context.Context, owner, name string) (*Pages, error) {
	var p Pages
	if _, err := c.Get(ctx, "/repos/"+owner+"/"+name+"/pages", &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func (c *Client) Labels(ctx context.Context, owner, name string) ([]Label, error) {
	var out []Label
	path := "/repos/" + owner + "/" + name + "/labels?per_page=100"
	if _, err := c.Get(ctx, path, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// FileContents reads one file from the default branch and decodes it.
func (c *Client) FileContents(ctx context.Context, owner, name, path string) (*ContentFile, string, error) {
	var f ContentFile
	p := "/repos/" + owner + "/" + name + "/contents/" + strings.TrimPrefix(path, "/")
	if _, err := c.Get(ctx, p, &f); err != nil {
		return nil, "", err
	}
	if f.Encoding != "base64" {
		return &f, f.Content, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
	if err != nil {
		return &f, "", err
	}
	return &f, string(raw), nil
}

// FileExists reports whether a path exists on the given ref.
func (c *Client) FileExists(ctx context.Context, owner, name, path string) bool {
	p := "/repos/" + owner + "/" + name + "/contents/" + strings.TrimPrefix(path, "/")
	_, err := c.Get(ctx, p, nil)
	return err == nil
}

// IsWorkflowDispatchable checks that a workflow listens to workflow_dispatch.
func (c *Client) WorkflowSupportsDispatch(ctx context.Context, owner, name, path string) (bool, error) {
	f, content, err := c.FileContents(ctx, owner, name, path)
	if err != nil {
		return false, err
	}
	_ = f
	return strings.Contains(content, "workflow_dispatch"), nil
}

func escapePath(seg string) string { return url.PathEscape(seg) }
