package pihole

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const maxResponseBytes = 64 << 20

// errTransient marks failures after the response headers arrived (a reset or stall mid-body) as
// retryable; they are not *url.Error.
var errTransient = errors.New("transient failure")

// do sends one API request. path is the part after /api and must already be escaped (see
// escapeItem); it is sent as given, never re-escaped. A non-2xx answer is a *APIError.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body, out any, retryOK retryPolicy) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return fmt.Errorf("pihole: encode request: %w", err)
		}
	}
	target, err := c.buildURL(path, query)
	if err != nil {
		return err
	}
	var last error
	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			if err := sleep(ctx, c.backoff(attempt-1)); err != nil {
				return fmt.Errorf("pihole: %s %s: %w", method, target.EscapedPath(), err)
			}
		}
		last = c.attempt(ctx, method, target, payload, out)
		if attempt > 0 && succeededEarlier(last, retryOK) {
			return nil
		}
		if last == nil || attempt >= c.retries || !transient(last) || retryOK == retryNever {
			return last
		}
		if ctx.Err() != nil {
			return fmt.Errorf("pihole: %s %s: retry abandoned: %w: %w", method, target.EscapedPath(), ctx.Err(), last)
		}
		c.log.Debug("retrying pihole request", "method", method, "path", target.EscapedPath(), "attempt", attempt+1)
	}
}

func (c *Client) buildURL(path string, query url.Values) (*url.URL, error) {
	escaped := c.basePath + "/api" + path
	plain, err := url.PathUnescape(escaped)
	if err != nil {
		return nil, fmt.Errorf("pihole: invalid request path %q: %w", path, err)
	}
	return &url.URL{
		Scheme:   c.scheme,
		Host:     c.host,
		Path:     plain,
		RawPath:  escaped,
		RawQuery: query.Encode(),
	}, nil
}

// attempt performs a single HTTP exchange under its own per-request deadline.
func (c *Client) attempt(ctx context.Context, method string, target *url.URL, payload []byte, out any) error {
	return c.exchange(ctx, c.timeout, method, target, payload, func(body io.Reader) error {
		return decodeJSONBody(method, target, body, out)
	})
}

// decodeJSONBody reads a 2xx body fully and decodes it into out (when there is one).
func decodeJSONBody(method string, target *url.URL, body io.Reader, out any) error {
	data, err := io.ReadAll(io.LimitReader(body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("pihole: %s %s: read response: %w: %w", method, target.EscapedPath(), errTransient, err)
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("pihole: %s %s: decode response: %w", method, target.EscapedPath(), err)
	}
	return nil
}

// exchange performs one HTTP exchange under timeout (zero: none). A 2xx body is handed to onOK as
// a stream; redirects and non-2xx answers become *APIError.
func (c *Client) exchange(ctx context.Context, timeout time.Duration, method string, target *url.URL, payload []byte, onOK func(io.Reader) error) error {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var rdr io.Reader
	if payload != nil {
		rdr = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), rdr)
	if err != nil {
		return fmt.Errorf("pihole: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if sid := c.session(); sid != "" {
		req.Header.Set("X-FTL-SID", sid)
	}
	// Only method and path are logged: /api/auth bodies carry the password.
	c.log.Debug("pihole request", "method", method, "path", target.EscapedPath())

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("pihole: %s %s: %w", method, target.EscapedPath(), err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		err := onOK(resp.Body)
		c.log.Debug("pihole response", "method", method, "path", target.EscapedPath(), "status", resp.StatusCode)
		return err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("pihole: %s %s: read response: %w: %w", method, target.EscapedPath(), errTransient, err)
	}
	c.log.Debug("pihole response", "method", method, "path", target.EscapedPath(), "status", resp.StatusCode)
	if resp.StatusCode >= 300 && resp.StatusCode <= 399 {
		return redirectError(method, target.EscapedPath(), resp)
	}
	return decodeAPIError(method, target.EscapedPath(), resp.StatusCode, data)
}

func decodeAPIError(method, path string, status int, data []byte) *APIError {
	var env struct {
		Error struct {
			Key     string `json:"key"`
			Message string `json:"message"`
			Hint    string `json:"hint"`
		} `json:"error"`
	}
	// An unparsable body still yields an APIError carrying the status.
	_ = json.Unmarshal(data, &env)
	return &APIError{
		Method:  method,
		Path:    path,
		Status:  status,
		Key:     env.Error.Key,
		Message: env.Error.Message,
		Hint:    env.Error.Hint,
	}
}

// redirectError turns a 3xx answer, which the default client never follows, into an APIError that
// names where Pi-hole pointed: scheme, host and path only, as a query string may carry a token.
func redirectError(method, path string, resp *http.Response) *APIError {
	where := "redirected without a Location header"
	if loc, err := resp.Location(); err == nil {
		where = "redirected to " + loc.Scheme + "://" + loc.Host + loc.Path
	}
	return &APIError{
		Method: method, Path: path, Status: resp.StatusCode,
		Message: where, Hint: "set the instance URL to the final location",
	}
}

// succeededEarlier maps the answer to a retried request onto success when it proves the earlier
// attempt was applied.
func succeededEarlier(err error, policy retryPolicy) bool {
	switch policy {
	case retryAdd:
		return IsAlreadyPresent(err)
	case retryDelete:
		return IsNotFound(err)
	case retryNone, retryNever:
		return false
	}
	return false
}

// transient reports whether err is worth retrying: a network failure, a 5xx or a 429.
func transient(err error) bool {
	if ae := asAPIError(err); ae != nil {
		return ae.Status >= 500 || ae.Status == http.StatusTooManyRequests
	}
	var ue *url.Error
	return errors.As(err, &ue) || errors.Is(err, errTransient)
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
