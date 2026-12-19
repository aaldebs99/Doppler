package syncer_test

import (
	"bytes"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aaldebs99/doppler/internal/syncer"
)

// clock is a settable test clock, safe to read from the replicas' goroutines.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// pendingRun1 runs a Syncer on a test clock once over a replica that ends restart-pending: of its
// three CNAME writes the last fails as failLast makes it fail, and the replica refuses restartdns.
// The clock stands still, so the replica became pending at the clock's time. The replica's call
// log is cleared for the next run.
func pendingRun1(t *testing.T, failLast func(*fake, string, error)) (*syncer.Syncer, *fake, *clock, *bytes.Buffer) {
	t.Helper()
	_, r, fl := pair(cnamePair())
	failLast(r, cnameAddB, errBoom)
	r.fail("RestartDNS", errForbidden)
	s, logs := newSyncer(testConfig(replicaURL), fl)
	clk := &clock{t: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
	s.SetClock(clk.now)
	got := only(t, s.Run(t.Context()))
	if !got.RestartPending || !slices.Contains(got.Errors, pendingError) {
		t.Fatalf("run 1: RestartPending = %v, errors = %q; want the replica restart-pending", got.RestartPending, got.Errors)
	}
	r.reset()
	return s, r, clk, logs
}

func TestRun_SuccessfulRestartWriteClearsPending(t *testing.T) {
	// The last CNAME write is refused outright, so run 2 sends it again; restartdns stays refused.
	s, r, _, _ := pendingRun1(t, (*fake).fail)
	r.clearFault(cnameAddB)
	second := s.Run(t.Context())
	wantStrings(t, "run 2 writes", r.writes(), []string{"RestartDNS", cnameAddB + " restart=true"})
	// The write's own restart made every saved change live.
	if got := only(t, second); !got.Restarted || got.RestartPending {
		t.Errorf("run 2: Restarted = %v, RestartPending = %v; want true, false", got.Restarted, got.RestartPending)
	}

	r.reset()
	wantClean(t, s.Run(t.Context()))
	wantStrings(t, "run 3 writes", r.writes(), nil)
	if n := r.count("FTLUptime"); n != 0 {
		t.Errorf("run 3 uptime reads = %d, want 0: nothing is pending", n)
	}
}

func TestRun_PendingClearedWhenFTLRestartedSince(t *testing.T) {
	// The last CNAME was saved, so only the restart is missing; restartdns stays refused.
	s, r, clk, logs := pendingRun1(t, (*fake).failApplied)
	clk.advance(10 * time.Minute)
	// FTL started 5 minutes after the replica became pending: someone restarted it.
	r.setUptime(5 * time.Minute)
	second := s.Run(t.Context())
	wantClean(t, second)
	wantStrings(t, "run 2 writes", r.writes(), nil)
	if got := only(t, second); got.Restarted || got.RestartPending {
		t.Errorf("run 2: Restarted = %v, RestartPending = %v; want false, false (Doppler did not restart it)", got.Restarted, got.RestartPending)
	}
	if !strings.Contains(logs.String(), "FTL restarted since the missed restart; pending flag cleared") {
		t.Errorf("no log line about the cleared flag:\n%s", logs)
	}

	r.reset()
	wantClean(t, s.Run(t.Context()))
	if n := r.count("FTLUptime"); n != 0 {
		t.Errorf("run 3 uptime reads = %d, want 0: the flag is cleared", n)
	}
}

func TestRun_PendingRetriedWhenFTLNotRestarted(t *testing.T) {
	s, r, clk, _ := pendingRun1(t, (*fake).failApplied)
	clk.advance(10 * time.Minute)
	// FTL started a minute before the replica became pending: the change is still not live.
	r.setUptime(11 * time.Minute)
	r.clearFault("RestartDNS")
	second := s.Run(t.Context())
	wantClean(t, second)
	// The retried restart is waited out before anything is read.
	wantStrings(t, "run 2 calls", r.log()[:6], []string{"Login", "Version", "FTLUptime", "RestartDNS", "FTLUptime", "Groups"})
	wantStrings(t, "run 2 writes", r.writes(), []string{"RestartDNS"})
	if got := only(t, second); !got.Restarted || got.RestartPending {
		t.Errorf("run 2: Restarted = %v, RestartPending = %v; want true, false", got.Restarted, got.RestartPending)
	}
}

func TestRun_PendingUptimeErrorFallsBackToRestartDNS(t *testing.T) {
	s, r, clk, _ := pendingRun1(t, (*fake).failApplied)
	clk.advance(10 * time.Minute)
	// The uptime cannot be read before the restart; the restarted FTL answers it again.
	r.fail("FTLUptime", errBoom)
	r.setHook(func(c call) {
		if c.method == "RestartDNS" {
			r.clearFault("FTLUptime")
		}
	})
	r.clearFault("RestartDNS")
	second := s.Run(t.Context())
	wantClean(t, second)
	got := only(t, second)
	wantStrings(t, "warnings", got.Warnings, []string{"could not read FTL uptime on " + replicaURL + ": boom"})
	wantStrings(t, "run 2 writes", r.writes(), []string{"RestartDNS"})
	if !got.Restarted {
		t.Error("run 2: Restarted = false, want true after restartdns")
	}
}

func TestRun_PendingKeepsItsStartAcrossFailedRetries(t *testing.T) {
	s, r, clk, _ := pendingRun1(t, (*fake).failApplied)
	// Run 2, ten minutes on: the uptime cannot be read and restartdns is still refused.
	clk.advance(10 * time.Minute)
	r.fail("FTLUptime", errBoom)
	if got := only(t, s.Run(t.Context())); !got.RestartPending {
		t.Fatalf("run 2: RestartPending = false, want true; errors %q", got.Errors)
	}
	// Run 3, fifteen minutes later: FTL started five minutes after run 1, before run 2. Run 2 saved
	// nothing new, so that start made run 1's changes live.
	clk.advance(15 * time.Minute)
	r.clearFault("FTLUptime")
	r.setUptime(20 * time.Minute)
	r.reset()
	wantClean(t, s.Run(t.Context()))
	wantStrings(t, "run 3 writes", r.writes(), nil)
}
