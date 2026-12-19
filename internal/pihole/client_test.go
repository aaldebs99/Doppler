package pihole

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestClient(t *testing.T, opts Options) *Client {
	t.Helper()
	if opts.Backoff == nil {
		opts.Backoff = func(int) time.Duration { return 0 }
	}
	c, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

const (
	testPassword = "hunter2-secret"
	testSID      = "SID-abcdef0123456789"
)

// authServer is a fake /api/auth endpoint plus a catch-all handler for everything else.
func authServer(t *testing.T, other http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auth" {
			other(w, r)
			return
		}
		switch r.Method {
		case http.MethodPost:
			var in struct {
				Password string `json:"password"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Password != testPassword {
				writeJSON(w, 401, `{"session":{"valid":false,"sid":null}}`)
				return
			}
			writeJSON(w, 200, `{"session":{"valid":true,"sid":"`+testSID+`","validity":1800}}`)
		case http.MethodDelete:
			if r.Header.Get("X-FTL-SID") != testSID {
				writeJSON(w, 401, `{"error":{"key":"unauthorized","message":"Unauthorized"}}`)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestLogin_SendsPasswordAndStoresSID(t *testing.T) {
	var gotCT string
	srv := authServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotCT = r.Header.Get("Content-Type")
		if r.Header.Get("X-FTL-SID") != testSID {
			t.Errorf("SID header = %q", r.Header.Get("X-FTL-SID"))
		}
		w.WriteHeader(http.StatusNoContent)
	})
	c := newTestClient(t, Options{BaseURL: srv.URL, Password: testPassword})
	if err := c.Login(context.Background()); err != nil {
		t.Fatalf("Login: %v", err)
	}
	if err := c.do(context.Background(), http.MethodDelete, "/groups/x", nil, nil, nil, retryNone); err != nil {
		t.Fatal(err)
	}
	_ = gotCT
}

func TestLogin_WrongPassword(t *testing.T) {
	srv := authServer(t, func(http.ResponseWriter, *http.Request) {})
	c := newTestClient(t, Options{BaseURL: srv.URL, Password: "wrong-password-xyz"})
	err := c.Login(context.Background())
	if err == nil {
		t.Fatal("want error")
	}
	if !strings.Contains(err.Error(), "authentication failed for "+srv.URL) {
		t.Errorf("error = %v", err)
	}
	if strings.Contains(err.Error(), "wrong-password-xyz") {
		t.Errorf("error leaks password: %v", err)
	}
}

func TestLogin_NoPasswordSkips(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL})
	if err := c.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Errorf("server was called %d times", calls.Load())
	}
}

func TestLogin_NullSIDMeansNoAuth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth" {
			writeJSON(w, 200, `{"session":{"valid":true,"sid":null}}`)
			return
		}
		if r.Header.Get("X-FTL-SID") != "" {
			t.Errorf("unexpected SID header")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL, Password: "x"})
	if err := c.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.do(context.Background(), http.MethodGet, "/x", nil, nil, nil, retryNone); err != nil {
		t.Fatal(err)
	}
}

func TestLogout_DeletesSessionAndClears(t *testing.T) {
	var deletes atomic.Int32
	var sidAfter string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/auth" && r.Method == http.MethodPost:
			writeJSON(w, 200, `{"session":{"valid":true,"sid":"`+testSID+`"}}`)
		case r.URL.Path == "/api/auth" && r.Method == http.MethodDelete:
			deletes.Add(1)
			if r.Header.Get("X-FTL-SID") != testSID {
				t.Errorf("logout SID = %q", r.Header.Get("X-FTL-SID"))
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			sidAfter = r.Header.Get("X-FTL-SID")
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL, Password: "p"})
	ctx := context.Background()
	if err := c.Login(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	if deletes.Load() != 1 {
		t.Errorf("deletes = %d", deletes.Load())
	}
	if err := c.do(ctx, http.MethodGet, "/x", nil, nil, nil, retryNone); err != nil {
		t.Fatal(err)
	}
	if sidAfter != "" {
		t.Errorf("SID still sent after logout: %q", sidAfter)
	}
	if err := c.Logout(ctx); err != nil || deletes.Load() != 1 {
		t.Errorf("second Logout must be a no-op: err=%v deletes=%d", err, deletes.Load())
	}
}

func TestLogout_AlreadyGoneIsSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			writeJSON(w, 200, `{"session":{"valid":true,"sid":"s"}}`)
			return
		}
		writeJSON(w, 401, `{"error":{"key":"unauthorized","message":"Unauthorized"}}`)
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL, Password: "p"})
	if err := c.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.Logout(context.Background()); err != nil {
		t.Errorf("Logout: %v", err)
	}
}

func TestDo_SendsSIDHeader(t *testing.T) {
	var gotSID, gotCT, gotBody string
	srv := authServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotSID = r.Header.Get("X-FTL-SID")
		gotCT = r.Header.Get("Content-Type")
		var b bytes.Buffer
		_, _ = b.ReadFrom(r.Body)
		gotBody = b.String()
		if r.URL.Query().Get("restart") != "false" {
			t.Errorf("query = %q", r.URL.RawQuery)
		}
		writeJSON(w, 201, `{"ok":true}`)
	})
	c := newTestClient(t, Options{BaseURL: srv.URL, Password: testPassword})
	ctx := context.Background()
	if err := c.Login(ctx); err != nil {
		t.Fatal(err)
	}
	var out struct {
		OK bool `json:"ok"`
	}
	q := map[string][]string{"restart": {"false"}}
	err := c.do(ctx, http.MethodPost, "/groups", q, map[string]string{"name": "a"}, &out, retryNone)
	if err != nil {
		t.Fatal(err)
	}
	if gotSID != testSID || gotCT != "application/json" || gotBody != `{"name":"a"}` || !out.OK {
		t.Errorf("sid=%q ct=%q body=%q out=%+v", gotSID, gotCT, gotBody, out)
	}
}

func TestDo_PreservesEscapedPath(t *testing.T) {
	var escaped string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		escaped = r.URL.EscapedPath()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL + "/pihole/"})
	path := "/domains/deny/regex/" + escapeItem(`(\.|^)ads/x\.com$`)
	if err := c.do(context.Background(), http.MethodDelete, path, nil, nil, nil, retryNone); err != nil {
		t.Fatal(err)
	}
	want := "/pihole/api" + path
	if escaped != want || !strings.Contains(escaped, "%2F") {
		t.Errorf("escaped path = %q, want %q", escaped, want)
	}
}

func TestDo_DecodesAPIError(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		check  func(error) bool
	}{
		{"dup hint", 400, `{"error":{"key":"database_error","message":"Could not add","hint":"The item is already present"}}`, IsAlreadyPresent},
		{"dup message", 400, `{"error":{"key":"bad_request","message":"Item already present","hint":null}}`, IsAlreadyPresent},
		{"not found", 404, `{"error":{"key":"not_found","message":"Item not found"}}`, IsNotFound},
		{"forbidden", 403, `{"error":{"key":"forbidden","message":"Forbidden"}}`, IsForbidden},
		{"unauthorized", 401, `{"error":{"key":"unauthorized","message":"Unauthorized"}}`, IsUnauthorized},
		{"env pinned", 400, `{"error":{"key":"bad_request","message":"Config items set via environment variables cannot be changed via the API"}}`, IsEnvPinned},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, tt.status, tt.body)
			}))
			defer srv.Close()
			c := newTestClient(t, Options{BaseURL: srv.URL, Retries: 3})
			err := c.do(context.Background(), http.MethodPost, "/x", nil, nil, nil, retryNone)
			var ae *APIError
			if !errors.As(err, &ae) {
				t.Fatalf("want *APIError, got %v", err)
			}
			if ae.Status != tt.status || ae.Method != http.MethodPost || ae.Path != "/api/x" {
				t.Errorf("APIError = %+v", ae)
			}
			if !tt.check(err) {
				t.Errorf("predicate false for %v", err)
			}
		})
	}
	if IsAlreadyPresent(errors.New("x")) || IsNotFound(nil) {
		t.Error("predicates must be false for non-APIError")
	}
	dup := &APIError{Status: 404, Hint: "The item is already present"}
	if IsAlreadyPresent(dup) {
		t.Error("IsAlreadyPresent must require status 400")
	}
}

func TestDo_RetriesTransient(t *testing.T) {
	for _, tt := range []struct {
		name      string
		codes     []int
		wantCalls int32
		wantErr   bool
	}{
		{"503 503 200", []int{503, 503, 200}, 3, false},
		{"429 then 200", []int{429, 200}, 2, false},
		{"400 not retried", []int{400, 200}, 1, true},
		{"404 not retried", []int{404, 200}, 1, true},
		{"exhausted", []int{500, 500, 500, 500, 200}, 3, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				i := int(calls.Add(1)) - 1
				writeJSON(w, tt.codes[i], `{"error":{"key":"k","message":"m"}}`)
			}))
			defer srv.Close()
			c := newTestClient(t, Options{BaseURL: srv.URL, Retries: 2})
			err := c.do(context.Background(), http.MethodGet, "/x", nil, nil, nil, retryNone)
			if (err != nil) != tt.wantErr {
				t.Errorf("err = %v", err)
			}
			if calls.Load() != tt.wantCalls {
				t.Errorf("calls = %d, want %d", calls.Load(), tt.wantCalls)
			}
		})
	}
}

func TestDo_RetriesNetworkError(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			hj, _ := w.(http.Hijacker)
			conn, _, _ := hj.Hijack()
			_ = conn.Close()
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL, Retries: 1})
	if err := c.do(context.Background(), http.MethodGet, "/x", nil, nil, nil, retryNone); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Errorf("calls = %d", calls.Load())
	}
}

func TestDo_StopsRetryingWhenContextDone(t *testing.T) {
	var calls atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		cancel()
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL, Retries: 5})
	err := c.do(ctx, http.MethodGet, "/x", nil, nil, nil, retryNone)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if calls.Load() != 1 {
		t.Errorf("calls = %d", calls.Load())
	}
}

func TestDo_RetryAddAlreadyPresentIsSuccess(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		writeJSON(w, 400, `{"error":{"key":"database_error","hint":"The item is already present"}}`)
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL, Retries: 2})
	if err := c.do(context.Background(), http.MethodPost, "/groups", nil, map[string]string{}, nil, retryAdd); err != nil {
		t.Errorf("err = %v", err)
	}
}

func TestDo_RetryDeleteNotFoundIsSuccess(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, 404, `{"error":{"key":"not_found","message":"Item not found"}}`)
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL, Retries: 2})
	if err := c.do(context.Background(), http.MethodDelete, "/groups/a", nil, nil, nil, retryDelete); err != nil {
		t.Errorf("err = %v", err)
	}
}

func TestDo_FirstAttemptAlreadyPresentIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			writeJSON(w, 400, `{"error":{"key":"database_error","hint":"The item is already present"}}`)
			return
		}
		writeJSON(w, 404, `{"error":{"key":"not_found"}}`)
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL, Retries: 2})
	err := c.do(context.Background(), http.MethodPost, "/groups", nil, nil, nil, retryAdd)
	if !IsAlreadyPresent(err) {
		t.Errorf("add err = %v", err)
	}
	err = c.do(context.Background(), http.MethodDelete, "/groups/a", nil, nil, nil, retryDelete)
	if !IsNotFound(err) {
		t.Errorf("delete err = %v", err)
	}
}

func TestClient_BaseURLJoin(t *testing.T) {
	for _, tt := range []struct{ suffix, want string }{
		{"", "/api/groups"},
		{"/", "/api/groups"},
		{"/pihole", "/pihole/api/groups"},
		{"/pihole/", "/pihole/api/groups"},
	} {
		t.Run(tt.suffix, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.URL.EscapedPath()
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()
			c := newTestClient(t, Options{BaseURL: srv.URL + tt.suffix})
			if err := c.do(context.Background(), http.MethodGet, "/groups", nil, nil, nil, retryNone); err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("path = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNew_RejectsBadBaseURL(t *testing.T) {
	for _, u := range []string{"", "not a url", "ftp://h", "http://"} {
		if _, err := New(Options{BaseURL: u}); err == nil {
			t.Errorf("New(%q) should fail", u)
		}
	}
}

func TestDo_TimeoutPerRequest(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := newTestClient(t, Options{BaseURL: srv.URL, Timeout: 100 * time.Millisecond, Retries: 0})
	if err := c.do(context.Background(), http.MethodGet, "/x", nil, nil, nil, retryNone); err == nil {
		t.Fatal("want timeout error")
	}
	calls.Store(0)
	c = newTestClient(t, Options{BaseURL: srv.URL, Timeout: 100 * time.Millisecond, Retries: 1})
	if err := c.do(context.Background(), http.MethodGet, "/x", nil, nil, nil, retryNone); err != nil {
		t.Fatalf("a timed-out attempt must be retried with a fresh deadline: %v", err)
	}
}

func TestNoSecretsInLogs(t *testing.T) {
	srv := authServer(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, `{"groups":[]}`)
	})
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c := newTestClient(t, Options{BaseURL: srv.URL, Password: testPassword, Logger: logger})
	ctx := context.Background()
	if err := c.Login(ctx); err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := c.do(ctx, http.MethodGet, "/groups", nil, nil, &out, retryNone); err != nil {
		t.Fatal(err)
	}
	if err := c.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	if buf.Len() == 0 {
		t.Error("expected some debug logging")
	}
	for _, secret := range []string{testPassword, testSID} {
		if strings.Contains(buf.String(), secret) {
			t.Errorf("log leaks %q:\n%s", secret, buf.String())
		}
	}
}

const partialBody = "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"a\":"

func TestDo_RetriesStalledBody(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"a":`))
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			return
		}
		writeJSON(w, http.StatusOK, `{"a":1}`)
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL, Timeout: 150 * time.Millisecond, Retries: 1})
	var out map[string]int
	if err := c.do(context.Background(), http.MethodGet, "/x", nil, nil, &out, retryNone); err != nil {
		t.Fatalf("stalled body must be retried: %v", err)
	}
	if calls.Load() != 2 || out["a"] != 1 {
		t.Errorf("calls = %d, out = %v", calls.Load(), out)
	}
}

func TestDo_RetriesBodyConnectionReset(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = conn.Write([]byte(partialBody))
			_ = conn.Close()
			return
		}
		writeJSON(w, http.StatusOK, `{"a":1}`)
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL, Retries: 1})
	var out map[string]int
	if err := c.do(context.Background(), http.MethodGet, "/x", nil, nil, &out, retryNone); err != nil {
		t.Fatalf("mid-body reset must be retried: %v", err)
	}
	if calls.Load() != 2 || out["a"] != 1 {
		t.Errorf("calls = %d, out = %v", calls.Load(), out)
	}
}

func TestIsDefinitive(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want bool
	}{
		{"400", &APIError{Status: 400}, true},
		{"403", &APIError{Status: 403}, true},
		{"404 wrapped", fmt.Errorf("x: %w", &APIError{Status: 404}), true},
		{"500", &APIError{Status: 500}, false},
		{"503", &APIError{Status: 503}, false},
		{"307", &APIError{Status: 307}, false},
		{"network", errors.New("connection reset by peer"), false},
		{"timeout", context.DeadlineExceeded, false},
		{"nil", nil, false},
	} {
		if got := IsDefinitive(tt.err); got != tt.want {
			t.Errorf("%s: IsDefinitive = %v, want %v", tt.name, got, tt.want)
		}
	}
}
