package pihole

import (
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Options configures a Client.
type Options struct {
	BaseURL       string
	Password      string
	Timeout       time.Duration // per request attempt; zero means no per-request deadline
	Retries       int           // extra attempts after the first for transient failures
	TLSSkipVerify bool
	Logger        *slog.Logger
	HTTPClient    *http.Client                    // optional, tests
	Backoff       func(attempt int) time.Duration // optional, tests pass zero
}

// retryPolicy says how a retried (attempt > 0) request treats the answer to its predecessor,
// which may have been applied by the server even though the client never saw the response.
type retryPolicy string

const (
	// retryNone: no special success mapping (reads and idempotent updates).
	retryNone retryPolicy = "none"
	// retryAdd: "already present" on a retry means the first attempt landed.
	retryAdd retryPolicy = "add"
	// retryDelete: 404 on a retry means the first attempt landed.
	retryDelete retryPolicy = "delete"
)

// Client talks to one Pi-hole. It is safe for concurrent use.
type Client struct {
	baseURL  string // as configured, for messages
	scheme   string
	host     string
	basePath string // escaped, no trailing slash
	password string
	timeout  time.Duration
	retries  int
	http     *http.Client
	log      *slog.Logger
	backoff  func(attempt int) time.Duration

	mu  sync.RWMutex
	sid string
}

// New validates the options and builds a Client. It does not contact the server.
func New(opts Options) (*Client, error) {
	u, err := url.Parse(opts.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("pihole: invalid base URL: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("pihole: base URL must be http(s)://host[:port][/prefix]")
	}
	c := &Client{
		baseURL:  opts.BaseURL,
		scheme:   u.Scheme,
		host:     u.Host,
		basePath: strings.TrimRight(u.EscapedPath(), "/"),
		password: opts.Password,
		timeout:  opts.Timeout,
		retries:  max(opts.Retries, 0),
		http:     opts.HTTPClient,
		log:      opts.Logger,
		backoff:  opts.Backoff,
	}
	if c.http == nil {
		c.http = newHTTPClient(opts.TLSSkipVerify)
	}
	if c.log == nil {
		c.log = slog.New(slog.DiscardHandler)
	}
	if c.backoff == nil {
		c.backoff = defaultBackoff
	}
	return c, nil
}

func newHTTPClient(skipVerify bool) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	// User opt-in (tls_skip_verify) for self-signed Pi-holes; off by default.
	cfg.InsecureSkipVerify = skipVerify
	tr.TLSClientConfig = cfg
	return &http.Client{Transport: tr}
}

// defaultBackoff is 250ms * 2^attempt capped at 5s, with +-20% jitter.
func defaultBackoff(attempt int) time.Duration {
	d := 5 * time.Second
	if attempt < 5 {
		d = min(d, 250*time.Millisecond<<attempt)
	}
	var b [1]byte
	if _, err := rand.Read(b[:]); err != nil {
		return d
	}
	// b[0] in [0,255] maps to a factor in [0.8, 1.2].
	return d * time.Duration(80+int64(b[0])*40/255) / 100
}

func (c *Client) session() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.sid
}

func (c *Client) setSession(sid string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sid = sid
}
