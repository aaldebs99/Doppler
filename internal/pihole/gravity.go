package pihole

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// GravityTimeout bounds one whole gravity run, which Pi-hole performs synchronously while
// streaming its progress. It replaces Options.Timeout for that call.
const GravityTimeout = 15 * time.Minute

const (
	gravityMaxLine   = 64 << 10
	gravityFailedKey = "gravity_failed"
	gravityFailedMsg = "Gravity failed"
)

// RunGravity asks Pi-hole to rebuild gravity and waits for the streamed run to finish. It makes
// exactly one attempt, because a retry would start a second rebuild. A "Gravity failed" line in
// the stream is an *APIError with Key "gravity_failed"; a busy Pi-hole answers 409 (see
// IsGravityRunning).
func (c *Client) RunGravity(ctx context.Context) error {
	const method, path = http.MethodPost, "/action/gravity"
	target, err := c.buildURL(path, nil)
	if err != nil {
		return err
	}
	return c.exchange(ctx, GravityTimeout, method, target, nil, func(body io.Reader) error {
		line, err := scanGravity(body)
		if err != nil {
			return fmt.Errorf("pihole: %s %s: read gravity output: %w", method, target.EscapedPath(), err)
		}
		if line != "" {
			return &APIError{Method: method, Path: target.EscapedPath(), Status: http.StatusOK, Key: gravityFailedKey, Message: line}
		}
		return nil
	})
}

// scanGravity reads the stream to EOF and returns the first line reporting a failure. Lines over
// gravityMaxLine are inspected in pieces rather than rejected.
func scanGravity(body io.Reader) (string, error) {
	r := bufio.NewReaderSize(body, gravityMaxLine)
	failed := ""
	for {
		chunk, _, err := r.ReadLine()
		if failed == "" && strings.Contains(string(chunk), gravityFailedMsg) {
			failed = strings.TrimSpace(string(chunk))
		}
		if errors.Is(err, io.EOF) {
			return failed, nil
		}
		if err != nil {
			return "", err
		}
	}
}

// IsGravityRunning reports that a gravity run is already in progress (409).
func IsGravityRunning(err error) bool {
	ae := asAPIError(err)
	return ae != nil && ae.Status == http.StatusConflict
}
