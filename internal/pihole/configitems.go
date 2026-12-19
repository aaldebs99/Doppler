package pihole

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ConfigPath names a config array, relative to /api/config.
type ConfigPath string

// Config arrays Doppler syncs.
const (
	PathDNSHosts     ConfigPath = "dns/hosts"
	PathCNAMERecords ConfigPath = "dns/cnameRecords"
)

// ConfigArray is the value of a config array and whether it is pinned by an environment variable.
type ConfigArray struct {
	Values []string
	EnvVar bool
}

// walk descends through nested JSON objects following segs.
func walk(raw json.RawMessage, segs []string) (json.RawMessage, error) {
	for _, s := range segs {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		next, ok := m[s]
		if !ok {
			return nil, fmt.Errorf("missing %q", s)
		}
		raw = next
	}
	return raw, nil
}

func (c *Client) configNode(ctx context.Context, p string, query url.Values) (json.RawMessage, error) {
	var out struct {
		Config json.RawMessage `json:"config"`
	}
	if err := c.do(ctx, http.MethodGet, "/config/"+p, query, nil, &out, retryNone); err != nil {
		return nil, err
	}
	node, err := walk(out.Config, strings.Split(p, "/"))
	if err != nil {
		return nil, fmt.Errorf("pihole: GET /config/%s: unexpected response: %w", p, err)
	}
	return node, nil
}

// ConfigArray reads a config array together with its env_var flag.
func (c *Client) ConfigArray(ctx context.Context, p ConfigPath) (ConfigArray, error) {
	node, err := c.configNode(ctx, string(p), url.Values{"detailed": {"true"}})
	if err != nil {
		return ConfigArray{}, err
	}
	var d struct {
		Value *[]string `json:"value"`
		Flags *struct {
			EnvVar *bool `json:"env_var"`
		} `json:"flags"`
	}
	if err := json.Unmarshal(node, &d); err != nil {
		return ConfigArray{}, fmt.Errorf("pihole: GET /config/%s: decode response: %w", p, err)
	}
	if d.Value == nil || *d.Value == nil {
		return ConfigArray{}, fmt.Errorf("pihole: GET /config/%s: unexpected response: missing value", p)
	}
	if d.Flags == nil || d.Flags.EnvVar == nil {
		return ConfigArray{}, fmt.Errorf("pihole: GET /config/%s: unexpected response: missing flags.env_var", p)
	}
	return ConfigArray{Values: *d.Value, EnvVar: *d.Flags.EnvVar}, nil
}

// ConfigReadOnly reports misc.readOnly.
func (c *Client) ConfigReadOnly(ctx context.Context) (bool, error) {
	node, err := c.configNode(ctx, "misc/readOnly", nil)
	if err != nil {
		return false, err
	}
	var ro *bool
	if err := json.Unmarshal(node, &ro); err != nil {
		return false, fmt.Errorf("pihole: GET /config/misc/readOnly: decode response: %w", err)
	}
	if ro == nil {
		return false, errors.New("pihole: GET /config/misc/readOnly: unexpected response: null readOnly")
	}
	return *ro, nil
}

func restartQuery(restart bool) url.Values {
	return url.Values{"restart": {strconv.FormatBool(restart)}}
}

// AddConfigItem appends item to a config array; restart says whether FTL restarts DNS.
func (c *Client) AddConfigItem(ctx context.Context, p ConfigPath, item string, restart bool) error {
	return c.write(ctx, http.MethodPut, "/config/"+string(p)+"/"+escapeItem(item), restartQuery(restart), nil, retryAdd)
}

// DeleteConfigItem removes item from a config array.
func (c *Client) DeleteConfigItem(ctx context.Context, p ConfigPath, item string, restart bool) error {
	return c.do(ctx, http.MethodDelete, "/config/"+string(p)+"/"+escapeItem(item), restartQuery(restart), nil, nil, retryDelete)
}
