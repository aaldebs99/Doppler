package syncer_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/pihole"
	"github.com/aaldebs99/doppler/internal/syncer"
)

const (
	listA    = "https://lists.example/a.txt"
	listB    = "https://lists.example/b.txt"
	addListA = "AddAdList block " + listA
)

// adListChange is a primary with one adlist its replica lacks.
func adListChange() (primary, replica syncer.Snapshot) {
	primary, replica = onlyDefault(), onlyDefault()
	primary.AdLists = []pihole.AdList{adlist(blockList, listA, 0)}
	return primary, replica
}

// callsFrom returns the calls from the first one named first on, or none if there is no such call.
func callsFrom(calls []string, first string) []string {
	i := slices.Index(calls, first)
	if i < 0 {
		return nil
	}
	return calls[i:]
}

// gravityOnChange is testConfig with gravity rebuilt after adlist changes.
func gravityOnChange(replicas ...string) config.Config {
	c := testConfig(replicas...)
	c.Sync.AdLists.Gravity = config.GravityOnChange
	return c
}

// Under onChange a replica whose adlists changed rebuilds gravity once, last: after the CNAME
// phase and the wait for its API that follows an FTL restart. The next run has nothing to change
// and leaves gravity alone.
func TestRun_GravityOnChangeRunsOnceAfterAdListChange(t *testing.T) {
	primary, replica := adListChange()
	primary.CNAMEs = cfg("a.lan,t.lan")
	_, r, fl := pair(primary, replica)
	rep, _ := runOnce(t, gravityOnChange(replicaURL), fl)
	wantClean(t, rep)
	wantStrings(t, "calls from the adlist write on", callsFrom(r.log(), addListA), []string{
		addListA, cnameAddA + " restart=true", "FTLUptime", "RunGravity", "Logout",
	})
	got := only(t, rep)
	if !got.GravityRan || !got.Restarted {
		t.Errorf("GravityRan = %v, Restarted = %v; want true, true", got.GravityRan, got.Restarted)
	}
	wantStrings(t, "warnings", got.Warnings, nil)
	wantCounts(t, got, map[syncer.Kind]syncer.Counts{syncer.KindAdLists: {Added: 1}, syncer.KindCNAMEs: {Added: 1}})

	r.reset()
	again, _ := runOnce(t, gravityOnChange(replicaURL), fl)
	wantClean(t, again)
	wantStrings(t, "run 2 writes", r.writes(), nil)
	if only(t, again).GravityRan {
		t.Error("run 2: GravityRan = true, want false")
	}
}

// Client and domain changes do not touch gravity's adlists, so they never rebuild it, and an
// adlist the replica already has in the same form is no change either.
func TestRun_GravityNotRunWithoutAdListChange(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(primary *syncer.Snapshot)
		write  string
	}{
		{"client change", func(p *syncer.Snapshot) { p.Clients = []pihole.ClientEntry{client("10.0.0.20", 0)} }, "AddClient 10.0.0.20"},
		{"domain change", func(p *syncer.Snapshot) { p.Domains = []pihole.Domain{dom(deny, exact, "ads.example", 0)} }, "AddDomain deny/exact ads.example"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			primary, replica := adListChange()
			replica.AdLists = []pihole.AdList{adlist(blockList, listA, 0)}
			tt.mutate(&primary)
			_, r, fl := pair(primary, replica)
			rep, _ := runOnce(t, gravityOnChange(replicaURL), fl)
			wantClean(t, rep)
			wantStrings(t, "writes", r.writes(), []string{tt.write})
			got := only(t, rep)
			wantStrings(t, "warnings", got.Warnings, nil)
			if got.GravityRan {
				t.Error("GravityRan = true, want false")
			}
		})
	}
}

// Under never, nothing rebuilds gravity, so the replica keeps blocking from its old lists until
// something does: a warning says how many adlist changes wait for that. A list added and a list
// enabled again (here together with a new comment) both wait.
func TestRun_GravityNeverWarns(t *testing.T) {
	primary, replica := adListChange()
	primary.AdLists = append(primary.AdLists, adlist(allowList, listB, 0))
	replica.AdLists = []pihole.AdList{{Type: allowList, Address: listB, Comment: "old", Groups: []int{0}, Enabled: false}}
	_, r, fl := pair(primary, replica)
	c := testConfig(replicaURL)
	if c.Sync.AdLists.Gravity != config.GravityNever {
		t.Fatalf("default gravity = %q, want %q", c.Sync.AdLists.Gravity, config.GravityNever)
	}
	rep, _ := runOnce(t, c, fl)
	wantClean(t, rep)
	wantStrings(t, "writes", r.writes(), []string{addListA, "UpdateAdList allow " + listB})
	got := only(t, rep)
	wantStrings(t, "warnings", got.Warnings, []string{"2 adlist changes take effect at the next gravity run on " + replicaURL})
	if got.GravityRan {
		t.Error("GravityRan = true, want false")
	}
}

// Only a new adlist, or one enabled again, needs gravity: FTL answers through vw_gravity, which
// applies each list's enabled flag and groups at query time, and a deleted list takes its own
// gravity rows with it. So under onChange only those changes run gravity, and under never only
// they are counted in the warning; a comment, group, disable or delete change is live at once.
func TestRun_GravityOnlyForNewOrReEnabledAdLists(t *testing.T) {
	const updateListA = "UpdateAdList block " + listA
	shared := adlist(allowList, listB, 0)
	a := adlist(blockList, listA, 0)
	disabledA, commentedA, ungroupedA := a, a, adlist(blockList, listA)
	disabledA.Enabled, commentedA.Comment = false, "old"
	for _, tt := range []struct {
		name string
		// primary and replica are the adlists on each side, besides the list both have alike.
		primary, replica []pihole.AdList
		write            string
		gravity          bool
	}{
		{"add", []pihole.AdList{a}, nil, addListA, true},
		{"enable", []pihole.AdList{a}, []pihole.AdList{disabledA}, updateListA, true},
		{"comment", []pihole.AdList{a}, []pihole.AdList{commentedA}, updateListA, false},
		{"groups", []pihole.AdList{a}, []pihole.AdList{ungroupedA}, updateListA, false},
		{"disable", []pihole.AdList{disabledA}, []pihole.AdList{a}, updateListA, false},
		{"delete", nil, []pihole.AdList{a}, "DeleteAdList block " + listA, false},
	} {
		for _, mode := range []config.GravityMode{config.GravityOnChange, config.GravityNever} {
			t.Run(tt.name+"/"+string(mode), func(t *testing.T) {
				primary, replica := onlyDefault(), onlyDefault()
				primary.AdLists = append([]pihole.AdList{shared}, tt.primary...)
				replica.AdLists = append([]pihole.AdList{shared}, tt.replica...)
				_, r, fl := pair(primary, replica)
				c := testConfig(replicaURL)
				c.Sync.AdLists.Gravity = mode
				rep, _ := runOnce(t, c, fl)
				wantClean(t, rep)
				runs := tt.gravity && mode == config.GravityOnChange
				writes, warnings := []string{tt.write}, []string(nil)
				if runs {
					writes = append(writes, "RunGravity")
				}
				if tt.gravity && mode == config.GravityNever {
					warnings = []string{"1 adlist changes take effect at the next gravity run on " + replicaURL}
				}
				wantStrings(t, "writes", r.writes(), writes)
				got := only(t, rep)
				wantStrings(t, "warnings", got.Warnings, warnings)
				if got.GravityRan != runs {
					t.Errorf("GravityRan = %v, want %v", got.GravityRan, runs)
				}
			})
		}
	}
}

// A gravity run already in progress is a warning, not a failed run. It may have read the adlists
// before Doppler wrote them, and its database swap can then discard those writes; the next sync
// finds them missing and makes them again.
func TestRun_GravityAlreadyRunningWarns(t *testing.T) {
	_, r, fl := pair(adListChange())
	r.fail("RunGravity", apiError(http.StatusConflict, "Gravity is already running"))
	rep, _ := runOnce(t, gravityOnChange(replicaURL), fl)
	wantClean(t, rep)
	wantStrings(t, "writes", r.writes(), []string{addListA, "RunGravity"})
	got := only(t, rep)
	wantStrings(t, "warnings", got.Warnings, []string{
		"gravity already running on " + replicaURL + "; changes it did not include are re-applied on the next sync",
	})
	if got.GravityRan {
		t.Error("GravityRan = true, want false")
	}
}

// Any other gravity failure fails the run, with the remedy, and the run is not retried: a retry
// would start a second rebuild.
func TestRun_GravityFailureIsError(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
	}{
		{"gravity failed line", &pihole.APIError{
			Method: http.MethodPost, Path: "/api/action/gravity", Status: http.StatusOK, Key: "gravity_failed",
			Message: "Gravity failed: unable to download https://lists.example/a.txt",
		}},
		{"server error", apiError(http.StatusInternalServerError, "Internal Server Error")},
		{"network error", errBoom},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, r, fl := pair(adListChange())
			r.fail("RunGravity", tt.err)
			rep, _ := runOnce(t, gravityOnChange(replicaURL), fl)
			got := only(t, rep)
			wantStrings(t, "errors", got.Errors, []string{"gravity on " + replicaURL + ": " + tt.err.Error() + "; run 'pihole -g' there"})
			if !rep.Failed || got.GravityRan {
				t.Errorf("Failed = %v, GravityRan = %v; want true, false", rep.Failed, got.GravityRan)
			}
			if n := r.count("RunGravity"); n != 1 {
				t.Errorf("gravity runs = %d, want 1", n)
			}
		})
	}
}

// A 401 means the session is gone (FTL restarted with session restore off, or the replica waited
// for the heavy-operation lock past the session timeout) and gravity never started. Doppler logs
// in again once and asks once more; a second failure of either is the usual gravity error.
func TestRun_GravityLogsInAgainAfterUnauthorized(t *testing.T) {
	unauthorized := apiError(http.StatusUnauthorized, "Unauthorized")
	for _, tt := range []struct {
		name string
		// again is how the second gravity call answers, and login how the second login does.
		again, login error
		runs         int
		errors       []string
	}{
		{"second call succeeds", nil, nil, 2, nil},
		{"second call unauthorized too", unauthorized, nil, 2, []string{
			"gravity on " + replicaURL + ": " + unauthorized.Error() + "; run 'pihole -g' there",
		}},
		{"login fails", nil, errBoom, 1, []string{"gravity on " + replicaURL + ": boom; run 'pihole -g' there"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, r, fl := pair(adListChange())
			r.fail("RunGravity", unauthorized)
			r.setHook(func(c call) {
				if c.method == "RunGravity" {
					r.fail("RunGravity", tt.again)
					r.fail("Login", tt.login)
				}
			})
			rep, _ := runOnce(t, gravityOnChange(replicaURL), fl)
			got := only(t, rep)
			wantStrings(t, "errors", got.Errors, tt.errors)
			wantStrings(t, "warnings", got.Warnings, nil)
			if n := r.count("RunGravity"); n != tt.runs {
				t.Errorf("gravity calls = %d, want %d", n, tt.runs)
			}
			if n := r.count("Login"); n != 2 {
				t.Errorf("logins = %d, want 2", n)
			}
			if got.GravityRan != (tt.errors == nil) {
				t.Errorf("GravityRan = %v, want %v", got.GravityRan, tt.errors == nil)
			}
		})
	}
}

// When the replica's API did not come back after the FTL restart of its CNAME phase, gravity is
// skipped with a warning rather than sent to an FTL that is not there.
func TestRun_GravitySkippedWhenFTLDidNotComeBack(t *testing.T) {
	primary, replica := adListChange()
	primary.CNAMEs = cfg("a.lan,t.lan")
	_, r, fl := pair(primary, replica)
	r.setRestartShape(0, 1<<30)
	s, _ := newSyncer(gravityOnChange(replicaURL), fl)
	s.SetReadyWait(time.Millisecond, 50*time.Millisecond)
	rep := s.Run(t.Context())
	wantClean(t, rep)
	got := only(t, rep)
	wantStrings(t, "warnings", got.Warnings, []string{
		replicaURL + " did not come back within 0.05s after the FTL restart",
		"skipping gravity on " + replicaURL + ": FTL did not come back after its restart",
	})
	if n := r.count("RunGravity"); n != 0 || got.GravityRan {
		t.Errorf("gravity calls = %d, GravityRan = %v; want 0, false", n, got.GravityRan)
	}
}

// A dry run only logs the gravity run it would make, and never waits for the heavy-operation lock.
func TestRun_GravityDryRunPlansOnly(t *testing.T) {
	clientOnly := func() (primary, replica syncer.Snapshot) {
		primary, replica = onlyDefault(), onlyDefault()
		primary.Clients = []pihole.ClientEntry{client("10.0.0.20", 0)}
		return primary, replica
	}
	// adListUpdate is a replica whose copy of the primary's one adlist differs as change makes it.
	adListUpdate := func(change func(*pihole.AdList)) func() (syncer.Snapshot, syncer.Snapshot) {
		return func() (primary, replica syncer.Snapshot) {
			primary, replica = adListChange()
			replica.AdLists = []pihole.AdList{adlist(blockList, listA, 0)}
			change(&replica.AdLists[0])
			return primary, replica
		}
	}
	for _, tt := range []struct {
		name    string
		pair    func() (syncer.Snapshot, syncer.Snapshot)
		mode    config.GravityMode
		planned bool
	}{
		{"onChange, adlist added", adListChange, config.GravityOnChange, true},
		{"onChange, adlist enabled again", adListUpdate(func(l *pihole.AdList) { l.Enabled = false }), config.GravityOnChange, true},
		{"onChange, adlist comment changed", adListUpdate(func(l *pihole.AdList) { l.Comment = "old" }), config.GravityOnChange, false},
		{"onChange, client change", clientOnly, config.GravityOnChange, false},
		{"never, adlist added", adListChange, config.GravityNever, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, r, fl := pair(tt.pair())
			c := testConfig(replicaURL)
			c.DryRun, c.Sync.AdLists.Gravity = true, tt.mode
			s, buf := newSyncer(c, fl)
			release := s.HoldHeavyLock()
			defer release()
			done := make(chan syncer.Report, 1)
			go func() { done <- s.Run(t.Context()) }()
			var rep syncer.Report
			select {
			case rep = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the dry run waited for the heavy-operation lock")
			}
			wantClean(t, rep)
			wantStrings(t, "writes", r.writes(), nil)
			if only(t, rep).GravityRan {
				t.Error("GravityRan = true, want false")
			}
			line := `msg="planned gravity" replica=` + replicaURL + ` planned=true`
			if got := strings.Contains(buf.String(), line); got != tt.planned {
				t.Errorf("logged %q: %v, want %v:\n%s", line, got, tt.planned, buf.String())
			}
		})
	}
}

// Replicas rebuild gravity one at a time, and never while another replica restarts FTL: gravity
// and restarts take the same lock.
func TestRun_GravitySerialisedAcrossReplicas(t *testing.T) {
	for _, tt := range []struct {
		name string
		// replicas seeds the two replicas, which share the primary from adListChange plus a CNAME.
		replicas func() (a, b syncer.Snapshot)
		runs     [2]int
	}{
		{name: "two gravity runs", runs: [2]int{1, 1}, replicas: func() (a, b syncer.Snapshot) {
			_, a = adListChange()
			a.CNAMEs = cfg("a.lan,t.lan")
			return a, a
		}},
		{name: "a gravity run and an FTL restart", runs: [2]int{0, 1}, replicas: func() (a, b syncer.Snapshot) {
			// a only needs the CNAME, which restarts FTL; b only the adlist, which runs gravity.
			_, a = adListChange()
			a.AdLists = []pihole.AdList{adlist(blockList, listA, 0)}
			_, b = adListChange()
			b.CNAMEs = cfg("a.lan,t.lan")
			return a, b
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			primary, _ := adListChange()
			primary.CNAMEs = cfg("a.lan,t.lan")
			a, b := tt.replicas()
			w := &overlap{}
			fakes := []*fake{newFake(a), newFake(b)}
			for _, f := range fakes {
				// Restarts and gravity runs count in one window, so any overlap of the two shows.
				f.window, f.gravityWindow, f.gravityHold = w, w, 50*time.Millisecond
				f.setRestartShape(0, 3)
			}
			fl := newFleet(map[string]*fake{primaryURL: newFake(primary), replicaURL: fakes[0], otherURL: fakes[1]})
			s, _ := newSyncer(gravityOnChange(replicaURL, otherURL), fl)
			s.SetReadyWait(5*time.Millisecond, 5*time.Second)
			rep := s.Run(t.Context())
			wantClean(t, rep)
			for i, f := range fakes {
				if n := f.count("RunGravity"); n != tt.runs[i] {
					t.Errorf("replica %d: %d gravity run(s), want %d", i, n, tt.runs[i])
				}
			}
			if n := w.peak(); n != 1 {
				t.Errorf("at most %d replicas were in a gravity run or an FTL restart at once, want 1", n)
			}
		})
	}
}

// Gravity runs when an adlist write that needs it went through or may have: one whose outcome is
// unknown (no 4xx refusal) may have been saved, as for CNAMEs. A write that fails after such a
// write went through does not undo it, so gravity still runs. A refused adlist write, a failure
// before any adlist write, or an unknown outcome for a write gravity does not need (a comment
// change), leaves nothing for gravity to rebuild, so nothing runs.
func TestRun_GravityAfterUnknownOutcomeAdListWrite(t *testing.T) {
	const (
		addClient = "AddClient 10.0.0.20"
		listWrite = "adlists add block " + listA
	)
	// commented gives the replica the primary's adlist with another comment, so the adlist write is
	// an update that needs no gravity.
	commented := func(replica *syncer.Snapshot) {
		replica.AdLists = []pihole.AdList{{Type: blockList, Address: listA, Comment: "old", Groups: []int{0}, Enabled: true}}
	}
	for _, tt := range []struct {
		name string
		// replica, when set, adjusts the replica.
		replica func(*syncer.Snapshot)
		fail    string
		err     error
		// write names the failed write in the replica's one error.
		write   string
		gravity bool
	}{
		{"adlist add, network error", nil, addListA, errBoom, listWrite, true},
		{"adlist add, 503", nil, addListA, apiError(http.StatusServiceUnavailable, "busy"), listWrite, true},
		{"adlist add, refused", nil, addListA, apiError(http.StatusBadRequest, "Invalid address"), listWrite, false},
		{"adlist comment update, network error", commented, "UpdateAdList block " + listA, errBoom, "adlists update block " + listA, false},
		{"later client write fails", nil, addClient, apiError(http.StatusBadRequest, "Invalid client"), "clients add 10.0.0.20", true},
		{"earlier group write fails", nil, "AddGroup kids", apiError(http.StatusBadRequest, "Invalid name"), "groups add kids", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			primary, replica := adListChange()
			primary.Groups = append(primary.Groups, grp(1, "kids"))
			primary.Clients = []pihole.ClientEntry{client("10.0.0.20", 0)}
			if tt.replica != nil {
				tt.replica(&replica)
			}
			_, r, fl := pair(primary, replica)
			r.fail(tt.fail, tt.err)
			rep, _ := runOnce(t, gravityOnChange(replicaURL), fl)
			got := only(t, rep)
			if len(got.Errors) != 1 || !strings.HasPrefix(got.Errors[0], tt.write+" on "+replicaURL+": ") {
				t.Errorf("errors = %q, want only the failed write %q", got.Errors, tt.write)
			}
			want := 0
			if tt.gravity {
				want = 1
			}
			if n := r.count("RunGravity"); n != want || got.GravityRan != tt.gravity {
				t.Errorf("gravity runs = %d, GravityRan = %v; want %d, %v", n, got.GravityRan, want, tt.gravity)
			}
		})
	}
}
