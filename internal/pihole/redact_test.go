package pihole

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRedactAddress(t *testing.T) {
	for _, tt := range []struct{ addr, want string }{
		{"https://lists.example/a.txt", "https://lists.example/a.txt"},
		{"https://lists.example/a.txt?key=secret", "https://lists.example/a.txt?…"},
		{"https://lists.example?key=secret", "https://lists.example?…"},
		{"https://user:token@lists.example/a.txt", "https://***@lists.example/a.txt"},
		{"https://token@lists.example/a.txt", "https://***@lists.example/a.txt"},
		{"https://user:token@lists.example", "https://***@lists.example"},
		{"https://user:token@lists.example/a.txt?key=secret", "https://***@lists.example/a.txt?…"},
		{"https://us@er:token@lists.example/a.txt", "https://***@lists.example/a.txt"},
		{"user:token@lists.example/a.txt", "***@lists.example/a.txt"},
		// An @ after the host is part of the path, not user info.
		{"https://lists.example/a@b.txt", "https://lists.example/a@b.txt"},
		{"https://lists.example/a.txt#part", "https://lists.example/a.txt#part"},
		{"file:///etc/pihole/list.txt", "file:///etc/pihole/list.txt"},
	} {
		if got := RedactAddress(tt.addr); got != tt.want {
			t.Errorf("RedactAddress(%q) = %q, want %q", tt.addr, got, tt.want)
		}
	}
}

// A failed adlist update or delete names the adlist in its error and in the debug log by the
// redacted address, while the request itself goes to the exact one.
func TestAdLists_ErrorsAndLogsRedactAddress(t *testing.T) {
	const privateList = "https://user:token@lists.example/hosts.txt?key=s3cret"
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.EscapedPath())
		writeJSON(w, http.StatusBadRequest, `{"error":{"key":"bad_request","message":"Invalid request"}}`)
	}))
	defer srv.Close()
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c := newTestClient(t, Options{BaseURL: srv.URL, Logger: log})
	ctx := context.Background()
	errs := []error{
		c.UpdateAdList(ctx, AdListInput{Address: privateList, Type: AdListBlock, Enabled: true}),
		c.DeleteAdList(ctx, AdListBlock, privateList),
	}
	const exact = "/api/lists/https%3A%2F%2Fuser%3Atoken%40lists.example%2Fhosts.txt%3Fkey%3Ds3cret"
	if len(paths) != 2 || paths[0] != exact || paths[1] != exact {
		t.Errorf("request paths = %q, want %q twice", paths, exact)
	}
	const shown = "/api/lists/https%3A%2F%2F%2A%2A%2A%40lists.example%2Fhosts.txt%3F%E2%80%A6"
	for _, err := range errs {
		if asAPIError(err) == nil || !strings.Contains(err.Error(), shown) {
			t.Errorf("err = %v, want an APIError naming %s", err, shown)
		}
	}
	for _, secret := range []string{"token", "s3cret"} {
		for _, err := range errs {
			if err != nil && strings.Contains(err.Error(), secret) {
				t.Errorf("error %q holds %q", err, secret)
			}
		}
		if strings.Contains(logs.String(), secret) {
			t.Errorf("debug log holds %q:\n%s", secret, logs.String())
		}
	}
}

// A request that never gets an answer names the adlist redacted too, although the transport's
// error quotes the whole request URL.
func TestAdLists_TransportErrorRedactsAddress(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL})
	err := c.DeleteAdList(context.Background(), AdListBlock, "https://user:token@lists.example/hosts.txt?key=s3cret")
	if err == nil {
		t.Fatal("err = nil, want a transport error")
	}
	for _, secret := range []string{"token", "s3cret"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error %q holds %q", err, secret)
		}
	}
	if !strings.Contains(err.Error(), "lists.example") {
		t.Errorf("error %q does not name the adlist's host", err)
	}
}
