//go:build e2e

package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aaldebs99/doppler/internal/pihole"
	"github.com/aaldebs99/doppler/internal/syncer"
)

// client builds an API client for c, with cmd/doppler's default timeout and retries.
func client(t *testing.T, c container) *pihole.Client {
	t.Helper()
	cl, err := pihole.New(pihole.Options{BaseURL: c.URL, Password: c.Password, Timeout: 10 * time.Second, Retries: 3})
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

// withSession logs in to c, runs fn and always logs out again, so that the session count only
// ever sees what Doppler leaves behind.
func withSession(t *testing.T, c container, fn func(cl *pihole.Client)) {
	t.Helper()
	cl := client(t, c)
	if err := cl.Login(t.Context()); err != nil {
		t.Fatalf("harness login to %s: %v", c.Name, err)
	}
	defer func() {
		if err := cl.Logout(cleanupCtx(t)); err != nil {
			t.Errorf("harness logout from %s: %v", c.Name, err)
		}
	}()
	fn(cl)
}

// waitAPI waits until c accepts a login (POST /api/auth), and logs that session out again.
func waitAPI(t *testing.T, c container, timeout time.Duration) {
	t.Helper()
	eventually(t, timeout, "API login on "+c.Name, func() (bool, string) {
		cl := client(t, c)
		if err := cl.Login(t.Context()); err != nil {
			return false, err.Error()
		}
		if err := cl.Logout(t.Context()); err != nil {
			t.Errorf("harness logout from %s: %v", c.Name, err)
		}
		return true, ""
	})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// groupIDs maps the instance's group names to their IDs.
func groupIDs(t *testing.T, cl *pihole.Client) map[string]int {
	t.Helper()
	groups, err := cl.Groups(t.Context())
	must(t, err)
	ids := make(map[string]int, len(groups))
	for _, g := range groups {
		ids[g.Name] = g.ID
	}
	return ids
}

func addGroups(t *testing.T, cl *pihole.Client, names ...string) {
	t.Helper()
	for _, n := range names {
		must(t, cl.AddGroup(t.Context(), pihole.GroupInput{Name: n, Comment: "seeded " + n, Enabled: true}))
	}
}

func addDomains(t *testing.T, cl *pihole.Client, domains ...pihole.DomainInput) {
	t.Helper()
	for _, d := range domains {
		must(t, cl.AddDomain(t.Context(), d))
	}
}

func addAdLists(t *testing.T, cl *pihole.Client, lists ...pihole.AdListInput) {
	t.Helper()
	for _, a := range lists {
		must(t, cl.AddAdList(t.Context(), a))
	}
}

func addClients(t *testing.T, cl *pihole.Client, clients ...pihole.ClientInput) {
	t.Helper()
	for _, c := range clients {
		must(t, cl.AddClient(t.Context(), c))
	}
}

// addConfig adds config array items without restarting FTL.
func addConfig(t *testing.T, cl *pihole.Client, p pihole.ConfigPath, items ...string) {
	t.Helper()
	for _, item := range items {
		must(t, cl.AddConfigItem(t.Context(), p, item, false))
	}
}

// seedConfig adds config array items to c in a session of their own, without restarting FTL.
func seedConfig(t *testing.T, c container, p pihole.ConfigPath, items ...string) {
	t.Helper()
	withSession(t, c, func(cl *pihole.Client) { addConfig(t, cl, p, items...) })
}

type groupState struct {
	Comment string
	Enabled bool
}

type domainState struct {
	Comment string
	Enabled bool
	Groups  []string // sorted names
}

type adListState struct {
	Comment string
	Enabled bool
	Groups  []string // sorted names
}

type clientState struct {
	Comment string
	Groups  []string // sorted names
}

// normalized is what Doppler syncs, in a form that compares across instances: groups by name,
// domains by "type/kind domain", adlists by "type|address" and clients by their lowercased
// identifier, each with group names instead of IDs, and config arrays as sorted sets of their
// HostKey/CNAMEKey forms.
type normalized struct {
	Groups  map[string]groupState
	Domains map[string]domainState
	AdLists map[string]adListState
	Clients map[string]clientState
	Hosts   []string
	CNAMEs  []string
}

// instanceState is everything snapshotOf reads from one instance, as the API returns it.
type instanceState struct {
	groups        []pihole.Group
	domains       []pihole.Domain
	adLists       []pihole.AdList
	clients       []pihole.ClientEntry
	hosts, cnames []string
}

func snapshotOf(t *testing.T, c container) normalized {
	t.Helper()
	var s instanceState
	withSession(t, c, func(cl *pihole.Client) {
		var err error
		s.groups, err = cl.Groups(t.Context())
		must(t, err)
		s.domains, err = cl.Domains(t.Context())
		must(t, err)
		s.adLists, err = cl.AdLists(t.Context())
		must(t, err)
		s.clients, err = cl.Clients(t.Context())
		must(t, err)
		hosts, err := cl.ConfigArray(t.Context(), pihole.PathDNSHosts)
		must(t, err)
		cnames, err := cl.ConfigArray(t.Context(), pihole.PathCNAMERecords)
		must(t, err)
		s.hosts, s.cnames = hosts.Values, cnames.Values
	})
	return normalize(s)
}

func normalize(s instanceState) normalized {
	n := normalized{
		Groups:  make(map[string]groupState, len(s.groups)),
		Domains: make(map[string]domainState, len(s.domains)),
		AdLists: make(map[string]adListState, len(s.adLists)),
		Clients: make(map[string]clientState, len(s.clients)),
		Hosts:   keySet(s.hosts, syncer.HostKey),
		CNAMEs:  keySet(s.cnames, syncer.CNAMEKey),
	}
	names := make(map[int]string, len(s.groups))
	for _, g := range s.groups {
		names[g.ID] = g.Name
		n.Groups[g.Name] = groupState{Comment: g.Comment, Enabled: g.Enabled}
	}
	for _, d := range s.domains {
		key := fmt.Sprintf("%s/%s %s", d.Type, d.Kind, d.Domain)
		n.Domains[key] = domainState{Comment: d.Comment, Enabled: d.Enabled, Groups: memberNames(names, d.Groups)}
	}
	for _, a := range s.adLists {
		key := fmt.Sprintf("%s|%s", a.Type, a.Address)
		n.AdLists[key] = adListState{Comment: a.Comment, Enabled: a.Enabled, Groups: memberNames(names, a.Groups)}
	}
	for _, c := range s.clients {
		n.Clients[strings.ToLower(c.Client)] = clientState{Comment: c.Comment, Groups: memberNames(names, c.Groups)}
	}
	return n
}

// memberNames turns group IDs into their sorted names, naming an ID it does not know as such.
func memberNames(names map[int]string, ids []int) []string {
	member := make([]string, 0, len(ids))
	for _, id := range ids {
		name, ok := names[id]
		if !ok {
			name = fmt.Sprintf("<unknown group id %d>", id)
		}
		member = append(member, name)
	}
	slices.Sort(member)
	return member
}

// clientRows lists c's clients whose identifier is id in any case, exactly as Pi-hole stores
// them, which the case-insensitive snapshot does not show.
func clientRows(t *testing.T, c container, id string) []pihole.ClientEntry {
	t.Helper()
	var rows []pihole.ClientEntry
	withSession(t, c, func(cl *pihole.Client) {
		clients, err := cl.Clients(t.Context())
		must(t, err)
		for _, e := range clients {
			if strings.EqualFold(e.Client, id) {
				rows = append(rows, e)
			}
		}
	})
	return rows
}

func keySet(values []string, key func(string) string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		out = append(out, key(v))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// sessions counts c's API sessions from a fresh login, which is itself one of them.
func sessions(t *testing.T, c container) int {
	t.Helper()
	var n int
	withSession(t, c, func(cl *pihole.Client) {
		var err error
		n, err = cl.Sessions(t.Context())
		must(t, err)
	})
	return n
}

// ftlState is what restart detection compares against: FTL's start-banner and restart-request
// counts, its uptime, and when that uptime was asked for.
type ftlState struct {
	markers  int
	requests int
	uptime   time.Duration
	readAt   time.Time
}

func ftlNow(t *testing.T, c container) ftlState {
	t.Helper()
	var s ftlState
	withSession(t, c, func(cl *pihole.Client) {
		s.readAt = time.Now()
		up, err := cl.FTLUptime(t.Context())
		must(t, err)
		s.uptime = up
	})
	s.markers = restartMarkers(t, c)
	s.requests = restartRequests(t, c)
	return s
}

// restarts returns how often FTL on c started since before, by the banners in FTL.log, and
// fails the test unless FTL's uptime tells the same story. No restart means the uptime grew by
// the wall time since before (less 1s of slack for the requests); a restart means an uptime
// shorter than the wall time since the run started. It also fails unless FTL was asked to restart
// exactly as often as it started: FTL folds restart requests that arrive close together into one
// restart, so a start count alone would not show a run that asked for a restart on every write.
func restarts(t *testing.T, c container, before ftlState, runStart time.Time) int {
	t.Helper()
	var up, sinceBefore, sinceRun time.Duration
	withSession(t, c, func(cl *pihole.Client) {
		u, err := cl.FTLUptime(t.Context())
		must(t, err)
		now := time.Now()
		up, sinceBefore, sinceRun = u, now.Sub(before.readAt), now.Sub(runStart)
	})
	markers, requests := restartMarkers(t, c), restartRequests(t, c)
	n := markers - before.markers
	t.Logf("restart check %s: FTL.log start markers %d -> %d, restart requests %d -> %d; FTL uptime %v -> %v; "+
		"wall time %v since the first reading, %v since the run started",
		c.Name, before.markers, markers, before.requests, requests, before.uptime.Round(time.Millisecond),
		up.Round(time.Millisecond), sinceBefore.Round(time.Millisecond), sinceRun.Round(time.Millisecond))
	if asked := requests - before.requests; asked != n {
		t.Errorf("%s: FTL was asked to restart %d time(s) but started %d time(s)", c.Name, asked, n)
	}
	kept := up >= before.uptime+sinceBefore-time.Second
	restarted := up < sinceRun
	switch {
	case n < 0:
		t.Errorf("%s: FTL.log lost start markers (%d -> %d)", c.Name, before.markers, markers)
	case n == 0 && !kept:
		t.Errorf("%s: FTL.log shows no restart, but the uptime %v did not keep counting from %v over %v",
			c.Name, up, before.uptime, sinceBefore)
	case n > 0 && !restarted:
		t.Errorf("%s: FTL.log shows %d restart(s), but the uptime %v is not shorter than the %v since the run started",
			c.Name, n, up, sinceRun)
	}
	return n
}
