//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/pihole"
	"github.com/aaldebs99/doppler/internal/syncer"
)

const (
	// restartGrace is how long a run's last restart=true write may take to turn into a restart.
	// FTL answers the write first and goes down about a second later, so without this pause the
	// readiness checks could pass on the FTL that is about to restart.
	restartGrace = 3 * time.Second
	// gravityListPath is the blocklist file the gravity scenario writes into every container, and
	// gravityDomain the one domain it lists.
	gravityListPath = "/etc/pihole/doppler-e2e.list"
	gravityDomain   = "gravity-e2e.example"
	// blockedAnswer is how Pi-hole's default blocking mode (NULL) answers a blocked A query.
	blockedAnswer = "0.0.0.0"
	// blockedTimeout bounds the wait for a replica to block gravityDomain after its gravity run.
	blockedTimeout = 60 * time.Second
	// gravityBudget bounds each sync of the gravity scenario, both replicas' gravity runs included.
	// Pi-hole's own 15-minute GravityTimeout per replica would overrun go test's 20-minute timeout,
	// which panics without running any cleanup and so leaves the containers behind.
	gravityBudget = 4 * time.Minute
	// pinnedHost is RO's dns.hosts, pinned through FTLCONF_dns_hosts.
	pinnedHost = "10.9.9.9 pinned.lan"
	// blockList is the adlist P and R both have, with different comments.
	blockList = "https://lists.example/block.txt"
	// replicaMAC is R's copy of P's client AA:BB:CC:DD:EE:01: the same MAC in lower case, which
	// Pi-hole stores as given. R's copy has another comment, so a sync updates it, addressed by
	// R's spelling, and must neither rewrite that spelling nor add a second row for the MAC.
	replicaMAC = "aa:bb:cc:dd:ee:01"
	// macComment is P's comment on that client.
	macComment = "kids laptop"
	// legacyList is R's replica-only adlist. Its reserved characters (?, &, = and a % escape of its
	// own) make the DELETE that prunes it exercise the path escaping against a real Pi-hole.
	legacyList = "https://lists.invalid/legacy.txt?a=1&b=%20c"
)

// env is the shared cast: P the primary, R a replica with stale and extra entries, RO a replica
// whose dns.hosts is pinned by an environment variable, all on network.
type env struct {
	network  string
	p, r, ro container
}

func (e *env) all() []container { return []container{e.p, e.r, e.ro} }

// TestE2E runs every scenario against each Pi-hole image, one after the other, each image with its
// own network and containers.
func TestE2E(t *testing.T) {
	requireDocker(t)
	for _, img := range piholeImages {
		t.Run(img.name, func(t *testing.T) { runScenarios(t, img.ref) })
	}
}

func runScenarios(t *testing.T, image string) {
	id := randomHex(t, 3)
	network := newNetwork(t, id)
	prefix := "doppler-e2e-" + id
	e := &env{
		network: network,
		p:       startPihole(t, image, network, prefix+"-primary"),
		r:       startPihole(t, image, network, prefix+"-replica"),
		ro:      startPihole(t, image, network, prefix+"-pinned", "FTLCONF_dns_hosts="+pinnedHost),
	}
	seedPrimary(t, e.p)
	seedReplica(t, e.r)
	for _, sc := range []struct {
		name string
		run  func(*testing.T, *env)
	}{
		{"converges_without_restart", convergesWithoutRestart},
		{"second_run_writes_nothing", secondRunWritesNothing},
		{"binary_one_shot", binaryOneShot},
		{"container_serve", containerServe},
		{"cname_restart_mode", cnameRestartMode},
		{"cname_defer_mode", cnameDeferMode},
		{"gravity_on_change", gravityOnChange},
		{"no_leaked_sessions", noLeakedSessions},
		{"empty_primary_guard", emptyPrimaryGuard},
	} {
		if !t.Run(sc.name, func(t *testing.T) { sc.run(t, e) }) {
			t.Fatalf("%s failed; the scenarios after it build on its state, so they are not run", sc.name)
		}
	}
}

func seedPrimary(t *testing.T, p container) {
	withSession(t, p, func(cl *pihole.Client) {
		addGroups(t, cl, "kids", "iot")
		ids := groupIDs(t, cl)
		addDomains(t, cl,
			pihole.DomainInput{Domain: "example.com", Type: pihole.ListAllow, Kind: pihole.MatchExact, Enabled: true, Groups: []int{ids["kids"]}},
			pihole.DomainInput{Domain: "ads.example", Type: pihole.ListDeny, Kind: pihole.MatchExact, Comment: "seeded disabled"},
			pihole.DomainInput{Domain: `(\.|^)good\.lan$`, Type: pihole.ListAllow, Kind: pihole.MatchRegex, Enabled: true},
			pihole.DomainInput{Domain: `(\.|^)ads/x\.com$`, Type: pihole.ListDeny, Kind: pihole.MatchRegex, Enabled: true, Groups: []int{ids["iot"]}},
		)
		addAdLists(t, cl,
			pihole.AdListInput{Address: blockList, Type: pihole.AdListBlock, Comment: "kids blocklist", Groups: []int{ids["kids"]}, Enabled: true},
			pihole.AdListInput{Address: "https://lists.example/allow.txt?raw=1", Type: pihole.AdListAllow, Comment: "seeded disabled"},
		)
		addClients(t, cl,
			pihole.ClientInput{Client: "10.0.0.50", Comment: "kids tablet", Groups: []int{ids["kids"]}},
			pihole.ClientInput{Client: "10.0.1.0/24", Comment: "iot subnet", Groups: []int{ids["iot"]}},
			pihole.ClientInput{Client: "AA:BB:CC:DD:EE:01", Comment: macComment, Groups: []int{ids["kids"]}},
		)
		addConfig(t, cl, pihole.PathDNSHosts, "10.0.0.5 nas.lan", "10.0.0.6 printer.lan")
		addConfig(t, cl, pihole.PathCNAMERecords, "files.lan,nas.lan")
	})
}

// seedReplica gives R what a sync must fix (changed comments, a stale domain, adlist, client and
// host, and a replica-only group only that adlist uses), P's MAC client in lower case with another
// comment, whose spelling a sync must leave alone, and P's CNAME, so that the first run has no
// CNAME change.
func seedReplica(t *testing.T, r container) {
	withSession(t, r, func(cl *pihole.Client) {
		addGroups(t, cl, "legacy", "kids")
		ids := groupIDs(t, cl)
		addDomains(t, cl,
			pihole.DomainInput{Domain: "example.com", Type: pihole.ListAllow, Kind: pihole.MatchExact, Comment: "replica copy", Enabled: true},
			pihole.DomainInput{Domain: "stale.example", Type: pihole.ListDeny, Kind: pihole.MatchExact, Enabled: true},
		)
		addAdLists(t, cl,
			pihole.AdListInput{Address: blockList, Type: pihole.AdListBlock, Comment: "replica copy", Groups: []int{ids["kids"]}, Enabled: true},
			pihole.AdListInput{Address: legacyList, Type: pihole.AdListBlock, Comment: "replica-only adlist", Groups: []int{ids["legacy"]}, Enabled: true},
		)
		addClients(t, cl,
			pihole.ClientInput{Client: replicaMAC, Comment: "replica copy", Groups: []int{ids["kids"]}},
			pihole.ClientInput{Client: "10.0.0.99", Comment: "replica-only client"},
		)
		addConfig(t, cl, pihole.PathDNSHosts, "10.0.0.99 old.lan")
		addConfig(t, cl, pihole.PathCNAMERecords, "files.lan,nas.lan")
	})
}

// outcome is one Doppler run and what it is judged against.
type outcome struct {
	rep     syncer.Report // zero for a binary run
	logs    string
	started time.Time
	before  map[string]ftlState // by container name, read just before the run
}

func (e *env) marks(t *testing.T) map[string]ftlState {
	t.Helper()
	m := map[string]ftlState{}
	for _, c := range e.all() {
		m[c.Name] = ftlNow(t, c)
	}
	return m
}

func instance(c container) config.Instance {
	return config.Instance{URL: c.URL, Password: config.Secret(c.Password)}
}

// testLog sends every log line to t.Log and keeps a copy for assertions.
type testLog struct {
	t   *testing.T
	mu  sync.Mutex
	buf strings.Builder
}

func (l *testLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf.Write(p)
	l.t.Log(strings.TrimSuffix(string(p), "\n"))
	return len(p), nil
}

func (l *testLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// syncOnce runs Doppler in process, wired exactly like `doppler run`, with debug logs going to
// t.Log, and then settles every container. mutate adjusts the default configuration.
func (e *env) syncOnce(t *testing.T, mutate func(*config.Config)) outcome {
	t.Helper()
	return e.syncWithin(t, 0, mutate)
}

// syncWithin is syncOnce with the run bounded by budget; 0 leaves it bounded by the test alone. A
// run that overruns its budget fails the test with the replicas' errors, which name the call that
// was cut short.
func (e *env) syncWithin(t *testing.T, budget time.Duration, mutate func(*config.Config)) outcome {
	t.Helper()
	cfg := config.Default()
	cfg.Primary = instance(e.p)
	cfg.Replicas = []config.Instance{instance(e.r), instance(e.ro)}
	if mutate != nil {
		mutate(&cfg)
	}
	must(t, cfg.Validate())
	logs := &testLog{t: t}
	log := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	factory := func(inst config.Instance) (syncer.Client, error) {
		return pihole.New(pihole.Options{
			BaseURL:       inst.URL,
			Password:      inst.Password.Reveal(),
			Timeout:       cfg.HTTP.Timeout.Std(),
			Retries:       cfg.HTTP.Retries,
			TLSSkipVerify: cfg.HTTP.TLSSkipVerify,
			Logger:        log,
		})
	}
	before := e.marks(t)
	started := time.Now()
	ctx := t.Context()
	if budget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	rep := syncer.New(cfg, factory, log).Run(ctx)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		var errs []string
		for _, r := range rep.Replicas {
			errs = append(errs, r.Errors...)
		}
		t.Fatalf("the run overran its %v budget; replica errors: %q", budget, errs)
	}
	out := outcome{rep: rep, logs: logs.String(), started: started, before: before}
	var restarted []container
	for _, c := range []container{e.r, e.ro} {
		if replica(t, rep, c).Restarted {
			restarted = append(restarted, c)
		}
	}
	e.settle(t, out, restarted...)
	return out
}

// syncBinary runs the built binary once as `doppler run --config <file>`, with the passwords in
// files that end in a newline as Kubernetes Secrets often do, and then settles every container.
func (e *env) syncBinary(t *testing.T) outcome {
	t.Helper()
	dir := t.TempDir()
	pwFile := func(c container) string {
		path := filepath.Join(dir, c.Name+".password")
		must(t, os.WriteFile(path, []byte(c.Password+"\n"), 0o600))
		return path
	}
	yaml := fmt.Sprintf("primary:\n  url: %q\n  passwordFile: %q\nreplicas:\n"+
		"  - url: %q\n    passwordFile: %q\n  - url: %q\n    passwordFile: %q\nlog:\n  level: debug\n",
		e.p.URL, pwFile(e.p), e.r.URL, pwFile(e.r), e.ro.URL, pwFile(e.ro))
	path := filepath.Join(dir, "doppler.yaml")
	must(t, os.WriteFile(path, []byte(yaml), 0o600))
	before := e.marks(t)
	started := time.Now()
	cmd := exec.CommandContext(t.Context(), dopplerBin, "run", "--config", path)
	// No inherited DOPPLER_* variables: the file is the whole configuration.
	cmd.Env = []string{}
	output, err := cmd.CombinedOutput()
	t.Logf("doppler run output:\n%s", output)
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		t.Errorf("doppler run exited %d, want 0", exit.ExitCode())
	case err != nil:
		t.Fatalf("doppler run: %v", err)
	}
	out := outcome{logs: string(output), started: started, before: before}
	e.settle(t, out)
	return out
}

// settle waits out what a run set in motion before anything is asserted or seeded. FTL answers a
// restart=true write before restarting, so it first gives a restart time to begin, then waits
// for each replica the run says restarted to log a new start, then for every container to answer
// logins and DNS. It also fails the test if the run could not log out somewhere.
func (e *env) settle(t *testing.T, out outcome, restarted ...container) {
	t.Helper()
	time.Sleep(restartGrace)
	for _, c := range restarted {
		eventually(t, readyTimeout, "FTL restart logged on "+c.Name, func() (bool, string) {
			n := restartMarkers(t, c)
			return n > out.before[c.Name].markers, fmt.Sprintf("%d start markers", n)
		})
	}
	for _, c := range e.all() {
		waitReady(t, c, readyTimeout)
	}
	for line := range strings.Lines(out.logs) {
		if strings.Contains(line, "level=WARN") && strings.Contains(line, "logout") {
			t.Errorf("the run could not log out: %s", line)
		}
	}
}

// replica is c's part of the report.
func replica(t *testing.T, rep syncer.Report, c container) syncer.ReplicaReport {
	t.Helper()
	for _, r := range rep.Replicas {
		if r.URL == c.URL {
			return r
		}
	}
	t.Fatalf("no report for %s (%s)", c.Name, c.URL)
	return syncer.ReplicaReport{}
}

// requireOK stops the scenario if the run failed anywhere.
func requireOK(t *testing.T, rep syncer.Report) {
	t.Helper()
	if rep.PrimaryError != "" {
		t.Fatalf("primary error: %s", rep.PrimaryError)
	}
	for _, r := range rep.Replicas {
		if len(r.Errors) > 0 {
			t.Fatalf("errors on %s: %q", r.URL, r.Errors)
		}
	}
	if rep.Failed {
		t.Fatal("report is Failed without an error")
	}
}

// noRestarts checks, by both signals, that FTL did not restart anywhere during the run.
func (e *env) noRestarts(t *testing.T, out outcome, cs ...container) {
	t.Helper()
	for _, c := range cs {
		if n := restarts(t, c, out.before[c.Name], out.started); n != 0 {
			t.Errorf("FTL on %s restarted %d time(s), want 0", c.Name, n)
		}
	}
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %+v\nwant %+v", what, got, want)
	}
}

func digUntil(t *testing.T, c container, name, qtype, want string) {
	t.Helper()
	eventually(t, 15*time.Second, fmt.Sprintf("dig %s %s on %s = %q", name, qtype, c.Name, want), func() (bool, string) {
		got := dig(t, c, name, qtype)
		return got == want, fmt.Sprintf("%q", got)
	})
}

// warnedSkip reports whether the run logged a WARN that kind was skipped on c.
func warnedSkip(logs string, c container, kind syncer.Kind) bool {
	for line := range strings.Lines(logs) {
		if strings.Contains(line, "level=WARN") && strings.Contains(line, `msg="kind skipped"`) &&
			strings.Contains(line, "replica="+c.URL+" ") && strings.Contains(line, "kind="+string(kind)+" ") {
			return true
		}
	}
	return false
}

func convergesWithoutRestart(t *testing.T, e *env) {
	out := e.syncOnce(t, nil)
	requireOK(t, out.rep)
	r, ro := replica(t, out.rep, e.r), replica(t, out.rep, e.ro)

	// Every kind syncs and prune is on, so the replica-only adlist goes, and with it the group
	// legacy, which nothing on R uses any more.
	want := snapshotOf(t, e.p)
	equal(t, "R after the run", snapshotOf(t, e.r), want)
	if len(r.Kept) != 0 {
		t.Errorf("R kept groups %+v, want none", r.Kept)
	}
	equal(t, "R write counts", r.Counts, map[syncer.Kind]syncer.Counts{
		syncer.KindGroups:  {Added: 1, Deleted: 1},
		syncer.KindDomains: {Added: 3, Updated: 1, Deleted: 1},
		syncer.KindHosts:   {Added: 2, Deleted: 1},
		syncer.KindAdLists: {Added: 1, Updated: 1, Deleted: 1},
		syncer.KindClients: {Added: 2, Updated: 1, Deleted: 1},
	})
	// The one client update is the MAC's comment, sent to R's own spelling: R still has exactly
	// one row for the MAC, spelled as seeded, now with P's comment.
	if rows := clientRows(t, e.r, replicaMAC); len(rows) != 1 || rows[0].Client != replicaMAC || rows[0].Comment != macComment {
		t.Errorf("R rows for %s = %+v, want exactly one, spelled %s, with comment %q", replicaMAC, rows, replicaMAC, macComment)
	}
	// gravity defaults to never: the adlist changes wait for the replica's next gravity run.
	if r.GravityRan || ro.GravityRan {
		t.Errorf("GravityRan R=%v RO=%v under gravity: never, want false", r.GravityRan, ro.GravityRan)
	}
	if !slices.ContainsFunc(r.Warnings, func(w string) bool { return strings.Contains(w, "next gravity run") }) {
		t.Errorf("R warnings = %q, want one about the next gravity run", r.Warnings)
	}
	e.noRestarts(t, out, e.p, e.r)
	digUntil(t, e.r, "nas.lan", "A", "10.0.0.5")

	// RO cannot take dns.hosts: a warning, no error, its pinned entry untouched. Everything else
	// syncs, and the CNAME it lacked is the one change that restarts its FTL, exactly once.
	if !strings.HasPrefix(ro.Skipped[syncer.KindHosts], "env-pinned") {
		t.Errorf("RO skipped = %v, want dnsHosts env-pinned", ro.Skipped)
	}
	if !warnedSkip(out.logs, e.ro, syncer.KindHosts) {
		t.Error("no WARN log line for the dnsHosts skip on RO")
	}
	gotRO := snapshotOf(t, e.ro)
	equal(t, "RO dns.hosts", gotRO.Hosts, []string{pinnedHost})
	gotRO.Hosts = want.Hosts
	equal(t, "RO after the run (dns.hosts aside)", gotRO, want)
	if n := restarts(t, e.ro, out.before[e.ro.Name], out.started); n != 1 || !ro.Restarted {
		t.Errorf("RO: %d FTL restart(s), report Restarted=%v; want exactly 1 for its one CNAME change", n, ro.Restarted)
	}
}

func secondRunWritesNothing(t *testing.T, e *env) {
	out := e.syncOnce(t, nil)
	requireOK(t, out.rep)
	if n := out.rep.Writes(); n != 0 {
		t.Errorf("second run made %d writes, want 0: %+v", n, out.rep.Replicas)
	}
	for _, r := range out.rep.Replicas {
		if r.Restarted {
			t.Errorf("%s reports a restart on a no-op run", r.URL)
		}
	}
	e.noRestarts(t, out, e.all()...)
}

func binaryOneShot(t *testing.T, e *env) {
	// A change for the binary to sync, so that its exit code proves more than a clean login.
	withSession(t, e.p, func(cl *pihole.Client) {
		addDomains(t, cl, pihole.DomainInput{
			Domain: "binary.example", Type: pihole.ListDeny, Kind: pihole.MatchExact, Comment: "added for the binary run", Enabled: true,
		})
	})
	out := e.syncBinary(t)
	e.noRestarts(t, out, e.all()...)

	check := e.syncOnce(t, nil)
	requireOK(t, check.rep)
	if n := check.rep.Writes(); n != 0 {
		t.Errorf("the run after the binary made %d writes, want 0: %+v", n, check.rep.Replicas)
	}
	e.noRestarts(t, check, e.all()...)
	const key = "deny/exact binary.example"
	for _, c := range []container{e.r, e.ro} {
		if _, ok := snapshotOf(t, c).Domains[key]; !ok {
			t.Errorf("%s lacks %s after the binary run", c.Name, key)
		}
	}
}

func cnameRestartMode(t *testing.T, e *env) {
	seedConfig(t, e.p, pihole.PathCNAMERecords, "media.lan,nas.lan", "print.lan,printer.lan")
	out := e.syncOnce(t, nil)
	requireOK(t, out.rep)
	for _, c := range []container{e.r, e.ro} {
		r := replica(t, out.rep, c)
		equal(t, c.Name+" write counts", r.Counts, map[syncer.Kind]syncer.Counts{syncer.KindCNAMEs: {Added: 2}})
		if n := restarts(t, c, out.before[c.Name], out.started); n != 1 || !r.Restarted {
			t.Errorf("%s: %d FTL restart(s), report Restarted=%v; want exactly 1 for two CNAME writes", c.Name, n, r.Restarted)
		}
	}
	e.noRestarts(t, out, e.p)
	digUntil(t, e.r, "media.lan", "CNAME", "nas.lan.")
	digUntil(t, e.r, "print.lan", "CNAME", "printer.lan.")
}

func cnameDeferMode(t *testing.T, e *env) {
	seedConfig(t, e.p, pihole.PathCNAMERecords, "docs.lan,nas.lan")
	out := e.syncOnce(t, func(c *config.Config) { c.Sync.CNAMEs.OnChange = config.OnChangeDefer })
	requireOK(t, out.rep)
	r := replica(t, out.rep, e.r)
	if !slices.ContainsFunc(r.Warnings, func(w string) bool { return strings.Contains(w, "pending FTL restart") }) {
		t.Errorf("R warnings = %q, want one about a pending FTL restart", r.Warnings)
	}
	if r.Restarted {
		t.Error("R reports a restart in defer mode")
	}
	e.noRestarts(t, out, e.all()...)
	if got := dig(t, e.r, "docs.lan", "CNAME"); got != "" {
		t.Errorf("docs.lan CNAME on R = %q before any restart, want no answer", got)
	}
	if got := snapshotOf(t, e.r).CNAMEs; !slices.Contains(got, "docs.lan,nas.lan") {
		t.Errorf("R CNAMEs = %q, want docs.lan,nas.lan saved", got)
	}
}

// gravityOnChange adds a blocklist that a file in every container backs, and syncs it with
// gravity: onChange. Each replica rebuilds gravity once, without an FTL restart, and blocks the
// list's domain; the primary, whose gravity Doppler never runs, does not. A run with no adlist
// change rebuilds nothing.
func gravityOnChange(t *testing.T, e *env) {
	for _, c := range e.all() {
		writeFile(t, c, gravityListPath, gravityDomain)
	}
	withSession(t, e.p, func(cl *pihole.Client) {
		addAdLists(t, cl, pihole.AdListInput{
			Address: "file://" + gravityListPath, Type: pihole.AdListBlock, Comment: "added for gravity",
			// An adlist with no groups applies to no client, so it names the Default group that
			// dig's client (127.0.0.1) falls into.
			Groups: []int{groupIDs(t, cl)["Default"]}, Enabled: true,
		})
	})

	out := e.syncGravity(t)
	requireOK(t, out.rep)
	for _, c := range []container{e.r, e.ro} {
		r := replica(t, out.rep, c)
		equal(t, c.Name+" write counts", r.Counts, map[syncer.Kind]syncer.Counts{syncer.KindAdLists: {Added: 1}})
		if !r.GravityRan {
			t.Errorf("%s did not run gravity after its adlist change", c.Name)
		}
	}
	e.noRestarts(t, out, e.all()...)
	for _, c := range []container{e.r, e.ro} {
		eventually(t, blockedTimeout, fmt.Sprintf("dig %s A on %s = %s", gravityDomain, c.Name, blockedAnswer), func() (bool, string) {
			got := dig(t, c, gravityDomain, "A")
			return got == blockedAnswer, fmt.Sprintf("%q", got)
		})
	}
	if got := dig(t, e.p, gravityDomain, "A"); got == blockedAnswer {
		t.Errorf("P blocks %s, but Doppler never runs gravity on the primary", gravityDomain)
	}

	again := e.syncGravity(t)
	requireOK(t, again.rep)
	if n := again.rep.Writes(); n != 0 {
		t.Errorf("the run after gravity made %d writes, want 0: %+v", n, again.rep.Replicas)
	}
	for _, r := range again.rep.Replicas {
		if r.GravityRan {
			t.Errorf("%s ran gravity with no adlist change", r.URL)
		}
	}
	e.noRestarts(t, again, e.all()...)
}

// syncGravity syncs with gravity: onChange within gravityBudget. A gravity run that stalls is cut
// short at the budget and fails the scenario with a "gravity on <replica>" error, so that cleanup
// still removes the containers.
func (e *env) syncGravity(t *testing.T) outcome {
	t.Helper()
	return e.syncWithin(t, gravityBudget, func(c *config.Config) { c.Sync.AdLists.Gravity = config.GravityOnChange })
}

func noLeakedSessions(t *testing.T, e *env) {
	for _, c := range e.all() {
		if n := sessions(t, c); n != 1 {
			t.Errorf("%s holds %d API sessions, want 1 (the one counting them)", c.Name, n)
		}
	}
}

func emptyPrimaryGuard(t *testing.T, e *env) {
	hosts := snapshotOf(t, e.r).Hosts
	withSession(t, e.p, func(cl *pihole.Client) {
		arr, err := cl.ConfigArray(t.Context(), pihole.PathDNSHosts)
		must(t, err)
		for _, h := range arr.Values {
			must(t, cl.DeleteConfigItem(t.Context(), pihole.PathDNSHosts, h, false))
		}
	})

	out := e.syncOnce(t, nil)
	r := replica(t, out.rep, e.r)
	if !out.rep.Failed || !slices.ContainsFunc(r.Errors, func(s string) bool { return strings.Contains(s, "allowEmptyPrimary") }) {
		t.Errorf("guarded run: Failed=%v, R errors %q; want a failure naming allowEmptyPrimary", out.rep.Failed, r.Errors)
	}
	if ro := replica(t, out.rep, e.ro); len(ro.Errors) > 0 {
		t.Errorf("RO errors %q; its dns.hosts is pinned, so the guard has nothing to guard there", ro.Errors)
	}
	equal(t, "R dns.hosts after the guarded run", snapshotOf(t, e.r).Hosts, hosts)
	e.noRestarts(t, out, e.all()...)

	out = e.syncOnce(t, func(c *config.Config) { c.Prune.AllowEmptyPrimary = true })
	requireOK(t, out.rep)
	equal(t, "R dns.hosts with allowEmptyPrimary", snapshotOf(t, e.r).Hosts, []string{})
	equal(t, "RO dns.hosts with allowEmptyPrimary", snapshotOf(t, e.ro).Hosts, []string{pinnedHost})
	e.noRestarts(t, out, e.all()...)
}
