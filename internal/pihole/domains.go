package pihole

import (
	"context"
	"net/http"
)

// ListType says whether a domain entry allows or denies.
type ListType string

// MatchKind says whether a domain entry is an exact name or a regex.
type MatchKind string

// Domain list types and match kinds.
const (
	ListAllow  ListType  = "allow"
	ListDeny   ListType  = "deny"
	MatchExact MatchKind = "exact"
	MatchRegex MatchKind = "regex"
)

// Domain is a Pi-hole domain list entry. A null comment decodes to "".
type Domain struct {
	ID      int       `json:"id"`
	Domain  string    `json:"domain"`
	Type    ListType  `json:"type"`
	Kind    MatchKind `json:"kind"`
	Comment string    `json:"comment"`
	Groups  []int     `json:"groups"`
	Enabled bool      `json:"enabled"`
}

// DomainInput is the writable part of a domain entry.
type DomainInput struct {
	Domain  string
	Type    ListType
	Kind    MatchKind
	Comment string
	Groups  []int
	Enabled bool
}

func nonNil(g []int) []int {
	if g == nil {
		return []int{}
	}
	return g
}

func domainPath(t ListType, k MatchKind) string {
	return "/domains/" + string(t) + "/" + string(k)
}

// Domains lists all domain entries.
func (c *Client) Domains(ctx context.Context) ([]Domain, error) {
	var out struct {
		Domains []Domain `json:"domains"`
	}
	if err := c.do(ctx, http.MethodGet, "/domains", nil, nil, &out, retryNone); err != nil {
		return nil, err
	}
	return out.Domains, nil
}

// AddDomain creates a domain entry.
func (c *Client) AddDomain(ctx context.Context, d DomainInput) error {
	body := struct {
		Domain  string `json:"domain"`
		Comment string `json:"comment"`
		Groups  []int  `json:"groups"`
		Enabled bool   `json:"enabled"`
	}{d.Domain, d.Comment, nonNil(d.Groups), d.Enabled}
	return c.write(ctx, http.MethodPost, domainPath(d.Type, d.Kind), nil, body, retryAdd)
}

// UpdateDomain updates the entry identified by d.Type, d.Kind and d.Domain.
func (c *Client) UpdateDomain(ctx context.Context, d DomainInput) error {
	body := struct {
		Type    ListType  `json:"type"`
		Kind    MatchKind `json:"kind"`
		Comment string    `json:"comment"`
		Groups  []int     `json:"groups"`
		Enabled bool      `json:"enabled"`
	}{d.Type, d.Kind, d.Comment, nonNil(d.Groups), d.Enabled}
	return c.write(ctx, http.MethodPut, domainPath(d.Type, d.Kind)+"/"+escapeItem(d.Domain), nil, body, retryNone)
}

// DeleteDomain removes a domain entry.
func (c *Client) DeleteDomain(ctx context.Context, t ListType, k MatchKind, domain string) error {
	return c.do(ctx, http.MethodDelete, domainPath(t, k)+"/"+escapeItem(domain), nil, nil, nil, retryDelete)
}
