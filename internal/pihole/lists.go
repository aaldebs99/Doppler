package pihole

import (
	"context"
	"net/http"
	"net/url"
)

// AdListType says whether an adlist allows or blocks the domains it holds. It is distinct from
// the domain list types (allow/deny).
type AdListType string

// Adlist types.
const (
	AdListAllow AdListType = "allow"
	AdListBlock AdListType = "block"
)

// AdList is an adlist with the IDs of the groups it belongs to. A null comment decodes to "".
// Type is not validated on read.
type AdList struct {
	Address string     `json:"address"`
	Type    AdListType `json:"type"`
	Comment string     `json:"comment"`
	Groups  []int      `json:"groups"`
	Enabled bool       `json:"enabled"`
}

// AdListInput is the writable part of an adlist.
type AdListInput struct {
	Address string
	Type    AdListType
	Comment string
	Groups  []int
	Enabled bool
}

// ClientEntry is a client with the IDs of the groups it belongs to. A null comment decodes to "".
type ClientEntry struct {
	Client  string `json:"client"`
	Comment string `json:"comment"`
	Groups  []int  `json:"groups"`
}

// ClientInput is the writable part of a client.
type ClientInput struct {
	Client  string
	Comment string
	Groups  []int
}

func adListQuery(t AdListType) url.Values {
	return url.Values{"type": {string(t)}}
}

// AddAdList creates an adlist. The type travels as a query parameter, not in the body.
func (c *Client) AddAdList(ctx context.Context, a AdListInput) error {
	body := struct {
		Address string `json:"address"`
		Comment string `json:"comment"`
		Groups  []int  `json:"groups"`
		Enabled bool   `json:"enabled"`
	}{a.Address, a.Comment, nonNil(a.Groups), a.Enabled}
	return c.write(ctx, http.MethodPost, "/lists", adListQuery(a.Type), body, retryAdd)
}

// UpdateAdList updates the adlist identified by a.Address and a.Type.
func (c *Client) UpdateAdList(ctx context.Context, a AdListInput) error {
	body := struct {
		Comment string     `json:"comment"`
		Type    AdListType `json:"type"`
		Groups  []int      `json:"groups"`
		Enabled bool       `json:"enabled"`
	}{a.Comment, a.Type, nonNil(a.Groups), a.Enabled}
	return c.write(ctx, http.MethodPut, "/lists/"+escapeItem(a.Address), adListQuery(a.Type), body, retryNone)
}

// DeleteAdList removes an adlist.
func (c *Client) DeleteAdList(ctx context.Context, t AdListType, address string) error {
	return c.do(ctx, http.MethodDelete, "/lists/"+escapeItem(address), adListQuery(t), nil, nil, retryDelete)
}

// AddClient creates a client.
func (c *Client) AddClient(ctx context.Context, cl ClientInput) error {
	body := struct {
		Client  string `json:"client"`
		Comment string `json:"comment"`
		Groups  []int  `json:"groups"`
	}{cl.Client, cl.Comment, nonNil(cl.Groups)}
	return c.write(ctx, http.MethodPost, "/clients", nil, body, retryAdd)
}

// UpdateClient updates the client identified by cl.Client.
func (c *Client) UpdateClient(ctx context.Context, cl ClientInput) error {
	body := struct {
		Comment string `json:"comment"`
		Groups  []int  `json:"groups"`
	}{cl.Comment, nonNil(cl.Groups)}
	return c.write(ctx, http.MethodPut, "/clients/"+escapeItem(cl.Client), nil, body, retryNone)
}

// DeleteClient removes a client.
func (c *Client) DeleteClient(ctx context.Context, client string) error {
	return c.do(ctx, http.MethodDelete, "/clients/"+escapeItem(client), nil, nil, nil, retryDelete)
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
