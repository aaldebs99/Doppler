package pihole

import (
	"context"
	"net/http"
	"net/url"
)

// Group is a Pi-hole group. A null comment decodes to "".
type Group struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Comment string `json:"comment"`
	Enabled bool   `json:"enabled"`
}

// GroupInput is the writable part of a group.
type GroupInput struct {
	Name    string
	Comment string
	Enabled bool
}

type groupBody struct {
	Name    string `json:"name"`
	Comment string `json:"comment"`
	Enabled bool   `json:"enabled"`
}

func (g GroupInput) body() groupBody {
	return groupBody(g)
}

// Groups lists all groups.
func (c *Client) Groups(ctx context.Context) ([]Group, error) {
	var out struct {
		Groups []Group `json:"groups"`
	}
	if err := c.do(ctx, http.MethodGet, "/groups", nil, nil, &out, retryNone); err != nil {
		return nil, err
	}
	return out.Groups, nil
}

// AddGroup creates a group.
func (c *Client) AddGroup(ctx context.Context, g GroupInput) error {
	return c.write(ctx, http.MethodPost, "/groups", nil, g.body(), retryAdd)
}

// UpdateGroup updates the group called name.
func (c *Client) UpdateGroup(ctx context.Context, name string, g GroupInput) error {
	return c.write(ctx, http.MethodPut, "/groups/"+escapeItem(name), nil, g.body(), retryNone)
}

// DeleteGroup removes the group called name.
func (c *Client) DeleteGroup(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/groups/"+escapeItem(name), nil, nil, nil, retryDelete)
}

// processedResult is the part of a write response that can carry per-item failures on a 2xx.
type processedResult struct {
	Processed struct {
		Errors []struct {
			Item  string `json:"item"`
			Error string `json:"error"`
		} `json:"errors"`
	} `json:"processed"`
}

// write sends a mutating request and turns per-item errors in a 2xx answer into an *APIError.
func (c *Client) write(ctx context.Context, method, path string, query url.Values, body any, policy retryPolicy) error {
	var res processedResult
	if err := c.do(ctx, method, path, query, body, &res, policy); err != nil {
		return err
	}
	if len(res.Processed.Errors) == 0 {
		return nil
	}
	target, err := c.buildURL(path, query)
	escaped := path
	if err == nil {
		escaped = target.EscapedPath()
	}
	return &APIError{Method: method, Path: escaped, Status: http.StatusCreated, Message: res.Processed.Errors[0].Error}
}
