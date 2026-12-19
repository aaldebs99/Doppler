package pihole

import (
	"context"
	"fmt"
	"net/http"
)

// Login opens a session. It is a no-op without a password. A server that answers with a valid
// session but no SID needs no authentication, in which case nothing is stored.
func (c *Client) Login(ctx context.Context) error {
	if c.password == "" {
		return nil
	}
	var resp struct {
		Session struct {
			Valid bool    `json:"valid"`
			SID   *string `json:"sid"`
		} `json:"session"`
	}
	body := map[string]string{"password": c.password}
	err := c.do(ctx, http.MethodPost, "/auth", nil, body, &resp, retryNone)
	if ae := asAPIError(err); ae != nil && ae.Status == http.StatusUnauthorized {
		return fmt.Errorf("authentication failed for %s: %w", c.baseURL, err)
	}
	if err != nil {
		return fmt.Errorf("login to %s: %w", c.baseURL, err)
	}
	if !resp.Session.Valid {
		return fmt.Errorf("authentication failed for %s", c.baseURL)
	}
	if resp.Session.SID != nil && *resp.Session.SID != "" {
		c.setSession(*resp.Session.SID)
	}
	return nil
}

// Logout deletes the session, if any. The SID is always forgotten; a session the server has
// already dropped (401/404) counts as success.
func (c *Client) Logout(ctx context.Context) error {
	if c.session() == "" {
		return nil
	}
	err := c.do(ctx, http.MethodDelete, "/auth", nil, nil, nil, retryNone)
	c.setSession("")
	if ae := asAPIError(err); ae != nil &&
		(ae.Status == http.StatusUnauthorized || ae.Status == http.StatusNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("logout from %s: %w", c.baseURL, err)
	}
	return nil
}
