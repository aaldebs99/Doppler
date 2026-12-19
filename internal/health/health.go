// Package health serves the liveness and status endpoints.
package health

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/aaldebs99/doppler/internal/syncer"
)

// State is what the endpoints report. It is safe for concurrent use.
type State struct {
	mu       sync.Mutex
	lastTick time.Time
	period   time.Duration
	report   *syncer.Report
}

// Tick records that a run started at the given time and the period until the next one.
func (s *State) Tick(at time.Time, period time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastTick, s.period = at, period
}

// SetReport stores a copy of the latest run report.
func (s *State) SetReport(r syncer.Report) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.report = &r
}

func (s *State) snapshot() (time.Time, time.Duration, *syncer.Report) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastTick, s.period, s.report
}

type statusBody struct {
	LastTick *string        `json:"lastTick"`
	Period   *string        `json:"period"`
	Report   *syncer.Report `json:"report"`
}

// Handler serves /healthz and /status. Health turns 503 when the last tick is older than twice
// the period plus slack; before the first tick it is healthy.
func Handler(s *State, now func() time.Time, slack time.Duration) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if !allowed(w, r) {
			return
		}
		last, period, _ := s.snapshot()
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if !last.IsZero() && now().Sub(last) > 2*period+slack {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprintf(w, "stale: last tick %s period %s\n", last.Format(time.RFC3339), period)
			return
		}
		_, _ = fmt.Fprint(w, "ok\n")
	})
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		if !allowed(w, r) {
			return
		}
		last, period, report := s.snapshot()
		body := statusBody{Report: report}
		if !last.IsZero() {
			ts, p := last.Format(time.RFC3339), period.String()
			body.LastTick, body.Period = &ts, &p
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	})
	return mux
}

func allowed(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	w.Header().Set("Allow", "GET, HEAD")
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	return false
}
