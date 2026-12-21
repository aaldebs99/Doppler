package syncer_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/pihole"
	"github.com/aaldebs99/doppler/internal/syncer"
)

const (
	primaryURL = "http://primary.test"
	replicaURL = "http://replica.test"
	// canary is every instance's password; no log line or report may contain it.
	canary = "hunter2-must-never-show"
	// firstNewID is the ID a fake gives the first group or domain created on it, far from any
	// seeded ID so that a primary ID leaking into a replica write is visible.
	firstNewID = 100
	// longUptime is a fake's FTL uptime unless a test sets another: FTL started long before any
	// test clock's pending restart.
	longUptime = 24 * time.Hour
)

var (
	errBoom = errors.New("boom")
	// errDown is what a fake answers while FTL is restarting.
	errDown      = errors.New("connection refused")
	errForbidden = &pihole.APIError{Method: http.MethodPut, Path: "/api/config", Status: http.StatusForbidden}
	errEnvPinned = &pihole.APIError{
		Method: http.MethodPut, Path: "/api/config", Status: http.StatusBadRequest,
		Message: "Config items set via environment variables cannot be changed via the API",
	}
)

// writeMethods are the client methods that change a Pi-hole.
var writeMethods = map[string]bool{
	"AddGroup": true, "UpdateGroup": true, "DeleteGroup": true,
	"AddDomain": true, "UpdateDomain": true, "DeleteDomain": true,
	"AddAdList": true, "UpdateAdList": true, "DeleteAdList": true,
	"AddClient": true, "UpdateClient": true, "DeleteClient": true,
	"AddConfigItem": true, "DeleteConfigItem": true, "RestartDNS": true, "RunGravity": true,
}

// call is one recorded client call.
type call struct {
	method string
	item   string
	// restart is the ?restart= flag of a config write, "" for every other call.
	restart string
}

// key names the call for fault injection: the method, then the item if there is one.
func (c call) key() string { return strings.TrimSpace(c.method + " " + c.item) }

func (c call) String() string {
	if c.restart == "" {
		return c.key()
	}
	return c.key() + " restart=" + c.restart
}

// fault is an injected failure. applied says the server made the change before failing, as when
// FTL saved an item but the answer never arrived.
type fault struct {
	err     error
	applied bool
}

// fake is an in-memory Pi-hole that records every call and fails the ones it is told to.
type fake struct {
	mu       sync.Mutex
	version  string
	uptime   time.Duration
	groups   []pihole.Group
	domains  []pihole.Domain
	config   map[pihole.ConfigPath]*pihole.ConfigArray
	readOnly bool
	adLists  []pihole.AdList
	clients  []pihole.ClientEntry
	nextID   int

	calls  []call
	faults map[string]fault
	// hook runs after each call is recorded, outside the lock.
	hook func(call)
	// logoutCtxErrs holds ctx.Err() as each Logout saw it.
	logoutCtxErrs []error

	// lag is how many FTLUptime reads after each restart request the old FTL still answers, with
	// its old uptime, before it goes down: FTL answers the request first and restarts after.
	lag int
	// stale counts the reads the old FTL still answers since the last restart request.
	stale int
	// staleUptime is the uptime the old FTL answers with.
	staleUptime time.Duration
	// downPolls is how many FTLUptime reads then fail with errDown, before FTL answers again.
	downPolls int
	// down counts the FTLUptime reads still to fail since the last restart.
	down int
	// restarts counts FTL restarts: successful restart=true writes and restartdns calls.
	restarts int
	// window, when set, hears when FTL goes down for a restart and when it first answers again.
	window *overlap
	// restarting is set from a restart until FTL first answers again.
	restarting bool

	// gravityWindow, when set, hears when each gravity run starts and ends.
	gravityWindow *overlap
	// gravityHold is how long a gravity run takes.
	gravityHold time.Duration
}

// overlap tracks, across fakes, how many replicas are inside one window at once (between an FTL
// restart and their API answering again, or in a gravity run), and the most that ever were.
type overlap struct {
	mu       sync.Mutex
	in, most int
}

func (w *overlap) enter() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.in++
	w.most = max(w.most, w.in)
}

func (w *overlap) leave() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.in--
}

func (w *overlap) peak() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.most
}

// restart is FTL restarting after a request that succeeded: the old FTL answers lag more uptime
// reads, then the API is down for downPolls reads, then the new FTL answers with an uptime that
// starts again from zero. A request that failed (applied or not) never restarts FTL, so a test can
// have a CNAME saved and not live.
func (f *fake) restart() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.staleUptime, f.uptime = f.uptime, 0
	f.stale = f.lag
	f.down = f.downPolls
	f.restarts++
	if f.window != nil && !f.restarting {
		f.restarting = true
		f.window.enter()
	}
}

// setRestartShape sets, for each later restart, how many uptime reads the old FTL still answers
// and how many then fail before the new FTL answers.
func (f *fake) setRestartShape(lag, down int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lag, f.downPolls = lag, down
}

func (f *fake) restartCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.restarts
}

// newFake seeds a v6.9 fake with a copy of s.
func newFake(s syncer.Snapshot) *fake {
	f := &fake{
		version: "v6.9", uptime: longUptime, groups: slices.Clone(s.Groups), readOnly: s.ReadOnly,
		config: map[pihole.ConfigPath]*pihole.ConfigArray{
			pihole.PathDNSHosts:     {Values: slices.Clone(s.Hosts.Values), EnvVar: s.Hosts.EnvVar},
			pihole.PathCNAMERecords: {Values: slices.Clone(s.CNAMEs.Values), EnvVar: s.CNAMEs.EnvVar},
		},
		faults: map[string]fault{}, nextID: firstNewID,
	}
	for _, d := range s.Domains {
		d.Groups = slices.Clone(d.Groups)
		f.domains = append(f.domains, d)
	}
	f.adLists = cloneAdLists(s.AdLists)
	f.clients = cloneClients(s.Clients)
	return f
}

func cloneAdLists(lists []pihole.AdList) []pihole.AdList {
	out := make([]pihole.AdList, 0, len(lists))
	for _, l := range lists {
		l.Groups = slices.Clone(l.Groups)
		out = append(out, l)
	}
	return out
}

func cloneClients(clients []pihole.ClientEntry) []pihole.ClientEntry {
	out := make([]pihole.ClientEntry, 0, len(clients))
	for _, c := range clients {
		c.Groups = slices.Clone(c.Groups)
		out = append(out, c)
	}
	return out
}

// fail makes every call with this key fail with err and change nothing.
func (f *fake) fail(key string, err error) { f.setFault(key, fault{err: err}) }

// failApplied makes every call with this key change the state and then fail with err.
func (f *fake) failApplied(key string, err error) { f.setFault(key, fault{err: err, applied: true}) }

func (f *fake) setFault(key string, ft fault) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults[key] = ft
}

func (f *fake) clearFault(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.faults, key)
}

func (f *fake) setHook(h func(call)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hook = h
}

// log returns every call so far, in order.
func (f *fake) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.calls))
	for _, c := range f.calls {
		out = append(out, c.String())
	}
	return out
}

// writes returns the calls so far that change the Pi-hole, in order.
func (f *fake) writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if writeMethods[c.method] {
			out = append(out, c.String())
		}
	}
	return out
}

// count returns how many calls so far had this method.
func (f *fake) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.method == method {
			n++
		}
	}
	return n
}

// reset forgets the recorded calls, keeping state and faults.
func (f *fake) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

// begin records c and says whether the call changes the state and what it fails with.
func (f *fake) begin(ctx context.Context, c call) (apply bool, err error) {
	f.mu.Lock()
	f.calls = append(f.calls, c)
	hook := f.hook
	ft, faulty := f.faults[c.key()]
	f.mu.Unlock()
	if hook != nil {
		hook(c)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !faulty {
		return true, nil
	}
	return ft.applied, ft.err
}

// read runs a read call: a fault fails it.
func (f *fake) read(ctx context.Context, c call) error {
	_, err := f.begin(ctx, c)
	return err
}

// write runs a mutating call; change applies it under the lock and returns the server's answer.
func (f *fake) write(ctx context.Context, c call, change func() error) error {
	apply, err := f.begin(ctx, c)
	if !apply {
		return err
	}
	f.mu.Lock()
	answer := change()
	f.mu.Unlock()
	if err != nil {
		return err
	}
	return answer
}

func apiError(status int, message string) error {
	return &pihole.APIError{Method: "FAKE", Path: "/fake", Status: status, Message: message}
}

func notFound() error { return apiError(http.StatusNotFound, "Not Found") }

func alreadyPresent() error { return apiError(http.StatusBadRequest, "Item already present") }

func (f *fake) newID() int {
	id := f.nextID
	f.nextID++
	return id
}

func (f *fake) Login(ctx context.Context) error { return f.read(ctx, call{method: "Login"}) }

func (f *fake) Logout(ctx context.Context) error {
	f.mu.Lock()
	f.logoutCtxErrs = append(f.logoutCtxErrs, ctx.Err())
	f.mu.Unlock()
	return f.read(ctx, call{method: "Logout"})
}

func (f *fake) Version(ctx context.Context) (pihole.Version, error) {
	if err := f.read(ctx, call{method: "Version"}); err != nil {
		return pihole.Version{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return pihole.ParseVersion(f.version)
}

func (f *fake) FTLUptime(ctx context.Context) (time.Duration, error) {
	if err := f.read(ctx, call{method: "FTLUptime"}); err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stale > 0 {
		f.stale--
		return f.staleUptime, nil
	}
	if f.down > 0 {
		f.down--
		return 0, errDown
	}
	if f.restarting {
		f.restarting = false
		f.window.leave()
	}
	return f.uptime, nil
}

func (f *fake) setUptime(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uptime = d
}

func (f *fake) Groups(ctx context.Context) ([]pihole.Group, error) {
	if err := f.read(ctx, call{method: "Groups"}); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.groups), nil
}

func (f *fake) groupIndex(name string) int {
	return slices.IndexFunc(f.groups, func(g pihole.Group) bool { return g.Name == name })
}

func (f *fake) AddGroup(ctx context.Context, g pihole.GroupInput) error {
	return f.write(ctx, call{method: "AddGroup", item: g.Name}, func() error {
		if f.groupIndex(g.Name) >= 0 {
			return alreadyPresent()
		}
		f.groups = append(f.groups, pihole.Group{ID: f.newID(), Name: g.Name, Comment: g.Comment, Enabled: g.Enabled})
		return nil
	})
}

func (f *fake) UpdateGroup(ctx context.Context, name string, g pihole.GroupInput) error {
	return f.write(ctx, call{method: "UpdateGroup", item: name}, func() error {
		i := f.groupIndex(name)
		if i < 0 {
			return notFound()
		}
		f.groups[i] = pihole.Group{ID: f.groups[i].ID, Name: g.Name, Comment: g.Comment, Enabled: g.Enabled}
		return nil
	})
}

func (f *fake) DeleteGroup(ctx context.Context, name string) error {
	return f.write(ctx, call{method: "DeleteGroup", item: name}, func() error {
		i := f.groupIndex(name)
		if i < 0 {
			return notFound()
		}
		f.groups = slices.Delete(f.groups, i, i+1)
		return nil
	})
}

func (f *fake) Domains(ctx context.Context) ([]pihole.Domain, error) {
	if err := f.read(ctx, call{method: "Domains"}); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]pihole.Domain, 0, len(f.domains))
	for _, d := range f.domains {
		d.Groups = slices.Clone(d.Groups)
		out = append(out, d)
	}
	return out, nil
}

func domainName(t pihole.ListType, k pihole.MatchKind, domain string) string {
	return fmt.Sprintf("%s/%s %s", t, k, domain)
}

func (f *fake) domainIndex(t pihole.ListType, k pihole.MatchKind, domain string) int {
	return slices.IndexFunc(f.domains, func(d pihole.Domain) bool {
		return d.Type == t && d.Kind == k && d.Domain == domain
	})
}

func (f *fake) AddDomain(ctx context.Context, d pihole.DomainInput) error {
	return f.write(ctx, call{method: "AddDomain", item: domainName(d.Type, d.Kind, d.Domain)}, func() error {
		if f.domainIndex(d.Type, d.Kind, d.Domain) >= 0 {
			return alreadyPresent()
		}
		f.domains = append(f.domains, pihole.Domain{
			ID: f.newID(), Domain: d.Domain, Type: d.Type, Kind: d.Kind,
			Comment: d.Comment, Groups: slices.Clone(d.Groups), Enabled: d.Enabled,
		})
		return nil
	})
}

func (f *fake) UpdateDomain(ctx context.Context, d pihole.DomainInput) error {
	return f.write(ctx, call{method: "UpdateDomain", item: domainName(d.Type, d.Kind, d.Domain)}, func() error {
		i := f.domainIndex(d.Type, d.Kind, d.Domain)
		if i < 0 {
			return notFound()
		}
		f.domains[i].Comment, f.domains[i].Groups, f.domains[i].Enabled = d.Comment, slices.Clone(d.Groups), d.Enabled
		return nil
	})
}

func (f *fake) DeleteDomain(ctx context.Context, t pihole.ListType, k pihole.MatchKind, domain string) error {
	return f.write(ctx, call{method: "DeleteDomain", item: domainName(t, k, domain)}, func() error {
		i := f.domainIndex(t, k, domain)
		if i < 0 {
			return notFound()
		}
		f.domains = slices.Delete(f.domains, i, i+1)
		return nil
	})
}

func (f *fake) ConfigArray(ctx context.Context, p pihole.ConfigPath) (pihole.ConfigArray, error) {
	if err := f.read(ctx, call{method: "ConfigArray", item: string(p)}); err != nil {
		return pihole.ConfigArray{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.config[p]
	return pihole.ConfigArray{Values: slices.Clone(a.Values), EnvVar: a.EnvVar}, nil
}

func (f *fake) ConfigReadOnly(ctx context.Context) (bool, error) {
	if err := f.read(ctx, call{method: "ConfigReadOnly"}); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.readOnly, nil
}

func configCall(method string, p pihole.ConfigPath, item string, restart bool) call {
	return call{method: method, item: string(p) + " " + item, restart: strconv.FormatBool(restart)}
}

func (f *fake) AddConfigItem(ctx context.Context, p pihole.ConfigPath, item string, restart bool) error {
	err := f.write(ctx, configCall("AddConfigItem", p, item, restart), func() error {
		a := f.config[p]
		if slices.Contains(a.Values, item) {
			return alreadyPresent()
		}
		a.Values = append(a.Values, item)
		return nil
	})
	if err == nil && restart {
		f.restart()
	}
	return err
}

func (f *fake) DeleteConfigItem(ctx context.Context, p pihole.ConfigPath, item string, restart bool) error {
	err := f.write(ctx, configCall("DeleteConfigItem", p, item, restart), func() error {
		a := f.config[p]
		i := slices.Index(a.Values, item)
		if i < 0 {
			return notFound()
		}
		a.Values = slices.Delete(a.Values, i, i+1)
		return nil
	})
	if err == nil && restart {
		f.restart()
	}
	return err
}

func (f *fake) AdLists(ctx context.Context) ([]pihole.AdList, error) {
	if err := f.read(ctx, call{method: "AdLists"}); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return cloneAdLists(f.adLists), nil
}

func adListName(t pihole.AdListType, address string) string { return string(t) + " " + address }

// adListIndex finds an adlist by type and exact address, as Pi-hole's UNIQUE(address, type) does.
func (f *fake) adListIndex(t pihole.AdListType, address string) int {
	return slices.IndexFunc(f.adLists, func(l pihole.AdList) bool { return l.Type == t && l.Address == address })
}

func (f *fake) AddAdList(ctx context.Context, a pihole.AdListInput) error {
	return f.write(ctx, call{method: "AddAdList", item: adListName(a.Type, a.Address)}, func() error {
		if f.adListIndex(a.Type, a.Address) >= 0 {
			return alreadyPresent()
		}
		f.adLists = append(f.adLists, pihole.AdList{
			Address: a.Address, Type: a.Type, Comment: a.Comment, Groups: slices.Clone(a.Groups), Enabled: a.Enabled,
		})
		return nil
	})
}

func (f *fake) UpdateAdList(ctx context.Context, a pihole.AdListInput) error {
	return f.write(ctx, call{method: "UpdateAdList", item: adListName(a.Type, a.Address)}, func() error {
		i := f.adListIndex(a.Type, a.Address)
		if i < 0 {
			return notFound()
		}
		f.adLists[i].Comment, f.adLists[i].Groups, f.adLists[i].Enabled = a.Comment, slices.Clone(a.Groups), a.Enabled
		return nil
	})
}

func (f *fake) DeleteAdList(ctx context.Context, t pihole.AdListType, address string) error {
	return f.write(ctx, call{method: "DeleteAdList", item: adListName(t, address)}, func() error {
		i := f.adListIndex(t, address)
		if i < 0 {
			return notFound()
		}
		f.adLists = slices.Delete(f.adLists, i, i+1)
		return nil
	})
}

func (f *fake) Clients(ctx context.Context) ([]pihole.ClientEntry, error) {
	if err := f.read(ctx, call{method: "Clients"}); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return cloneClients(f.clients), nil
}

// clientIndex finds a client by its exact identifier: Pi-hole stores it as given.
func (f *fake) clientIndex(client string) int {
	return slices.IndexFunc(f.clients, func(c pihole.ClientEntry) bool { return c.Client == client })
}

func (f *fake) AddClient(ctx context.Context, c pihole.ClientInput) error {
	return f.write(ctx, call{method: "AddClient", item: c.Client}, func() error {
		if f.clientIndex(c.Client) >= 0 {
			return alreadyPresent()
		}
		f.clients = append(f.clients, pihole.ClientEntry{Client: c.Client, Comment: c.Comment, Groups: slices.Clone(c.Groups)})
		return nil
	})
}

func (f *fake) UpdateClient(ctx context.Context, c pihole.ClientInput) error {
	return f.write(ctx, call{method: "UpdateClient", item: c.Client}, func() error {
		i := f.clientIndex(c.Client)
		if i < 0 {
			return notFound()
		}
		f.clients[i].Comment, f.clients[i].Groups = c.Comment, slices.Clone(c.Groups)
		return nil
	})
}

func (f *fake) DeleteClient(ctx context.Context, client string) error {
	return f.write(ctx, call{method: "DeleteClient", item: client}, func() error {
		i := f.clientIndex(client)
		if i < 0 {
			return notFound()
		}
		f.clients = slices.Delete(f.clients, i, i+1)
		return nil
	})
}

func (f *fake) RestartDNS(ctx context.Context) error {
	err := f.write(ctx, call{method: "RestartDNS"}, func() error { return nil })
	if err == nil {
		f.restart()
	}
	return err
}

// RunGravity takes gravityHold and answers as its fault says. A gravity run never restarts FTL.
func (f *fake) RunGravity(ctx context.Context) error {
	f.mu.Lock()
	w, hold := f.gravityWindow, f.gravityHold
	f.mu.Unlock()
	if w != nil {
		w.enter()
		defer w.leave()
	}
	err := f.write(ctx, call{method: "RunGravity"}, func() error { return nil })
	time.Sleep(hold)
	return err
}

// fleet hands out the fakes by URL and records every instance the Syncer asked for.
type fleet struct {
	mu      sync.Mutex
	fakes   map[string]*fake
	created []string
}

func newFleet(fakes map[string]*fake) *fleet { return &fleet{fakes: fakes} }

func (fl *fleet) factory(inst config.Instance) (syncer.Client, error) {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	fl.created = append(fl.created, inst.URL)
	f, ok := fl.fakes[inst.URL]
	if !ok {
		return nil, fmt.Errorf("no fake for %s", inst.URL)
	}
	return f, nil
}

func (fl *fleet) createdURLs() []string {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	return slices.Clone(fl.created)
}

// testConfig is the default configuration (every kind, prune on, CNAME restart) over the primary
// and the given replicas, all with the same password.
func testConfig(replicas ...string) config.Config {
	c := config.Default()
	c.Primary = config.Instance{URL: primaryURL, Password: canary}
	for _, u := range replicas {
		c.Replicas = append(c.Replicas, config.Instance{URL: u, Password: canary})
	}
	return c
}

// newSyncer builds a Syncer over the fleet that logs everything into the returned buffer. The text
// handler serialises its writes, so the buffer is safe to read once Run has returned.
func newSyncer(c config.Config, fl *fleet) (*syncer.Syncer, *bytes.Buffer) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return syncer.New(c, fl.factory, log), &buf
}

// runCtx runs a fresh Syncer once and fails the test if any log line holds the password.
func runCtx(ctx context.Context, t *testing.T, c config.Config, fl *fleet) (syncer.Report, string) {
	t.Helper()
	s, buf := newSyncer(c, fl)
	rep := s.Run(ctx)
	logs := buf.String()
	if strings.Contains(logs, canary) {
		t.Errorf("logs contain the password:\n%s", logs)
	}
	return rep, logs
}

func runOnce(t *testing.T, c config.Config, fl *fleet) (syncer.Report, string) {
	t.Helper()
	return runCtx(context.Background(), t, c, fl)
}

// pair is a fleet of one primary and one replica.
func pair(primary, replica syncer.Snapshot) (p, r *fake, fl *fleet) {
	p, r = newFake(primary), newFake(replica)
	return p, r, newFleet(map[string]*fake{primaryURL: p, replicaURL: r})
}

// only returns the report's single replica.
func only(t *testing.T, rep syncer.Report) syncer.ReplicaReport {
	t.Helper()
	if len(rep.Replicas) != 1 {
		t.Fatalf("replicas = %d, want 1 (primary error %q)", len(rep.Replicas), rep.PrimaryError)
	}
	return rep.Replicas[0]
}

func wantStrings(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got  %q\n want %q", what, got, want)
	}
}

// wantClean fails unless the run succeeded with no replica errors.
func wantClean(t *testing.T, rep syncer.Report) {
	t.Helper()
	if rep.Failed || rep.PrimaryError != "" {
		t.Errorf("Failed = %v, PrimaryError = %q, want a clean run", rep.Failed, rep.PrimaryError)
	}
	for _, r := range rep.Replicas {
		if len(r.Errors) > 0 {
			t.Errorf("%s errors = %q, want none", r.URL, r.Errors)
		}
	}
}

func wantCounts(t *testing.T, r syncer.ReplicaReport, want map[syncer.Kind]syncer.Counts) {
	t.Helper()
	if len(r.Counts) != len(want) {
		t.Errorf("counts = %+v, want %+v", r.Counts, want)
		return
	}
	for k, c := range want {
		if r.Counts[k] != c {
			t.Errorf("counts[%s] = %+v, want %+v", k, r.Counts[k], c)
		}
	}
}
