package health_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aaldebs99/doppler/internal/health"
	"github.com/aaldebs99/doppler/internal/syncer"
)

var base = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

func get(h http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), method, path, nil))
	return rec
}

func handlerAt(s *health.State, now time.Time) http.Handler {
	return health.Handler(s, func() time.Time { return now }, 10*time.Second)
}

func TestHealthz_BeforeFirstTick(t *testing.T) {
	rec := get(handlerAt(&health.State{}, base), http.MethodGet, "/healthz")
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}

func TestHealthz_Fresh(t *testing.T) {
	s := &health.State{}
	s.Tick(base, time.Minute)
	// Exactly at the limit 2*period+slack is still healthy.
	rec := get(handlerAt(s, base.Add(130*time.Second)), http.MethodGet, "/healthz")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestHealthz_Stale(t *testing.T) {
	s := &health.State{}
	s.Tick(base, time.Minute)
	rec := get(handlerAt(s, base.Add(131*time.Second)), http.MethodGet, "/healthz")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d", rec.Code)
	}
	want := "stale: last tick 2026-01-02T12:00:00Z period 1m0s\n"
	if rec.Body.String() != want {
		t.Fatalf("body = %q, want %q", rec.Body.String(), want)
	}
}

func TestStatus_JSON(t *testing.T) {
	s := &health.State{}
	h := handlerAt(s, base)

	rec := get(h, http.MethodGet, "/status")
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type = %q", ct)
	}
	var empty map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &empty); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"lastTick", "period", "report"} {
		if v, ok := empty[k]; !ok || v != nil {
			t.Fatalf("%s = %v (present %v), want null", k, v, ok)
		}
	}

	s.Tick(base, time.Minute)
	s.SetReport(syncer.Report{Started: base, Failed: true})
	var got struct {
		LastTick string         `json:"lastTick"`
		Period   string         `json:"period"`
		Report   *syncer.Report `json:"report"`
	}
	rec = get(h, http.MethodGet, "/status")
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.LastTick != "2026-01-02T12:00:00Z" || got.Period != "1m0s" || got.Report == nil || !got.Report.Failed {
		t.Fatalf("got %+v", got)
	}
}

func TestHandler_RoutesAndMethods(t *testing.T) {
	h := handlerAt(&health.State{}, base)
	if rec := get(h, http.MethodGet, "/nope"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown path = %d", rec.Code)
	}
	if rec := get(h, http.MethodPost, "/healthz"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d", rec.Code)
	}
	if rec := get(h, http.MethodHead, "/healthz"); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "ok" && rec.Body.Len() != 0 {
		t.Errorf("HEAD = %d", rec.Code)
	}
}
