package syncer_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/pihole"
	"github.com/aaldebs99/doppler/internal/syncer"
)

// mixed returns a primary and a replica that differ in every phase of the write order: a group
// to add, one to update and one to delete, an adlist, a client and a domain to add, update and
// delete each, and a host and a CNAME to replace. The client to update is written in another case
// on the replica.
func mixed() (primary, replica syncer.Snapshot) {
	primary = syncer.Snapshot{
		Groups: []pihole.Group{grp(0, "Default"), grp(1, "kids"), {ID: 2, Name: "staff", Comment: "teachers", Enabled: true}},
		Domains: []pihole.Domain{
			dom(deny, exact, "ads.example", 1),
			{Type: allow, Kind: exact, Domain: "ok.example", Comment: "fine", Groups: []int{0}, Enabled: true},
		},
		AdLists: []pihole.AdList{
			adlist(blockList, "https://lists.example/ads.txt", 1),
			{Type: allowList, Address: "https://lists.example/ok.txt", Comment: "fine", Groups: []int{0}, Enabled: true},
		},
		Clients: []pihole.ClientEntry{client("10.0.0.30", 1), {Client: "AA:BB:CC:DD:EE:FF", Comment: "laptop", Groups: []int{0}}},
		Hosts:   cfg("10.0.0.5 nas.lan"),
		CNAMEs:  cfg("www.lan,nas.lan"),
	}
	replica = syncer.Snapshot{
		Groups:  []pihole.Group{grp(0, "Default"), grp(3, "staff"), grp(4, "legacy")},
		Domains: []pihole.Domain{dom(allow, exact, "ok.example", 0), dom(deny, exact, "old.example", 4)},
		AdLists: []pihole.AdList{adlist(allowList, "https://lists.example/ok.txt", 0), adlist(blockList, "https://lists.example/old.txt", 4)},
		Clients: []pihole.ClientEntry{client("aa:bb:cc:dd:ee:ff", 0), client("10.0.0.99", 4)},
		Hosts:   cfg("10.0.0.9 old.lan"),
		CNAMEs:  cfg("old.lan,nas.lan"),
	}
	return primary, replica
}

// mixedWrites are the writes that bring mixed's replica in line, in the order they must be sent.
// The client update names the replica's entry by the replica's own spelling.
var mixedWrites = []string{
	"AddGroup kids",
	"UpdateGroup staff",
	"AddAdList block https://lists.example/ads.txt",
	"UpdateAdList allow https://lists.example/ok.txt",
	"AddClient 10.0.0.30",
	"UpdateClient aa:bb:cc:dd:ee:ff",
	"AddDomain deny/exact ads.example",
	"UpdateDomain allow/exact ok.example",
	"DeleteDomain deny/exact old.example",
	"DeleteAdList block https://lists.example/old.txt",
	"DeleteClient 10.0.0.99",
	"DeleteGroup legacy",
	"DeleteConfigItem dns/hosts 10.0.0.9 old.lan restart=false",
	"AddConfigItem dns/hosts 10.0.0.5 nas.lan restart=false",
	"DeleteConfigItem dns/cnameRecords old.lan,nas.lan restart=false",
	"AddConfigItem dns/cnameRecords www.lan,nas.lan restart=true",
}

// mixedCounts are the counts of mixedWrites.
var mixedCounts = map[syncer.Kind]syncer.Counts{
	syncer.KindGroups:  {Added: 1, Updated: 1, Deleted: 1},
	syncer.KindDomains: {Added: 1, Updated: 1, Deleted: 1},
	syncer.KindAdLists: {Added: 1, Updated: 1, Deleted: 1},
	syncer.KindClients: {Added: 1, Updated: 1, Deleted: 1},
	syncer.KindHosts:   {Added: 1, Deleted: 1},
	syncer.KindCNAMEs:  {Added: 1, Deleted: 1},
}

func TestRun_WriteOrder(t *testing.T) {
	_, r, fl := pair(mixed())
	rep, _ := runOnce(t, testConfig(replicaURL), fl)
	wantClean(t, rep)
	reads := []string{
		"Login", "Version", "Groups", "Domains", "ConfigArray dns/hosts", "ConfigArray dns/cnameRecords",
		"ConfigReadOnly", "AdLists", "Clients",
	}
	// The groups are read again after the group adds, for the new IDs the adlist, client and domain
	// writes need. After
	// the restart, the uptime says the restarted FTL answers, and only then does the session end.
	want := slices.Concat(reads, mixedWrites[:2], []string{"Groups"}, mixedWrites[2:], []string{"FTLUptime", "Logout"})
	wantStrings(t, "replica calls", r.log(), want)
	got := only(t, rep)
	wantCounts(t, got, mixedCounts)
	if rep.Writes() != len(mixedWrites) {
		t.Errorf("Writes() = %d, want %d", rep.Writes(), len(mixedWrites))
	}
	if !got.Restarted {
		t.Error("Restarted = false, want true: the last CNAME write restarts FTL")
	}
}

func TestRun_DomainGroupsMappedToReplicaIDs(t *testing.T) {
	primary := syncer.Snapshot{
		Groups:  []pihole.Group{grp(0, "Default"), grp(1, "kids")},
		Domains: []pihole.Domain{dom(deny, exact, "ads.example", 1), dom(allow, exact, "ok.example", 0, 1)},
	}
	// On the replica, ID 1 is a different group: a primary ID passed through would land there.
	replica := syncer.Snapshot{
		Groups:  []pihole.Group{grp(0, "Default"), grp(1, "other")},
		Domains: []pihole.Domain{dom(allow, exact, "ok.example", 0)},
	}
	_, r, fl := pair(primary, replica)
	c := testConfig(replicaURL)
	c.Prune.Enabled = false
	rep, _ := runOnce(t, c, fl)
	wantClean(t, rep)
	want := map[string][]int{"ads.example": {firstNewID}, "ok.example": {0, firstNewID}}
	for _, d := range r.domains {
		groups := slices.Sorted(slices.Values(d.Groups))
		if !slices.Equal(groups, want[d.Domain]) {
			t.Errorf("replica %s groups = %v, want %v", d.Domain, groups, want[d.Domain])
		}
	}
	if n := r.count("Groups"); n != 2 {
		t.Errorf("group reads = %d, want 2 (snapshot, then after the add)", n)
	}
}

func TestRun_AdListAndClientWritesUseReplicaGroupIDs(t *testing.T) {
	primary := syncer.Snapshot{
		Groups:  []pihole.Group{grp(0, "Default"), grp(1, "kids")},
		AdLists: []pihole.AdList{adlist(blockList, "https://lists.example/ads.txt", 1), adlist(allowList, "https://lists.example/ok.txt", 0, 1)},
		Clients: []pihole.ClientEntry{client("10.0.0.20", 1), client("AA:BB:CC:DD:EE:FF", 0, 1)},
	}
	// On the replica, ID 1 is a different group: a primary ID passed through would land there.
	replica := syncer.Snapshot{
		Groups:  []pihole.Group{grp(0, "Default"), grp(1, "other")},
		AdLists: []pihole.AdList{adlist(allowList, "https://lists.example/ok.txt", 0)},
		Clients: []pihole.ClientEntry{client("aa:bb:cc:dd:ee:ff", 0)},
	}
	_, r, fl := pair(primary, replica)
	c := testConfig(replicaURL)
	c.Prune.Enabled = false
	rep, _ := runOnce(t, c, fl)
	wantClean(t, rep)
	wantLists := map[string][]int{"https://lists.example/ads.txt": {firstNewID}, "https://lists.example/ok.txt": {0, firstNewID}}
	for _, l := range r.adLists {
		if groups := slices.Sorted(slices.Values(l.Groups)); !slices.Equal(groups, wantLists[l.Address]) {
			t.Errorf("replica adlist %s groups = %v, want %v", l.Address, groups, wantLists[l.Address])
		}
	}
	wantClients := map[string][]int{"10.0.0.20": {firstNewID}, "aa:bb:cc:dd:ee:ff": {0, firstNewID}}
	for _, cl := range r.clients {
		if groups := slices.Sorted(slices.Values(cl.Groups)); !slices.Equal(groups, wantClients[cl.Client]) {
			t.Errorf("replica client %s groups = %v, want %v", cl.Client, groups, wantClients[cl.Client])
		}
	}
	if len(r.adLists) != len(wantLists) || len(r.clients) != len(wantClients) {
		t.Errorf("replica has %d adlists and %d clients, want %d and %d", len(r.adLists), len(r.clients), len(wantLists), len(wantClients))
	}
}

// cnamePair is a primary with two CNAMEs and a replica with a third, so that syncing takes three
// CNAME writes: one delete and two adds.
func cnamePair() (primary, replica syncer.Snapshot) {
	primary = onlyDefault()
	primary.CNAMEs = cfg("a.lan,t.lan", "b.lan,t.lan")
	replica = onlyDefault()
	replica.CNAMEs = cfg("z.lan,t.lan")
	return primary, replica
}

const (
	cnameDelZ = "DeleteConfigItem dns/cnameRecords z.lan,t.lan"
	cnameAddA = "AddConfigItem dns/cnameRecords a.lan,t.lan"
	cnameAddB = "AddConfigItem dns/cnameRecords b.lan,t.lan"
)

func TestRun_CNAMERestartOnLastWriteOnly(t *testing.T) {
	_, r, fl := pair(cnamePair())
	rep, _ := runOnce(t, testConfig(replicaURL), fl)
	wantClean(t, rep)
	wantStrings(t, "writes", r.writes(), []string{cnameDelZ + " restart=false", cnameAddA + " restart=false", cnameAddB + " restart=true"})
	if !only(t, rep).Restarted {
		t.Error("Restarted = false, want true")
	}
}

func TestRun_CNAMELastWriteFailsFallsBackToRestartDNS(t *testing.T) {
	_, r, fl := pair(cnamePair())
	r.fail(cnameAddB, errBoom)
	rep, _ := runOnce(t, testConfig(replicaURL), fl)
	wantStrings(t, "writes", r.writes(), []string{
		cnameDelZ + " restart=false", cnameAddA + " restart=false", cnameAddB + " restart=true", "RestartDNS",
	})
	got := only(t, rep)
	wantStrings(t, "errors", got.Errors, []string{"cnames add b.lan,t.lan on " + replicaURL + ": boom"})
	if !rep.Failed || !got.Restarted || got.RestartPending {
		t.Errorf("Failed = %v, Restarted = %v, RestartPending = %v; want true, true, false", rep.Failed, got.Restarted, got.RestartPending)
	}
}

const pendingError = "CNAME changes saved but FTL not restarted on " + replicaURL +
	"; restart FTL there (e.g. 'pihole restartdns') or enable webserver.api.allow_destructive" +
	" — Doppler notices the restart on its next run"

func TestRun_CNAMERestartFailureMarksPendingAndRetriesNextRun(t *testing.T) {
	_, r, fl := pair(cnamePair())
	// FTL saves the last CNAME but the answer is lost, and restartdns is not allowed.
	r.failApplied(cnameAddB, errBoom)
	r.fail("RestartDNS", errForbidden)
	s, _ := newSyncer(testConfig(replicaURL), fl)

	first := s.Run(t.Context())
	got := only(t, first)
	if !first.Failed || !got.RestartPending || got.Restarted || !slices.Contains(got.Errors, pendingError) {
		t.Fatalf("run 1: Failed = %v, RestartPending = %v, Restarted = %v, errors = %q", first.Failed, got.RestartPending, got.Restarted, got.Errors)
	}

	r.clearFault("RestartDNS")
	r.reset()
	second := s.Run(t.Context())
	wantClean(t, second)
	// FTL's uptime says it has not restarted since, so restartdns is tried again before any read.
	wantStrings(t, "run 2 calls", r.log()[:4], []string{"Login", "Version", "FTLUptime", "RestartDNS"})
	wantStrings(t, "run 2 writes", r.writes(), []string{"RestartDNS"})
	if got := only(t, second); !got.Restarted || got.RestartPending {
		t.Errorf("run 2: Restarted = %v, RestartPending = %v; want true, false", got.Restarted, got.RestartPending)
	}

	r.reset()
	wantClean(t, s.Run(t.Context()))
	wantStrings(t, "run 3 writes", r.writes(), nil)
}

func TestRun_CNAMEDeferNeverRestarts(t *testing.T) {
	_, r, fl := pair(cnamePair())
	c := testConfig(replicaURL)
	c.Sync.CNAMEs.OnChange = config.OnChangeDefer
	rep, _ := runOnce(t, c, fl)
	wantClean(t, rep)
	wantStrings(t, "writes", r.writes(), []string{
		cnameDelZ + " restart=false", cnameAddA + " restart=false", cnameAddB + " restart=false",
	})
	got := only(t, rep)
	wantStrings(t, "warnings", got.Warnings, []string{"3 CNAME changes pending FTL restart"})
	if got.Restarted {
		t.Error("Restarted = true, want false")
	}
}

func TestRun_NoCNAMEChangeNoRestart(t *testing.T) {
	primary, replica := onlyDefault(), onlyDefault()
	// The CNAMEs differ only cosmetically; the hosts really differ.
	primary.CNAMEs, replica.CNAMEs = cfg("a.lan, t.lan"), cfg("A.lan,t.lan")
	primary.Hosts, replica.Hosts = cfg("10.0.0.1 a.lan"), cfg("10.0.0.1 a.lan", "10.0.0.2 b.lan")
	_, r, fl := pair(primary, replica)
	rep, _ := runOnce(t, testConfig(replicaURL), fl)
	wantClean(t, rep)
	wantStrings(t, "writes", r.writes(), []string{"DeleteConfigItem dns/hosts 10.0.0.2 b.lan restart=false"})
	if only(t, rep).Restarted {
		t.Error("Restarted = true, want false")
	}
}

// twoHosts is a primary with two hosts and one CNAME more than its replica.
func twoHosts() (primary, replica syncer.Snapshot) {
	primary, replica = cnamePair()
	primary.Hosts = cfg("10.0.0.1 a.lan", "10.0.0.2 b.lan")
	return primary, replica
}

func TestRun_AppSudoForbiddenWarnsAndSkipsKind(t *testing.T) {
	_, r, fl := pair(twoHosts())
	r.fail("AddConfigItem dns/hosts 10.0.0.1 a.lan", errForbidden)
	rep, _ := runOnce(t, testConfig(replicaURL), fl)
	wantClean(t, rep)
	// The second host is never tried; the CNAMEs still sync.
	wantStrings(t, "writes", r.writes(), []string{
		"AddConfigItem dns/hosts 10.0.0.1 a.lan restart=false",
		cnameDelZ + " restart=false", cnameAddA + " restart=false", cnameAddB + " restart=true",
	})
	got := only(t, rep)
	wantStrings(t, "warnings", got.Warnings, []string{
		"dnsHosts skipped on " + replicaURL + ": app password session cannot change config; set webserver.api.app_sudo=true on the replica",
	})
	wantCounts(t, got, map[syncer.Kind]syncer.Counts{syncer.KindCNAMEs: {Added: 2, Deleted: 1}})
}

func TestRun_EnvPinnedSkips(t *testing.T) {
	_, r, fl := pair(twoHosts())
	r.fail("AddConfigItem dns/hosts 10.0.0.1 a.lan", errEnvPinned)
	// The last CNAME write is refused after two went through: the restart falls back to restartdns.
	r.fail(cnameAddB, errEnvPinned)
	rep, _ := runOnce(t, testConfig(replicaURL), fl)
	wantClean(t, rep)
	wantStrings(t, "writes", r.writes(), []string{
		"AddConfigItem dns/hosts 10.0.0.1 a.lan restart=false",
		cnameDelZ + " restart=false", cnameAddA + " restart=false", cnameAddB + " restart=true", "RestartDNS",
	})
	got := only(t, rep)
	wantStrings(t, "warnings", got.Warnings, []string{
		"dnsHosts skipped on " + replicaURL + ": set via FTLCONF environment variable",
		"cnames skipped on " + replicaURL + ": set via FTLCONF environment variable",
	})
	if !got.Restarted {
		t.Error("Restarted = false, want true after the restartdns fallback")
	}
}

func TestRun_MissingReplicaGroupFailsDomainWrite(t *testing.T) {
	for _, tt := range []struct {
		name string
		set  func(*syncer.Snapshot)
		want string
	}{
		{"domain", func(s *syncer.Snapshot) { s.Domains = []pihole.Domain{dom(deny, exact, "ads.example", 1)} }, "domains add deny/exact ads.example"},
		{"adlist", func(s *syncer.Snapshot) {
			s.AdLists = []pihole.AdList{adlist(blockList, "https://lists.example/a.txt", 1)}
		}, "adlists add block https://lists.example/a.txt"},
		{"client", func(s *syncer.Snapshot) { s.Clients = []pihole.ClientEntry{client("10.0.0.20", 1)} }, "clients add 10.0.0.20"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			primary := syncer.Snapshot{Groups: []pihole.Group{grp(0, "Default"), grp(1, "kids")}, Hosts: cfg("10.0.0.1 a.lan")}
			tt.set(&primary)
			_, r, fl := pair(primary, onlyDefault())
			// The group add "succeeds" without creating anything, so the re-read still lacks kids.
			r.fail("AddGroup kids", nil)
			rep, _ := runOnce(t, testConfig(replicaURL), fl)
			got := only(t, rep)
			wantStrings(t, "errors", got.Errors, []string{tt.want + ` on ` + replicaURL + `: group "kids" does not exist on the replica`})
			// The failed write stops the replica: the host is never written.
			wantStrings(t, "writes", r.writes(), []string{"AddGroup kids"})
		})
	}
}

// An adlist address can carry a token in its user info or query string, so warnings, errors, log
// lines and dry-run lines name it redacted. Pi-hole still gets the exact address.
func TestRun_AdListAddressRedacted(t *testing.T) {
	const (
		privateList = "https://user:token@lists.example/a.txt?key=s3cret"
		shown       = "block https://***@lists.example/a.txt?…"
	)
	// The primary's adlist names a group ID it has no group for, so planning warns about it too.
	privatePair := func() (primary, replica syncer.Snapshot) {
		primary, replica = onlyDefault(), onlyDefault()
		primary.AdLists = []pihole.AdList{adlist(blockList, privateList, 0, 7)}
		return primary, replica
	}
	unknownGroup := "primary adlist " + shown + " references unknown group id 7"
	for _, tt := range []struct {
		name    string
		dryRun  bool
		fail    error
		errors  []string
		logLine string
	}{
		{"dry run", true, nil, nil, `msg="planned write" replica=` + replicaURL + ` planned=true kind=adlists op=add item="` + shown + `"`},
		{"failed write", false, errBoom, []string{"adlists add " + shown + " on " + replicaURL + ": boom"}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, r, fl := pair(privatePair())
			r.fail("AddAdList block "+privateList, tt.fail)
			c := testConfig(replicaURL)
			c.DryRun = tt.dryRun
			rep, logs := runOnce(t, c, fl)
			got := only(t, rep)
			// The failed write's outcome is unknown, so the never warning, which counts writes that
			// went through, says nothing.
			wantStrings(t, "warnings", got.Warnings, []string{unknownGroup})
			wantStrings(t, "errors", got.Errors, tt.errors)
			if tt.logLine != "" && !strings.Contains(logs, tt.logLine) {
				t.Errorf("no log line %q:\n%s", tt.logLine, logs)
			}
			report, err := json.Marshal(rep)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{"token", "s3cret"} {
				if strings.Contains(logs, secret) || strings.Contains(string(report), secret) {
					t.Errorf("logs or report hold %q:\n%s\n%s", secret, logs, report)
				}
			}
			if !tt.dryRun {
				wantStrings(t, "writes", r.writes(), []string{"AddAdList block " + privateList})
			}
		})
	}
}
