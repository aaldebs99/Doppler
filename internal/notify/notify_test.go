package notify_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aaldebs99/doppler/internal/notify"
	"github.com/aaldebs99/doppler/internal/syncer"
)

type hit struct {
	path, ct, ua string
	report       syncer.Report
}

func server(t *testing.T, status int) (*httptest.Server, func() []hit) {
	t.Helper()
	var mu sync.Mutex
	var hits []hit
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rep syncer.Report
		_ = json.NewDecoder(r.Body).Decode(&rep)
		mu.Lock()
		hits = append(hits, hit{r.URL.Path, r.Header.Get("Content-Type"), r.Header.Get("User-Agent"), rep})
		mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []hit {
		mu.Lock()
		defer mu.Unlock()
		return append([]hit(nil), hits...)
	}
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestNotify_SuccessAndFailureRouting(t *testing.T) {
	srv, hits := server(t, http.StatusOK)
	n := notify.New(srv.URL+"/ok", srv.URL+"/fail", time.Second, discard())

	n.Send(context.Background(), syncer.Report{})
	n.Send(context.Background(), syncer.Report{Failed: true, PrimaryError: "down"})

	got := hits()
	if len(got) != 2 {
		t.Fatalf("hits = %d", len(got))
	}
	if got[0].path != "/ok" || got[1].path != "/fail" {
		t.Fatalf("paths = %q, %q", got[0].path, got[1].path)
	}
	if got[0].ct != "application/json" || got[0].ua != "doppler" {
		t.Fatalf("headers = %q %q", got[0].ct, got[0].ua)
	}
	if !got[1].report.Failed || got[1].report.PrimaryError != "down" {
		t.Fatalf("body = %+v", got[1].report)
	}
}

func TestNotify_EmptyURLNoop(t *testing.T) {
	srv, hits := server(t, http.StatusOK)
	n := notify.New("", srv.URL+"/fail", time.Second, discard())
	n.Send(context.Background(), syncer.Report{})
	if len(hits()) != 0 {
		t.Fatal("request sent for an empty success URL")
	}
	n = notify.New(srv.URL+"/ok", "", time.Second, discard())
	n.Send(context.Background(), syncer.Report{Failed: true})
	if len(hits()) != 0 {
		t.Fatal("request sent for an empty failure URL")
	}
}

func TestNotify_ErrorsOnlyLogged(t *testing.T) {
	srv, _ := server(t, http.StatusInternalServerError)
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))

	n := notify.New(srv.URL+"/token123?key=secret", "", time.Second, log)
	n.Send(context.Background(), syncer.Report{})
	out := buf.String()
	for _, want := range []string{"webhook delivery failed", "route=success", "status=500", "target=" + srv.URL} {
		if !strings.Contains(out, want) {
			t.Errorf("log %q lacks %q", out, want)
		}
	}
	if strings.Contains(out, "token123") || strings.Contains(out, "secret") {
		t.Errorf("log leaks URL path or query: %q", out)
	}

	// Network error: a closed server.
	buf.Reset()
	dead := httptest.NewServer(http.NotFoundHandler())
	url := dead.URL
	dead.Close()
	n = notify.New("", url+"/token456?key=secret", time.Second, log)
	n.Send(context.Background(), syncer.Report{Failed: true})
	out = buf.String()
	if !strings.Contains(out, "route=failure") || !strings.Contains(out, "err=") {
		t.Errorf("log = %q", out)
	}
	if strings.Contains(out, "token456") || strings.Contains(out, "secret") {
		t.Errorf("log leaks URL path or query: %q", out)
	}
}
