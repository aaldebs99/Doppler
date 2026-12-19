// Package notify posts run reports to the success and failure webhooks.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/aaldebs99/doppler/internal/syncer"
)

// Route names which webhook a report goes to.
type Route string

// The two routes.
const (
	RouteSuccess Route = "success"
	RouteFailure Route = "failure"
)

// Notifier sends reports to the configured webhooks.
type Notifier struct {
	success, failure string
	client           *http.Client
	log              *slog.Logger
}

// New builds a Notifier; an empty URL disables that route.
func New(success, failure string, timeout time.Duration, log *slog.Logger) *Notifier {
	return &Notifier{success: success, failure: failure, client: &http.Client{Timeout: timeout}, log: log}
}

// Send posts the report to the failure URL if it failed, else to the success URL. Delivery
// problems are logged, never returned, and the log names only scheme and host because the path
// and query hold tokens.
func (n *Notifier) Send(ctx context.Context, r syncer.Report) {
	route, target := RouteSuccess, n.success
	if r.Failed {
		route, target = RouteFailure, n.failure
	}
	if target == "" {
		return
	}
	attrs, err := n.post(ctx, target, r)
	if err == nil {
		return
	}
	n.log.Warn("webhook delivery failed", append([]any{"route", string(route), "target", redact(target)}, attrs...)...)
}

func (n *Notifier) post(ctx context.Context, target string, r syncer.Report) ([]any, error) {
	body, err := json.Marshal(r)
	if err != nil {
		return []any{"err", err.Error()}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return []any{"err", scrub(err).Error()}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "doppler")
	resp, err := n.client.Do(req)
	if err != nil {
		return []any{"err", scrub(err).Error()}, err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return []any{"status", resp.StatusCode}, errors.New(resp.Status)
	}
	return nil, nil
}

// scrub drops the URL that net/http errors embed.
func scrub(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "invalid"
	}
	return u.Scheme + "://" + u.Host
}
