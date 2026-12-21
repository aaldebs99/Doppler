package syncer_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/syncer"
)

func TestRun_NoOpMakesZeroWrites(t *testing.T) {
	primary, replica := fixture(), fixture()
	if len(primary.AdLists) == 0 || len(primary.Clients) == 0 {
		t.Fatal("the fixture must hold adlists and clients")
	}
	// The replica spells the client's MAC in upper case, which is the same client.
	replica.Clients[0].Client = strings.ToUpper(replica.Clients[0].Client)
	_, r, fl := pair(primary, replica)
	c := testConfig(replicaURL)
	c.Sync.AdLists.Gravity = config.GravityOnChange
	rep, logs := runOnce(t, c, fl)
	wantClean(t, rep)
	wantStrings(t, "writes", r.writes(), nil)
	got := only(t, rep)
	wantCounts(t, got, nil)
	if rep.Writes() != 0 || got.Restarted || got.GravityRan {
		t.Errorf("Writes() = %d, Restarted = %v, GravityRan = %v; want 0, false, false", rep.Writes(), got.Restarted, got.GravityRan)
	}
	if !strings.Contains(logs, `msg="no changes" replica=`+replicaURL) {
		t.Errorf("no summary line saying no changes:\n%s", logs)
	}
}

func TestRun_DryRunWritesNothing(t *testing.T) {
	_, r, fl := pair(mixed())
	c := testConfig(replicaURL)
	c.DryRun = true
	rep, logs := runOnce(t, c, fl)
	wantClean(t, rep)
	wantStrings(t, "writes", r.writes(), nil)
	wantCounts(t, only(t, rep), mixedCounts)
	if !rep.DryRun || rep.Writes() != 0 {
		t.Errorf("DryRun = %v, Writes() = %d; want true, 0", rep.DryRun, rep.Writes())
	}
	if n := r.count("Logout"); n != 1 {
		t.Errorf("logouts = %d, want 1", n)
	}
	if n := strings.Count(logs, "planned=true"); n != len(mixedWrites)+1 {
		t.Errorf("planned=true lines = %d, want one per write plus the summary (%d):\n%s", n, len(mixedWrites)+1, logs)
	}
}

func TestRun_ReplicaFailureIsolated(t *testing.T) {
	primary, replica := mixed()
	const brokenURL = "http://broken.test"
	broken, healthy := newFake(replica), newFake(replica)
	broken.fail("Login", errBoom)
	fl := newFleet(map[string]*fake{primaryURL: newFake(primary), brokenURL: broken, replicaURL: healthy})
	rep, _ := runOnce(t, testConfig(brokenURL, replicaURL), fl)
	if !rep.Failed || len(rep.Replicas) != 2 {
		t.Fatalf("Failed = %v, replicas = %d; want true, 2", rep.Failed, len(rep.Replicas))
	}
	a, b := rep.Replicas[0], rep.Replicas[1]
	if a.URL != brokenURL || b.URL != replicaURL {
		t.Errorf("replica order = %s, %s; want the configured order", a.URL, b.URL)
	}
	wantStrings(t, "broken errors", a.Errors, []string{"login on " + brokenURL + ": boom"})
	wantStrings(t, "healthy errors", b.Errors, nil)
	wantStrings(t, "healthy writes", healthy.writes(), mixedWrites)
}

func TestRun_PrimaryReadFailureTouchesNoReplica(t *testing.T) {
	for _, tt := range []struct{ key, want string }{
		{"Login", "login on " + primaryURL + ": boom"},
		{"Domains", "read domains on " + primaryURL + ": boom"},
	} {
		t.Run(tt.key, func(t *testing.T) {
			p, r, fl := pair(mixed())
			p.fail(tt.key, errBoom)
			rep, _ := runOnce(t, testConfig(replicaURL), fl)
			if !rep.Failed || rep.PrimaryError != tt.want || len(rep.Replicas) != 0 {
				t.Errorf("Failed = %v, PrimaryError = %q, replicas = %d; want true, %q, 0", rep.Failed, rep.PrimaryError, len(rep.Replicas), tt.want)
			}
			wantStrings(t, "clients created", fl.createdURLs(), []string{primaryURL})
			wantStrings(t, "replica calls", r.log(), nil)
			if n := p.count("Logout"); n != 1 {
				t.Errorf("primary logouts = %d, want 1", n)
			}
		})
	}
}

func TestRun_LogoutAlwaysCalled(t *testing.T) {
	for _, tt := range []struct {
		name string
		// setup prepares the replica and returns the context to run with.
		setup  func(t *testing.T, r *fake) context.Context
		failed bool
	}{
		{name: "success", setup: func(t *testing.T, _ *fake) context.Context { return t.Context() }},
		{name: "mid-apply error", failed: true, setup: func(t *testing.T, r *fake) context.Context {
			r.fail("AddDomain deny/exact ads.example", errBoom)
			return t.Context()
		}},
		{name: "context cancelled", failed: true, setup: func(t *testing.T, r *fake) context.Context {
			ctx, cancel := context.WithCancel(t.Context())
			r.setHook(func(c call) {
				if c.method == "Domains" {
					cancel()
				}
			})
			return ctx
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p, r, fl := pair(mixed())
			rep, _ := runCtx(tt.setup(t, r), t, testConfig(replicaURL), fl)
			if rep.Failed != tt.failed {
				t.Errorf("Failed = %v, want %v (errors %q)", rep.Failed, tt.failed, only(t, rep).Errors)
			}
			for name, f := range map[string]*fake{"primary": p, "replica": r} {
				if !slices.Equal(f.logoutCtxErrs, []error{nil}) {
					t.Errorf("%s logouts saw context errors %v, want one live context", name, f.logoutCtxErrs)
				}
			}
		})
	}
}

func TestRun_OldFTLRejected(t *testing.T) {
	_, r, fl := pair(mixed())
	r.version = "v6.2"
	rep, _ := runOnce(t, testConfig(replicaURL), fl)
	got := only(t, rep)
	wantStrings(t, "errors", got.Errors, []string{"FTL v6.2 on " + replicaURL + " is older than v6.3 (needed for ?restart=false); skipping"})
	wantStrings(t, "replica calls", r.log(), []string{"Login", "Version", "Logout"})
	if !rep.Failed {
		t.Error("Failed = false, want true")
	}
}

func TestRun_UnparsableVersionWarnsAndContinues(t *testing.T) {
	_, r, fl := pair(mixed())
	r.version = "vDev-1a2b3c4"
	rep, _ := runOnce(t, testConfig(replicaURL), fl)
	wantClean(t, rep)
	// The run goes on to the end, gravity's deferral warning included: of the three adlist
	// changes, only the new list waits for gravity.
	wantStrings(t, "warnings", only(t, rep).Warnings, []string{
		`could not parse FTL version "vDev-1a2b3c4"; assuming >= 6.3`,
		"1 adlist changes take effect at the next gravity run on " + replicaURL,
	})
	wantStrings(t, "writes", r.writes(), mixedWrites)
}

func TestRun_GuardBlocksPruneAndFails(t *testing.T) {
	primary, replica := onlyDefault(), onlyDefault()
	primary.Groups = append(primary.Groups, grp(1, "kids"))
	replica.Hosts = cfg("10.0.0.1 a.lan", "10.0.0.2 b.lan")
	_, r, fl := pair(primary, replica)
	rep, _ := runOnce(t, testConfig(replicaURL), fl)
	got := only(t, rep)
	wantStrings(t, "errors", got.Errors, []string{
		"refusing to prune dnsHosts on " + replicaURL + ": primary has none, replica has 2 (set prune.allowEmptyPrimary to allow)",
	})
	if !rep.Failed || got.Guarded[syncer.KindHosts] != 2 || len(got.Guarded) != 1 {
		t.Errorf("Failed = %v, Guarded = %v; want true, map[dnsHosts:2]", rep.Failed, got.Guarded)
	}
	// The other kinds still sync.
	wantStrings(t, "writes", r.writes(), []string{"AddGroup kids"})
}

func TestRun_ReadsOnlyWhatKindsNeed(t *testing.T) {
	for _, tt := range []struct {
		name                  string
		groups, domains, cnms bool
		adlists, clients      bool
		prune                 bool
		primary, replica      []string
	}{
		{
			name: "cnames only", cnms: true, prune: true,
			primary: []string{"ConfigArray dns/cnameRecords"},
			replica: []string{"ConfigArray dns/cnameRecords", "ConfigReadOnly"},
		},
		{
			name: "domains without groups", domains: true, prune: true,
			primary: []string{"Groups", "Domains"},
			replica: []string{"Groups", "Domains"},
		},
		{
			name: "groups with prune", groups: true, prune: true,
			primary: []string{"Groups"},
			replica: []string{"Groups", "Domains", "AdLists", "Clients"},
		},
		{name: "groups without prune", groups: true, primary: []string{"Groups"}, replica: []string{"Groups"}},
		{
			// Adlists and clients name their groups by ID, so they need the groups on both sides.
			name: "adlists only", adlists: true, prune: true,
			primary: []string{"Groups", "AdLists"},
			replica: []string{"Groups", "AdLists"},
		},
		{
			name: "clients only", clients: true, prune: true,
			primary: []string{"Groups", "Clients"},
			replica: []string{"Groups", "Clients"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p, r, fl := pair(fixture(), fixture())
			c := testConfig(replicaURL)
			c.Sync.Groups, c.Sync.Domains, c.Sync.DNSHosts, c.Sync.CNAMEs.Enabled = tt.groups, tt.domains, false, tt.cnms
			c.Sync.AdLists.Enabled, c.Sync.Clients = tt.adlists, tt.clients
			c.Prune.Enabled = tt.prune
			rep, _ := runOnce(t, c, fl)
			wantClean(t, rep)
			wantStrings(t, "primary calls", p.log(), slices.Concat([]string{"Login"}, tt.primary, []string{"Logout"}))
			wantStrings(t, "replica calls", r.log(), slices.Concat([]string{"Login", "Version"}, tt.replica, []string{"Logout"}))
		})
	}
}

// gate holds every Login until want replicas are logged in at once, and records the most that
// ever were. If the Syncer never reaches want, each Login gives up after a timeout.
type gate struct {
	mu       sync.Mutex
	in, most int
	want     int
	full     chan struct{}
}

func (g *gate) hook(c call) {
	g.mu.Lock()
	switch c.method {
	case "Login":
		g.in++
		if g.in > g.most {
			g.most = g.in
			if g.most == g.want {
				close(g.full)
			}
		}
	case "Logout":
		g.in--
	}
	g.mu.Unlock()
	if c.method == "Login" {
		select {
		case <-g.full:
		case <-time.After(2 * time.Second):
		}
	}
}

func TestRun_ConcurrencyBound(t *testing.T) {
	g := &gate{want: 4, full: make(chan struct{})}
	fakes := map[string]*fake{primaryURL: newFake(fixture())}
	var urls []string
	for i := range 8 {
		u := fmt.Sprintf("http://replica-%d.test", i)
		urls = append(urls, u)
		fakes[u] = newFake(fixture())
		fakes[u].setHook(g.hook)
	}
	rep, _ := runOnce(t, testConfig(urls...), newFleet(fakes))
	wantClean(t, rep)
	if g.most != 4 {
		t.Errorf("most replicas in flight = %d, want 4", g.most)
	}
	var got []string
	for _, r := range rep.Replicas {
		got = append(got, r.URL)
	}
	wantStrings(t, "report order", got, urls)
}

// jsonKeys returns the sorted keys of a JSON object.
func jsonKeys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not a JSON object: %s", raw)
	}
	return slices.Sorted(maps.Keys(m))
}

// firstOf returns the first element of a JSON array, or the first value of a JSON object.
func firstOf(t *testing.T, raw json.RawMessage) json.RawMessage {
	t.Helper()
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil && len(list) > 0 {
		return list[0]
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		t.Fatalf("no first element in %s", raw)
	}
	return m[slices.Sorted(maps.Keys(m))[0]]
}

// field returns one member of a JSON object.
func field(t *testing.T, raw json.RawMessage, name string) json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not a JSON object: %s", raw)
	}
	return m[name]
}

func TestReport_JSONShape(t *testing.T) {
	// With clients not synced, the replica's own client keeps its group legacy, so that the report
	// keeps one.
	_, _, fl := pair(mixed())
	c := testConfig(replicaURL)
	c.Sync.Clients = false
	rep, _ := runOnce(t, c, fl)
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), canary) {
		t.Errorf("report contains the password: %s", raw)
	}
	wantStrings(t, "report keys", jsonKeys(t, raw), []string{"dryRun", "failed", "finished", "replicas", "started"})
	r := firstOf(t, field(t, raw, "replicas"))
	wantStrings(t, "replica keys", jsonKeys(t, r), []string{
		"counts", "errors", "gravityRan", "guarded", "kept", "restartPending", "restarted", "skipped", "url", "warnings",
	})
	wantStrings(t, "counts kinds", jsonKeys(t, field(t, r, "counts")), []string{"adlists", "cnames", "dnsHosts", "domains", "groups"})
	wantStrings(t, "counts keys", jsonKeys(t, firstOf(t, field(t, r, "counts"))), []string{"added", "deleted", "updated"})
	wantStrings(t, "kept keys", jsonKeys(t, firstOf(t, field(t, r, "kept"))), []string{"adLists", "clients", "domains", "name"})

	p, _, fl := pair(mixed())
	p.fail("Login", errBoom)
	failed, _ := runOnce(t, testConfig(replicaURL), fl)
	raw, err = json.Marshal(failed)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(jsonKeys(t, raw), "primaryError") {
		t.Errorf("failed-primary report has no primaryError: %s", raw)
	}
}

// An empty collection is always [] or {} in the report, never null, so that consumers of /status
// and the webhooks need no null checks.
func TestReport_EmptyCollectionsAreNotNull(t *testing.T) {
	_, _, fl := pair(fixture(), fixture())
	rep, _ := runOnce(t, testConfig(replicaURL), fl)
	wantClean(t, rep)
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	r := firstOf(t, field(t, raw, "replicas"))
	for name, want := range map[string]string{
		"counts": "{}", "guarded": "{}", "skipped": "{}", "kept": "[]", "warnings": "[]", "errors": "[]",
	} {
		if got := string(field(t, r, name)); got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
}
