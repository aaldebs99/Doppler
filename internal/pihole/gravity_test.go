package pihole

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func streamServer(t *testing.T, calls *atomic.Int32, lines []string, gap time.Duration) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/api/action/gravity" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/plain")
		for _, l := range lines {
			_, _ = w.Write([]byte(l + "\n"))
			w.(http.Flusher).Flush()
			time.Sleep(gap)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRunGravity_StreamsToSuccess(t *testing.T) {
	var calls atomic.Int32
	srv := streamServer(t, &calls, []string{"  [i] Neutrino emissions detected...", "  [✓] Storing gravity", "  [✓] Done"}, 70*time.Millisecond)
	c := newTestClient(t, Options{BaseURL: srv.URL, Retries: 2})
	if err := c.RunGravity(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Errorf("requests = %d, want 1", calls.Load())
	}
}

func TestRunGravity_FailedLineIsError(t *testing.T) {
	var calls atomic.Int32
	srv := streamServer(t, &calls, []string{"  [i] working", "  [✗] Gravity failed", "tail"}, 0)
	c := newTestClient(t, Options{BaseURL: srv.URL})
	err := c.RunGravity(context.Background())
	ae := asAPIError(err)
	if ae == nil || ae.Key != "gravity_failed" || ae.Status != 200 || !strings.Contains(ae.Message, "Gravity failed") {
		t.Fatalf("err = %#v", err)
	}
	if IsGravityRunning(err) {
		t.Error("failed run must not look like a running one")
	}
}

// The failure line becomes a short error message: gravity redraws a line with \r (and a terminal
// clear-line escape), so only its last segment is kept, and the message keeps at most 200
// characters, from its end, where FTL appends the failure marker.
func TestRunGravity_FailureMessageIsShort(t *testing.T) {
	long := strings.Repeat("y", 500) + "Gravity failed"
	for _, tt := range []struct {
		name, line, want string
	}{
		{"progress segments", "  [i] Pulling blocklist...\r\x1b[K  [✗] Unable to download blocklistGravity failed", "[✗] Unable to download blocklistGravity failed"},
		{"blank last segment", "  [✗] Gravity failed\r   ", "[✗] Gravity failed"},
		{"long line", long, "…" + long[len(long)-199:]},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := streamServer(t, &calls, []string{"  [i] working", tt.line}, 0)
			c := newTestClient(t, Options{BaseURL: srv.URL})
			ae := asAPIError(c.RunGravity(context.Background()))
			if ae == nil || ae.Key != "gravity_failed" {
				t.Fatalf("err = %v, want a gravity_failed APIError", ae)
			}
			if ae.Message != tt.want {
				t.Errorf("message = %q, want %q", ae.Message, tt.want)
			}
			if n := utf8.RuneCountInString(ae.Message); n > 200 {
				t.Errorf("message has %d characters, want at most 200", n)
			}
		})
	}
}

func TestRunGravity_LongLinesDoNotFail(t *testing.T) {
	var calls atomic.Int32
	srv := streamServer(t, &calls, []string{strings.Repeat("x", 200<<10), "  [✗] Gravity failed"}, 0)
	c := newTestClient(t, Options{BaseURL: srv.URL})
	if ae := asAPIError(c.RunGravity(context.Background())); ae == nil || ae.Key != "gravity_failed" {
		t.Fatalf("err = %v", ae)
	}
}

func TestRunGravity_AlreadyRunning(t *testing.T) {
	c, _ := resourceClient(t, 409, `{"error":{"key":"gravity_running","message":"Gravity is already running","hint":null}}`)
	err := c.RunGravity(context.Background())
	if !IsGravityRunning(err) {
		t.Fatalf("err = %v, want gravity running", err)
	}
	if ae := asAPIError(err); ae.Key != "gravity_running" {
		t.Errorf("key = %q", ae.Key)
	}
}

func TestRunGravity_NeverRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL, Retries: 3})
	if err := c.RunGravity(context.Background()); err == nil {
		t.Fatal("want error")
	}
	if calls.Load() != 1 {
		t.Errorf("requests = %d, want 1", calls.Load())
	}
}

func TestRunGravity_LongRunUsesGravityTimeout(t *testing.T) {
	var calls atomic.Int32
	srv := streamServer(t, &calls, []string{"a", "b", "c", "d"}, 75*time.Millisecond)
	c := newTestClient(t, Options{BaseURL: srv.URL, Timeout: 50 * time.Millisecond})
	if err := c.RunGravity(context.Background()); err != nil {
		t.Fatalf("per-request timeout must not apply: %v", err)
	}
}
