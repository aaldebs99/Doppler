package syncer_test

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/syncer"
)

const otherURL = "http://other.test"

// twoReplicas is a Syncer over a primary and two replicas that each need cnamePair's three CNAME
// writes. The replicas share one restart window, and after a restart each one's FTL is down for
// three uptime reads.
func twoReplicas() (*syncer.Syncer, []*fake, *overlap) {
	primary, replica := cnamePair()
	w := &overlap{}
	fakes := []*fake{newFake(replica), newFake(replica)}
	for _, f := range fakes {
		f.window = w
		f.setRestartShape(0, 3)
	}
	fl := newFleet(map[string]*fake{primaryURL: newFake(primary), replicaURL: fakes[0], otherURL: fakes[1]})
	s, _ := newSyncer(testConfig(replicaURL, otherURL), fl)
	s.SetReadyWait(5*time.Millisecond, 5*time.Second)
	return s, fakes, w
}

// Replicas restart FTL one at a time: each holds the heavy-operation lock from before its first
// CNAME write (or its pending-restart retry) until its API answers again, whichever way the
// restart came.
func TestRun_RestartsSerialisedAcrossReplicas(t *testing.T) {
	for _, tt := range []struct {
		name string
		// setup prepares the replicas; it may run the Syncer first.
		setup func(t *testing.T, s *syncer.Syncer, fakes []*fake)
	}{
		{name: "restart=true writes", setup: func(*testing.T, *syncer.Syncer, []*fake) {}},
		{name: "restartdns fallbacks", setup: func(_ *testing.T, _ *syncer.Syncer, fakes []*fake) {
			for _, f := range fakes {
				f.fail(cnameAddB, errBoom)
			}
		}},
		{name: "pending restart retries", setup: func(t *testing.T, s *syncer.Syncer, fakes []*fake) {
			// Run 1 saves every CNAME but cannot restart; run 2 retries the restart before reading.
			for _, f := range fakes {
				f.failApplied(cnameAddB, errBoom)
				f.fail("RestartDNS", errForbidden)
			}
			s.Run(t.Context())
			for _, f := range fakes {
				f.clearFault(cnameAddB)
				f.clearFault("RestartDNS")
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, fakes, w := twoReplicas()
			tt.setup(t, s, fakes)
			s.Run(t.Context())
			for i, f := range fakes {
				if n := f.restartCount(); n != 1 {
					t.Errorf("replica %d: %d FTL restart(s), want 1", i, n)
				}
			}
			if n := w.peak(); n != 1 {
				t.Errorf("at most %d replicas were between a restart and their API answering, want 1", n)
			}
		})
	}
}

// After a restart the replica keeps its hold until FTL answers again from a process that started
// after the restart was asked for: the old FTL answers the restarting request first and goes down
// only later. Only then does the session end.
func TestRun_WaitsForAPIAfterRestartBeforeLogout(t *testing.T) {
	_, r, fl := pair(cnamePair())
	// The old FTL answers two uptime reads, then is down for two.
	r.setRestartShape(2, 2)
	s, _ := newSyncer(testConfig(replicaURL), fl)
	s.SetReadyWait(time.Millisecond, 5*time.Second)
	rep := s.Run(t.Context())
	wantClean(t, rep)
	calls := r.log()
	wantStrings(t, "calls from the restart on", calls[slices.Index(calls, cnameAddB+" restart=true"):], []string{
		cnameAddB + " restart=true", "FTLUptime", "FTLUptime", "FTLUptime", "FTLUptime", "FTLUptime", "Logout",
	})
	got := only(t, rep)
	wantStrings(t, "warnings", got.Warnings, nil)
	if !got.Restarted {
		t.Error("Restarted = false, want true")
	}
}

// A replica whose API does not come back is a warning, not an error, and its session still ends.
func TestRun_APINotBackAfterRestartWarns(t *testing.T) {
	_, r, fl := pair(cnamePair())
	r.setRestartShape(0, 1<<30)
	s, _ := newSyncer(testConfig(replicaURL), fl)
	s.SetReadyWait(time.Millisecond, 50*time.Millisecond)
	rep := s.Run(t.Context())
	wantClean(t, rep)
	got := only(t, rep)
	wantStrings(t, "warnings", got.Warnings, []string{replicaURL + " did not come back within 0.05s after the FTL restart"})
	if calls := r.log(); calls[len(calls)-1] != "Logout" {
		t.Errorf("last call = %q, want Logout", calls[len(calls)-1])
	}
}

// A replica's own session ends when its restart has made the API drop it; a 401 is an answer.
func TestRun_SessionDroppedByRestartCountsAsBack(t *testing.T) {
	_, r, fl := pair(cnamePair())
	r.setRestartShape(0, 0)
	r.setHook(func(c call) {
		if c.method == "RestartDNS" || c.restart == "true" {
			r.fail("FTLUptime", apiError(http.StatusUnauthorized, "Unauthorized"))
		}
	})
	s, _ := newSyncer(testConfig(replicaURL), fl)
	s.SetReadyWait(time.Millisecond, 5*time.Second)
	rep := s.Run(t.Context())
	wantClean(t, rep)
	wantStrings(t, "warnings", only(t, rep).Warnings, nil)
	if n := r.count("FTLUptime"); n != 1 {
		t.Errorf("uptime reads = %d, want 1", n)
	}
}

// A dry run makes no restart, so it never waits for the heavy-operation lock.
func TestRun_DryRunNeverTakesRestartLock(t *testing.T) {
	_, _, fl := pair(cnamePair())
	c := testConfig(replicaURL)
	c.DryRun = true
	s, _ := newSyncer(c, fl)
	release := s.HoldHeavyLock()
	defer release()
	done := make(chan syncer.Report, 1)
	go func() { done <- s.Run(t.Context()) }()
	select {
	case rep := <-done:
		wantClean(t, rep)
	case <-time.After(5 * time.Second):
		t.Fatal("the dry run waited for the heavy-operation lock")
	}
}

// A CNAME write whose outcome is unknown (no 4xx refusal: a network error, a timeout, a 5xx once
// the retries ran out) may have been saved, so it is made live like one that went through: by the
// restartdns fallback. The write is still an error. A refusal changed nothing, so nothing restarts.
func TestRun_CNAMEUnknownOutcomeFallsBackToRestartDNS(t *testing.T) {
	onlyA := func() (primary, replica syncer.Snapshot) {
		primary, replica = onlyDefault(), onlyDefault()
		primary.CNAMEs = cfg("a.lan,t.lan")
		return primary, replica
	}
	for _, tt := range []struct {
		name      string
		pair      func() (syncer.Snapshot, syncer.Snapshot)
		fail      string
		err       error
		writes    []string
		restarted bool
	}{
		{
			name: "only write, 503", pair: onlyA, fail: cnameAddA, err: apiError(http.StatusServiceUnavailable, "busy"),
			writes: []string{cnameAddA + " restart=true", "RestartDNS"}, restarted: true,
		},
		{
			name: "only write, network error", pair: onlyA, fail: cnameAddA, err: errBoom,
			writes: []string{cnameAddA + " restart=true", "RestartDNS"}, restarted: true,
		},
		{
			name: "first of three, network error", pair: cnamePair, fail: cnameDelZ, err: errBoom,
			writes: []string{cnameDelZ + " restart=false", "RestartDNS"}, restarted: true,
		},
		{
			name: "only write, refused", pair: onlyA, fail: cnameAddA, err: apiError(http.StatusBadRequest, "Invalid CNAME"),
			writes: []string{cnameAddA + " restart=true"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, r, fl := pair(tt.pair())
			r.fail(tt.fail, tt.err)
			rep, _ := runOnce(t, testConfig(replicaURL), fl)
			wantStrings(t, "writes", r.writes(), tt.writes)
			got := only(t, rep)
			if len(got.Errors) != 1 || got.Restarted != tt.restarted || got.RestartPending {
				t.Errorf("errors = %q, Restarted = %v, RestartPending = %v; want one error, %v, false",
					got.Errors, got.Restarted, got.RestartPending, tt.restarted)
			}
		})
	}
}

// Under defer, nothing restarts, so nothing waits for the API either.
func TestRun_DeferNeverWaitsForAPI(t *testing.T) {
	_, r, fl := pair(cnamePair())
	c := testConfig(replicaURL)
	c.Sync.CNAMEs.OnChange = config.OnChangeDefer
	rep, _ := runOnce(t, c, fl)
	wantClean(t, rep)
	if n := r.count("FTLUptime"); n != 0 {
		t.Errorf("uptime reads = %d, want 0", n)
	}
}
