package pihole

import (
	"context"
	"encoding/json"
	"net/http"
)

// RestartDNS asks FTL to restart its DNS resolver.
func (c *Client) RestartDNS(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/action/restartdns", nil, nil, nil, retryNone)
}

// Sessions counts the API sessions the server currently holds.
func (c *Client) Sessions(ctx context.Context) (int, error) {
	var out struct {
		Sessions []json.RawMessage `json:"sessions"`
	}
	if err := c.do(ctx, http.MethodGet, "/auth/sessions", nil, nil, &out, retryNone); err != nil {
		return 0, err
	}
	return len(out.Sessions), nil
}
