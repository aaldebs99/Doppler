package pihole

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClient_FTLUptime(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/info/ftl" {
			t.Errorf("request = %s %s, want GET /api/info/ftl", r.Method, r.URL.Path)
		}
		writeJSON(w, http.StatusOK, `{"ftl":{"uptime":8886.5,"pid":42,"privacy_level":0}}`)
	}))
	defer srv.Close()
	got, err := newTestClient(t, Options{BaseURL: srv.URL}).FTLUptime(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := 8886*time.Millisecond + 500*time.Microsecond; got != want {
		t.Errorf("uptime = %v, want %v", got, want)
	}
}

func TestClient_FTLUptimeRejectsMissingValue(t *testing.T) {
	for _, body := range []string{`{}`, `{"ftl":null}`, `{"ftl":{"pid":42}}`, `{"ftl":{"uptime":null}}`, `{"ftl":{"uptime":-1}}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, body)
		}))
		got, err := newTestClient(t, Options{BaseURL: srv.URL}).FTLUptime(context.Background())
		srv.Close()
		if err == nil {
			t.Errorf("body %s: uptime = %v, want an error", body, got)
		}
	}
}
