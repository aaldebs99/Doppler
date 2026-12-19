package pihole

import (
	"context"
	"net/http"
)

// AdList is an adlist with the IDs of the groups it belongs to.
type AdList struct {
	Address string `json:"address"`
	Groups  []int  `json:"groups"`
}

// ClientEntry is a client with the IDs of the groups it belongs to.
type ClientEntry struct {
	Client string `json:"client"`
	Groups []int  `json:"groups"`
}

// AdLists lists all adlists.
func (c *Client) AdLists(ctx context.Context) ([]AdList, error) {
	var out struct {
		Lists []AdList `json:"lists"`
	}
	if err := c.do(ctx, http.MethodGet, "/lists", nil, nil, &out, retryNone); err != nil {
		return nil, err
	}
	return out.Lists, nil
}

// Clients lists all clients.
func (c *Client) Clients(ctx context.Context) ([]ClientEntry, error) {
	var out struct {
		Clients []ClientEntry `json:"clients"`
	}
	if err := c.do(ctx, http.MethodGet, "/clients", nil, nil, &out, retryNone); err != nil {
		return nil, err
	}
	return out.Clients, nil
}
