package syncer_test

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/aaldebs99/doppler/internal/diff"
	"github.com/aaldebs99/doppler/internal/pihole"
	"github.com/aaldebs99/doppler/internal/syncer"
)

const (
	allow = pihole.ListAllow
	deny  = pihole.ListDeny
	exact = pihole.MatchExact
	regex = pihole.MatchRegex

	allowList = pihole.AdListAllow
	blockList = pihole.AdListBlock

	envHosts  = "env-pinned: dns.hosts is set via FTLCONF environment variable"
	envCNAMEs = "env-pinned: dns.cnameRecords is set via FTLCONF environment variable"
	readOnly  = "read-only: misc.readOnly is true"
)

func grp(id int, name string) pihole.Group { return pihole.Group{ID: id, Name: name, Enabled: true} }

func gi(name string) syncer.GroupItem { return syncer.GroupItem{Name: name, Enabled: true} }

func dom(t pihole.ListType, k pihole.MatchKind, domain string, groups ...int) pihole.Domain {
	return pihole.Domain{Type: t, Kind: k, Domain: domain, Groups: groups, Enabled: true}
}

func item(t pihole.ListType, k pihole.MatchKind, domain string, groups ...string) syncer.DomainItem {
	return syncer.DomainItem{Type: t, Kind: k, Domain: domain, Enabled: true, Groups: groups}
}

func adlist(t pihole.AdListType, address string, groups ...int) pihole.AdList {
	return pihole.AdList{Type: t, Address: address, Groups: groups, Enabled: true}
}

func adlistItem(t pihole.AdListType, address string, groups ...string) syncer.AdListItem {
	return syncer.AdListItem{Type: t, Address: address, Enabled: true, Groups: groups}
}

func client(id string, groups ...int) pihole.ClientEntry {
	return pihole.ClientEntry{Client: id, Groups: groups}
}

func clientItem(id string, groups ...string) syncer.ClientItem {
	return syncer.ClientItem{Client: id, Groups: groups}
}

func entry(raw, key string) syncer.ConfigEntry { return syncer.ConfigEntry{Raw: raw, Key: key} }

func cfg(values ...string) pihole.ConfigArray { return pihole.ConfigArray{Values: values} }

// fixture is an instance with a Default and a kids group, two domains, an adlist, a client, one
// host and one CNAME.
func fixture() syncer.Snapshot {
	return syncer.Snapshot{
		Groups:  []pihole.Group{grp(0, "Default"), grp(1, "kids")},
		Domains: []pihole.Domain{dom(deny, exact, "ads.example", 0, 1), dom(allow, regex, `^ok\.`, 0)},
		AdLists: []pihole.AdList{adlist(blockList, "https://lists.example/hosts.txt", 0, 1)},
		Clients: []pihole.ClientEntry{client("aa:bb:cc:dd:ee:ff", 1)},
		Hosts:   cfg("10.0.0.5 nas.lan"),
		CNAMEs:  cfg("www.lan,nas.lan"),
	}
}

// onlyDefault is an instance with nothing but its Default group.
func onlyDefault() syncer.Snapshot {
	return syncer.Snapshot{Groups: []pihole.Group{grp(0, "Default")}}
}

func all(prune bool) syncer.PlanOptions {
	kinds := map[syncer.Kind]bool{}
	for _, k := range syncer.AllKinds {
		kinds[k] = true
	}
	return syncer.PlanOptions{Kinds: kinds, Prune: prune}
}

func without(opts syncer.PlanOptions, kinds ...syncer.Kind) syncer.PlanOptions {
	for _, k := range kinds {
		delete(opts.Kinds, k)
	}
	return opts
}

func tally[T any](p diff.Plan[T]) [3]int { return [3]int{len(p.Adds), len(p.Updates), len(p.Deletes)} }

// counts returns the adds, updates and deletes the plan holds for kind.
func counts(p syncer.ReplicaPlan, kind syncer.Kind) [3]int {
	switch kind {
	case syncer.KindGroups:
		return tally(p.Groups)
	case syncer.KindDomains:
		return tally(p.Domains)
	case syncer.KindAdLists:
		return tally(p.AdLists)
	case syncer.KindClients:
		return tally(p.Clients)
	case syncer.KindHosts:
		return tally(p.Hosts)
	case syncer.KindCNAMEs:
		return tally(p.CNAMEs)
	}
	return [3]int{}
}

// norm makes empty slices nil, so that plans compare by content.
func norm[T any](p diff.Plan[T]) diff.Plan[T] {
	if len(p.Adds) == 0 {
		p.Adds = nil
	}
	if len(p.Updates) == 0 {
		p.Updates = nil
	}
	if len(p.Deletes) == 0 {
		p.Deletes = nil
	}
	return p
}

func checkPlan[T any](t *testing.T, kind syncer.Kind, got, want diff.Plan[T]) {
	t.Helper()
	if got, want := norm(got), norm(want); !reflect.DeepEqual(got, want) {
		t.Errorf("%s plan:\n got  %+v\n want %+v", kind, got, want)
	}
}

func TestPlan_NoOpWhenEqual(t *testing.T) {
	t.Parallel()
	reordered := fixture()
	slices.Reverse(reordered.Groups)
	slices.Reverse(reordered.Domains)
	reordered.Domains[1].Groups = []int{1, 0, 1}
	for _, replica := range []syncer.Snapshot{fixture(), reordered} {
		for _, prune := range []bool{false, true} {
			got := syncer.Plan(fixture(), replica, all(prune))
			if !got.Empty() || len(got.Warnings)+len(got.Kept)+len(got.Guarded)+len(got.Skipped) > 0 {
				t.Errorf("prune=%v: want nothing to do, got %+v", prune, got)
			}
			if got.Guarded == nil || got.Skipped == nil {
				t.Errorf("Guarded and Skipped must be non-nil, got %v and %v", got.Guarded, got.Skipped)
			}
		}
	}
}

func TestPlan_GroupsByNameAcrossDifferentIDs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		groups  []pihole.Group
		domain  []int // replica group IDs of ads.example
		updates []diff.Update[syncer.DomainItem]
	}{
		{
			name:   "same names, different ids",
			groups: []pihole.Group{grp(0, "Default"), grp(7, "kids")},
			domain: []int{7, 0},
		},
		{
			name:   "same id, different name",
			groups: []pihole.Group{grp(0, "Default"), grp(1, "guests"), grp(7, "kids")},
			domain: []int{0, 1},
			updates: []diff.Update[syncer.DomainItem]{{
				Old: item(deny, exact, "ads.example", "Default", "guests"),
				New: item(deny, exact, "ads.example", "Default", "kids"),
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			replica := fixture()
			replica.Groups = tt.groups
			replica.Domains[0].Groups = tt.domain
			got := syncer.Plan(fixture(), replica, all(false))
			checkPlan(t, syncer.KindGroups, got.Groups, diff.Plan[syncer.GroupItem]{})
			checkPlan(t, syncer.KindDomains, got.Domains, diff.Plan[syncer.DomainItem]{Updates: tt.updates})
		})
	}
}

func TestPlan_DomainUpdateOnEachField(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		mutate func(*pihole.Domain)
		old    syncer.DomainItem
	}{
		{
			name:   "comment",
			mutate: func(d *pihole.Domain) { d.Comment = "old" },
			old:    syncer.DomainItem{Type: deny, Kind: exact, Domain: "ads.example", Comment: "old", Enabled: true, Groups: []string{"Default", "kids"}},
		},
		{
			name:   "enabled",
			mutate: func(d *pihole.Domain) { d.Enabled = false },
			old:    syncer.DomainItem{Type: deny, Kind: exact, Domain: "ads.example", Groups: []string{"Default", "kids"}},
		},
		{
			name:   "groups",
			mutate: func(d *pihole.Domain) { d.Groups = []int{0} },
			old:    item(deny, exact, "ads.example", "Default"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			replica := fixture()
			tt.mutate(&replica.Domains[0])
			got := syncer.Plan(fixture(), replica, all(true))
			want := diff.Plan[syncer.DomainItem]{Updates: []diff.Update[syncer.DomainItem]{
				{Old: tt.old, New: item(deny, exact, "ads.example", "Default", "kids")},
			}}
			checkPlan(t, syncer.KindDomains, got.Domains, want)
			if n := got.Groups.Len() + got.Hosts.Len() + got.CNAMEs.Len(); n != 0 {
				t.Errorf("want only the domain update, got %d other changes: %+v", n, got)
			}
		})
	}
}

func TestPlan_DomainMoveIsDeleteAndAdd(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		mutate func(*pihole.Domain)
		from   syncer.DomainItem
	}{
		{"allow to deny", func(d *pihole.Domain) { d.Type = allow }, item(allow, exact, "ads.example", "Default", "kids")},
		{"regex to exact", func(d *pihole.Domain) { d.Kind = regex }, item(deny, regex, "ads.example", "Default", "kids")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			replica := fixture()
			tt.mutate(&replica.Domains[0])
			got := syncer.Plan(fixture(), replica, all(true))
			checkPlan(t, syncer.KindDomains, got.Domains, diff.Plan[syncer.DomainItem]{
				Adds:    []syncer.DomainItem{item(deny, exact, "ads.example", "Default", "kids")},
				Deletes: []syncer.DomainItem{tt.from},
			})
		})
	}
}

func TestPlan_SameDomainInAllowAndDeny(t *testing.T) {
	t.Parallel()
	both := []pihole.Domain{dom(allow, exact, "x.example", 0), dom(deny, exact, "x.example", 0)}
	denyOnly := []pihole.Domain{dom(deny, exact, "x.example", 0)}
	tests := []struct {
		name             string
		primary, replica []pihole.Domain
		want             diff.Plan[syncer.DomainItem]
	}{
		{"add the allow entry", both, denyOnly, diff.Plan[syncer.DomainItem]{Adds: []syncer.DomainItem{item(allow, exact, "x.example", "Default")}}},
		{"prune the allow entry", denyOnly, both, diff.Plan[syncer.DomainItem]{Deletes: []syncer.DomainItem{item(allow, exact, "x.example", "Default")}}},
		{"both on both sides", both, both, diff.Plan[syncer.DomainItem]{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			primary, replica := onlyDefault(), onlyDefault()
			primary.Domains, replica.Domains = tt.primary, tt.replica
			got := syncer.Plan(primary, replica, all(true))
			checkPlan(t, syncer.KindDomains, got.Domains, tt.want)
		})
	}
}

func TestPlan_DefaultGroupNeverDeleted(t *testing.T) {
	t.Parallel()
	replica := []pihole.Group{grp(0, "Default"), grp(1, "kids"), grp(4, "old")}
	commented := grp(0, "Default")
	commented.Comment = "main"
	tests := []struct {
		name    string
		primary []pihole.Group
		want    diff.Plan[syncer.GroupItem]
	}{
		{
			name: "primary lists no groups",
			want: diff.Plan[syncer.GroupItem]{Deletes: []syncer.GroupItem{gi("kids"), gi("old")}},
		},
		{
			name:    "default renamed on primary",
			primary: []pihole.Group{grp(0, "Standard"), grp(1, "kids")},
			want:    diff.Plan[syncer.GroupItem]{Adds: []syncer.GroupItem{gi("Standard")}, Deletes: []syncer.GroupItem{gi("old")}},
		},
		{
			name:    "default is updated like any group",
			primary: []pihole.Group{commented, grp(1, "kids"), grp(4, "old")},
			want: diff.Plan[syncer.GroupItem]{Updates: []diff.Update[syncer.GroupItem]{
				{Old: gi("Default"), New: syncer.GroupItem{Name: "Default", Comment: "main", Enabled: true}},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			opts := syncer.PlanOptions{Kinds: map[syncer.Kind]bool{syncer.KindGroups: true}, Prune: true, AllowEmptyPrimary: true}
			got := syncer.Plan(syncer.Snapshot{Groups: tt.primary}, syncer.Snapshot{Groups: replica}, opts)
			checkPlan(t, syncer.KindGroups, got.Groups, tt.want)
		})
	}
}

func TestPlan_GroupPruneKeptWhenReferenced(t *testing.T) {
	t.Parallel()
	// A replica-only adlist or client keeps its groups only while its kind is not synced: a synced
	// one is pruned in the same plan (see TestPlan_UnsyncedAdListsStillProtectGroups).
	listIn := func(groups ...int) pihole.AdList { return adlist(blockList, "https://lists.example/a.txt", groups...) }
	tests := []struct {
		name    string
		mutate  func(*syncer.Snapshot)
		disable []syncer.Kind
		deletes []syncer.GroupItem
		kept    []syncer.KeptGroup
	}{
		{name: "unreferenced", mutate: func(*syncer.Snapshot) {}, deletes: []syncer.GroupItem{gi("local")}},
		{
			name:    "adlist",
			mutate:  func(s *syncer.Snapshot) { s.AdLists = []pihole.AdList{listIn(0, 9)} },
			disable: []syncer.Kind{syncer.KindAdLists},
			kept:    []syncer.KeptGroup{{Name: "local", AdLists: 1}},
		},
		{
			name:    "client",
			mutate:  func(s *syncer.Snapshot) { s.Clients = []pihole.ClientEntry{client("10.0.0.20", 9)} },
			disable: []syncer.Kind{syncer.KindClients},
			kept:    []syncer.KeptGroup{{Name: "local", Clients: 1}},
		},
		{
			// The plan takes the domain out of the group before it deletes groups.
			name:    "domain the plan updates out of the group",
			mutate:  func(s *syncer.Snapshot) { s.Domains[1].Groups = []int{0, 9} },
			deletes: []syncer.GroupItem{gi("local")},
		},
		{
			name:    "domain kept because domains are not synced",
			mutate:  func(s *syncer.Snapshot) { s.Domains = append(s.Domains, dom(deny, exact, "local.example", 9)) },
			disable: []syncer.Kind{syncer.KindDomains},
			kept:    []syncer.KeptGroup{{Name: "local", Domains: 1}},
		},
		{
			name:    "only domain is being deleted",
			mutate:  func(s *syncer.Snapshot) { s.Domains = append(s.Domains, dom(deny, exact, "local.example", 9)) },
			deletes: []syncer.GroupItem{gi("local")},
		},
		{
			name: "every reference counted once per entry",
			mutate: func(s *syncer.Snapshot) {
				s.AdLists = []pihole.AdList{listIn(9, 9), listIn(9), listIn(0)}
				s.Clients = []pihole.ClientEntry{client("10.0.0.20", 0, 9)}
				s.Domains[1].Groups = []int{0, 9, 9}
				s.Domains = append(s.Domains, dom(deny, exact, "local.example", 9))
			},
			disable: []syncer.Kind{syncer.KindDomains, syncer.KindAdLists, syncer.KindClients},
			kept:    []syncer.KeptGroup{{Name: "local", AdLists: 2, Clients: 1, Domains: 2}},
		},
		{
			name: "kept sorted by name",
			mutate: func(s *syncer.Snapshot) {
				s.Groups = append(s.Groups, grp(8, "alpha"), grp(10, "zeta"))
				s.AdLists = []pihole.AdList{listIn(10, 9, 8)}
			},
			disable: []syncer.Kind{syncer.KindAdLists},
			kept:    []syncer.KeptGroup{{Name: "alpha", AdLists: 1}, {Name: "local", AdLists: 1}, {Name: "zeta", AdLists: 1}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			replica := fixture()
			replica.Groups = append(replica.Groups, grp(9, "local"))
			tt.mutate(&replica)
			got := syncer.Plan(fixture(), replica, without(all(true), tt.disable...))
			if !slices.Equal(got.Groups.Deletes, tt.deletes) {
				t.Errorf("group deletes = %+v, want %+v", got.Groups.Deletes, tt.deletes)
			}
			if !slices.Equal(got.Kept, tt.kept) {
				t.Errorf("kept = %+v, want %+v", got.Kept, tt.kept)
			}
		})
	}
}

// A group the primary deleted together with its last domain membership goes in the same run: the
// domain update unlinks it first, so the group is not still in use when protection counts.
func TestPlan_GroupDeletedWithItsMembershipInOneRun(t *testing.T) {
	t.Parallel()
	primary := fixture()
	replica := fixture()
	replica.Groups = append(replica.Groups, grp(5, "old"))
	replica.Domains[0].Groups = []int{0, 1, 5}

	got := syncer.Plan(primary, replica, all(true))
	if want := []syncer.GroupItem{gi("old")}; !slices.Equal(got.Groups.Deletes, want) {
		t.Errorf("group deletes = %+v, want %+v", got.Groups.Deletes, want)
	}
	checkPlan(t, syncer.KindDomains, got.Domains, diff.Plan[syncer.DomainItem]{Updates: []diff.Update[syncer.DomainItem]{{
		Old: item(deny, exact, "ads.example", "Default", "kids", "old"),
		New: item(deny, exact, "ads.example", "Default", "kids"),
	}}})
	if len(got.Kept) > 0 {
		t.Errorf("kept = %+v, want none", got.Kept)
	}

	// An adlist the plan does not sync still keeps the group, and the domain that is about to leave
	// it is not counted.
	replica.AdLists = []pihole.AdList{adlist(blockList, "https://lists.example/a.txt", 5)}
	withList := syncer.Plan(primary, replica, without(all(true), syncer.KindAdLists))
	if want := []syncer.KeptGroup{{Name: "old", AdLists: 1}}; !slices.Equal(withList.Kept, want) {
		t.Errorf("with an adlist: kept = %+v, want %+v", withList.Kept, want)
	}
}

// configOf returns the snapshot's config array for a config kind.
func configOf(s *syncer.Snapshot, kind syncer.Kind) *pihole.ConfigArray {
	if kind == syncer.KindHosts {
		return &s.Hosts
	}
	return &s.CNAMEs
}

func TestPlan_NormalisedEntriesAreEqual(t *testing.T) {
	t.Parallel()
	type configPlan = diff.Plan[syncer.ConfigEntry]
	hosts, cnames := syncer.KindHosts, syncer.KindCNAMEs
	tests := []struct {
		name             string
		kind             syncer.Kind
		primary, replica []string
		want             configPlan
	}{
		{name: "hosts double space and case", kind: hosts, primary: []string{"10.0.0.5 nas.lan"}, replica: []string{"10.0.0.5  NAS.lan"}},
		{name: "hosts tabs, edges, several names", kind: hosts, primary: []string{"10.0.0.5\tnas.lan  NAS "}, replica: []string{" 10.0.0.5 NAS.LAN nas"}},
		{name: "cname space after comma", kind: cnames, primary: []string{"a.lan, b.lan"}, replica: []string{"a.lan,b.lan"}},
		{name: "cname case", kind: cnames, primary: []string{"A.lan,b.LAN"}, replica: []string{"a.lan,B.lan"}},
		{name: "cname ttl with spaces", kind: cnames, primary: []string{"a.lan,b.lan,300"}, replica: []string{"a.lan , b.lan , 300"}},
		{
			name: "cname ttl kept distinct", kind: cnames, primary: []string{"a,b,300"}, replica: []string{"a,b"},
			want: configPlan{Adds: []syncer.ConfigEntry{entry("a,b,300", "a,b,300")}, Deletes: []syncer.ConfigEntry{entry("a,b", "a,b")}},
		},
		{
			name: "hosts raw strings travel", kind: hosts, primary: []string{"10.0.0.6  New.lan"}, replica: []string{"10.0.0.7\told.lan"},
			want: configPlan{
				Adds:    []syncer.ConfigEntry{entry("10.0.0.6  New.lan", "10.0.0.6 new.lan")},
				Deletes: []syncer.ConfigEntry{entry("10.0.0.7\told.lan", "10.0.0.7 old.lan")},
			},
		},
		{
			name: "cname raw strings travel", kind: cnames, primary: []string{"New.lan, nas.lan"}, replica: []string{"old.lan ,nas.lan"},
			want: configPlan{
				Adds:    []syncer.ConfigEntry{entry("New.lan, nas.lan", "new.lan,nas.lan")},
				Deletes: []syncer.ConfigEntry{entry("old.lan ,nas.lan", "old.lan,nas.lan")},
			},
		},
		{name: "hosts blank entries ignored", kind: hosts, primary: []string{"", "10.0.0.5 nas.lan"}, replica: []string{"10.0.0.5 nas.lan", "  "}},
		{name: "cname blank entries ignored", kind: cnames, primary: []string{"a.lan,b.lan", " "}, replica: []string{"", "a.lan,b.lan"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			primary, replica := onlyDefault(), onlyDefault()
			*configOf(&primary, tt.kind), *configOf(&replica, tt.kind) = cfg(tt.primary...), cfg(tt.replica...)
			got := syncer.Plan(primary, replica, all(true))
			gotPlan := got.CNAMEs
			if tt.kind == hosts {
				gotPlan = got.Hosts
			}
			checkPlan(t, tt.kind, gotPlan, tt.want)
			if n := got.Hosts.Len() + got.CNAMEs.Len(); n != tt.want.Len() {
				t.Errorf("want %d changes in all, got %d: %+v", tt.want.Len(), n, got)
			}
		})
	}
}

func TestPlan_EnvPinnedAndReadOnlySkip(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		mutate       func(primary, replica *syncer.Snapshot)
		disable      []syncer.Kind
		skipped      map[syncer.Kind]string
		hosts, cname [3]int
	}{
		{
			name:    "hosts env-pinned",
			mutate:  func(_, r *syncer.Snapshot) { r.Hosts.EnvVar = true },
			skipped: map[syncer.Kind]string{syncer.KindHosts: envHosts},
			cname:   [3]int{1, 0, 1},
		},
		{
			name:    "cnames env-pinned",
			mutate:  func(_, r *syncer.Snapshot) { r.CNAMEs.EnvVar = true },
			skipped: map[syncer.Kind]string{syncer.KindCNAMEs: envCNAMEs},
			hosts:   [3]int{1, 0, 1},
		},
		{
			name:    "read-only",
			mutate:  func(_, r *syncer.Snapshot) { r.ReadOnly = true },
			skipped: map[syncer.Kind]string{syncer.KindHosts: readOnly, syncer.KindCNAMEs: readOnly},
		},
		{
			name:    "read-only wins over env-pinned",
			mutate:  func(_, r *syncer.Snapshot) { r.ReadOnly, r.Hosts.EnvVar, r.CNAMEs.EnvVar = true, true, true },
			skipped: map[syncer.Kind]string{syncer.KindHosts: readOnly, syncer.KindCNAMEs: readOnly},
		},
		{
			name:   "env-pinned primary is synced",
			mutate: func(p, _ *syncer.Snapshot) { p.Hosts.EnvVar, p.CNAMEs.EnvVar = true, true },
			hosts:  [3]int{1, 0, 1},
			cname:  [3]int{1, 0, 1},
		},
		{
			name:    "disabled kind is not reported",
			mutate:  func(_, r *syncer.Snapshot) { r.ReadOnly = true },
			disable: []syncer.Kind{syncer.KindHosts, syncer.KindCNAMEs},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			primary, replica := fixture(), fixture()
			replica.Hosts, replica.CNAMEs = cfg("10.0.0.9 other.lan"), cfg("x.lan,other.lan")
			tt.mutate(&primary, &replica)
			got := syncer.Plan(primary, replica, without(all(true), tt.disable...))
			if !maps.Equal(got.Skipped, tt.skipped) {
				t.Errorf("skipped = %v, want %v", got.Skipped, tt.skipped)
			}
			if h, c := counts(got, syncer.KindHosts), counts(got, syncer.KindCNAMEs); h != tt.hosts || c != tt.cname {
				t.Errorf("hosts %v, cnames %v; want %v, %v", h, c, tt.hosts, tt.cname)
			}
			if len(got.Guarded) != 0 {
				t.Errorf("guarded = %v, want none", got.Guarded)
			}
		})
	}
}

func TestPlan_DisabledKindsEmpty(t *testing.T) {
	t.Parallel()
	other := syncer.Snapshot{
		Groups:  []pihole.Group{grp(0, "Default"), grp(5, "other")},
		Domains: []pihole.Domain{dom(allow, exact, "other.example", 5)},
		AdLists: []pihole.AdList{adlist(allowList, "https://lists.example/other.txt", 5)},
		Clients: []pihole.ClientEntry{client("10.0.0.99", 5)},
		Hosts:   cfg("10.0.0.9 other.lan"),
		CNAMEs:  cfg("x.lan,other.lan"),
	}
	pinned := fixture()
	pinned.ReadOnly = true
	scenarios := []struct {
		name             string
		primary, replica syncer.Snapshot
	}{
		{"every kind differs", fixture(), other},
		{"empty primary, read-only replica", onlyDefault(), pinned},
	}
	for _, sc := range scenarios {
		for _, kind := range syncer.AllKinds {
			t.Run(sc.name+"/"+string(kind), func(t *testing.T) {
				t.Parallel()
				if on := syncer.Plan(sc.primary, sc.replica, all(true)); counts(on, kind) == [3]int{} && on.Guarded[kind] == 0 && on.Skipped[kind] == "" {
					t.Fatalf("scenario does not exercise %s", kind)
				}
				got := syncer.Plan(sc.primary, sc.replica, without(all(true), kind))
				_, guarded := got.Guarded[kind]
				_, skipped := got.Skipped[kind]
				if counts(got, kind) != [3]int{} || guarded || skipped {
					t.Errorf("disabled %s: changes %v, guarded %v, skipped %v", kind, counts(got, kind), guarded, skipped)
				}
			})
		}
	}
	t.Run("no kinds", func(t *testing.T) {
		t.Parallel()
		got := syncer.Plan(fixture(), other, syncer.PlanOptions{Prune: true})
		if !got.Empty() || len(got.Warnings)+len(got.Kept)+len(got.Guarded)+len(got.Skipped) > 0 {
			t.Errorf("want nothing at all, got %+v", got)
		}
	})
}

// With group sync off the replica's groups are its own. A synced domain's membership is the
// primary's, mapped by name onto the groups the replica has (a name it lacks is dropped with a
// warning), plus the replica's own memberships in groups the primary does not have.
func TestPlan_GroupsDisabledFiltersMembership(t *testing.T) {
	t.Parallel()
	// Domains only: TestPlan_GroupsDisabledKeepsLocalMemberships covers adlists and clients.
	opts := without(all(true), syncer.KindGroups, syncer.KindAdLists, syncer.KindClients)
	t.Run("primary groups missing on the replica are left out", func(t *testing.T) {
		t.Parallel()
		primary := fixture()
		primary.Groups = append(primary.Groups, grp(2, "guests"))
		primary.Domains = append(primary.Domains, dom(allow, exact, "games.example", 1, 2))
		replica := fixture()
		replica.Groups = []pihole.Group{grp(0, "Default")}
		replica.Domains = nil

		got := syncer.Plan(primary, replica, opts)
		checkPlan(t, syncer.KindDomains, got.Domains, diff.Plan[syncer.DomainItem]{Adds: []syncer.DomainItem{
			item(allow, exact, "games.example"),
			item(allow, regex, `^ok\.`, "Default"),
			item(deny, exact, "ads.example", "Default"),
		}})
		wantWarnings := []string{
			`group sync is disabled and group "guests" does not exist on the replica: it is left out of domain memberships`,
			`group sync is disabled and group "kids" does not exist on the replica: it is left out of domain memberships`,
		}
		if !slices.Equal(got.Warnings, wantWarnings) {
			t.Errorf("warnings = %q, want %q", got.Warnings, wantWarnings)
		}

		replica.Domains = []pihole.Domain{dom(deny, exact, "ads.example", 0), dom(allow, regex, `^ok\.`, 0), dom(allow, exact, "games.example")}
		if again := syncer.Plan(primary, replica, opts); !again.Empty() {
			t.Errorf("second plan on the synced replica: want empty, got %+v", again)
		}
	})
	t.Run("replica-only memberships survive", func(t *testing.T) {
		t.Parallel()
		primary := fixture()
		primary.Groups = append(primary.Groups, grp(2, "guests"))
		replica := fixture()
		// local exists only on the replica, so the replica's memberships in it stay. guests exists
		// on both and the primary's ads.example is not in it, so that membership goes. kids is on
		// both and the primary's ads.example is in it.
		replica.Groups = append(replica.Groups, grp(7, "local"), grp(8, "guests"))
		replica.Domains = []pihole.Domain{dom(deny, exact, "ads.example", 0, 1, 7, 8), dom(allow, regex, `^ok\.`, 0, 7)}

		got := syncer.Plan(primary, replica, opts)
		checkPlan(t, syncer.KindDomains, got.Domains, diff.Plan[syncer.DomainItem]{Updates: []diff.Update[syncer.DomainItem]{{
			Old: item(deny, exact, "ads.example", "Default", "guests", "kids", "local"),
			New: item(deny, exact, "ads.example", "Default", "kids", "local"),
		}}})
		if len(got.Warnings) > 0 {
			t.Errorf("warnings = %q, want none", got.Warnings)
		}

		replica.Domains[0].Groups = []int{0, 1, 7}
		if again := syncer.Plan(primary, replica, opts); !again.Empty() {
			t.Errorf("second plan on the synced replica: want empty, got %+v", again)
		}
	})
}

func TestPlan_EmptyPrimaryGuard(t *testing.T) {
	t.Parallel()
	emptied := func(mutate func(*syncer.Snapshot)) syncer.Snapshot { s := fixture(); mutate(&s); return s }
	defaultOnly := emptied(func(s *syncer.Snapshot) {
		s.Groups = s.Groups[:1]
		s.Domains[0].Groups, s.AdLists[0].Groups, s.Clients[0].Groups = []int{0}, []int{0}, nil
	})
	// withOld has a replica-only group that nothing references, so group protection cannot keep it:
	// only the guard can stop its delete. (kids is listed by a surviving domain and would be kept.)
	withOld := emptied(func(s *syncer.Snapshot) { s.Groups = append(s.Groups, grp(4, "old")) })
	pruneAll := all(true)
	pruneAll.AllowEmptyPrimary = true
	tests := []struct {
		name             string
		primary, replica syncer.Snapshot
		opts             syncer.PlanOptions
		guarded          map[syncer.Kind]int
		deletes          map[syncer.Kind]int
	}{
		{name: "groups: only Default", primary: defaultOnly, replica: withOld, opts: all(true), guarded: map[syncer.Kind]int{syncer.KindGroups: 2}},
		{name: "groups: none at all", primary: emptied(func(s *syncer.Snapshot) { s.Groups = nil }), replica: withOld, opts: without(all(true), syncer.KindDomains), guarded: map[syncer.Kind]int{syncer.KindGroups: 2}},
		{name: "domains", primary: emptied(func(s *syncer.Snapshot) { s.Domains = nil }), replica: fixture(), opts: all(true), guarded: map[syncer.Kind]int{syncer.KindDomains: 2}},
		{name: "hosts", primary: emptied(func(s *syncer.Snapshot) { s.Hosts = cfg() }), replica: fixture(), opts: all(true), guarded: map[syncer.Kind]int{syncer.KindHosts: 1}},
		{name: "cnames", primary: emptied(func(s *syncer.Snapshot) { s.CNAMEs = cfg() }), replica: fixture(), opts: all(true), guarded: map[syncer.Kind]int{syncer.KindCNAMEs: 1}},
		{name: "adlists", primary: emptied(func(s *syncer.Snapshot) { s.AdLists = nil }), replica: fixture(), opts: all(true), guarded: map[syncer.Kind]int{syncer.KindAdLists: 1}},
		{name: "clients", primary: emptied(func(s *syncer.Snapshot) { s.Clients = nil }), replica: fixture(), opts: all(true), guarded: map[syncer.Kind]int{syncer.KindClients: 1}},
		{
			name: "adlists and clients: allowEmptyPrimary overrides", primary: emptied(func(s *syncer.Snapshot) { s.AdLists, s.Clients = nil, nil }),
			replica: fixture(), opts: pruneAll, deletes: map[syncer.Kind]int{syncer.KindAdLists: 1, syncer.KindClients: 1},
		},
		{
			name: "every kind", primary: onlyDefault(), replica: withOld, opts: all(true),
			guarded: map[syncer.Kind]int{
				syncer.KindGroups: 2, syncer.KindDomains: 2, syncer.KindHosts: 1, syncer.KindCNAMEs: 1, syncer.KindAdLists: 1, syncer.KindClients: 1,
			},
		},
		{
			name: "other kinds still prune", primary: emptied(func(s *syncer.Snapshot) { s.Domains = nil; s.Hosts = cfg("10.0.0.6 new.lan") }), replica: fixture(), opts: all(true),
			guarded: map[syncer.Kind]int{syncer.KindDomains: 2}, deletes: map[syncer.Kind]int{syncer.KindHosts: 1},
		},
		{
			name: "allowEmptyPrimary overrides", primary: onlyDefault(), replica: withOld, opts: pruneAll,
			deletes: map[syncer.Kind]int{
				syncer.KindGroups: 2, syncer.KindDomains: 2, syncer.KindHosts: 1, syncer.KindCNAMEs: 1, syncer.KindAdLists: 1, syncer.KindClients: 1,
			},
		},
		{name: "prune off", primary: onlyDefault(), replica: withOld, opts: all(false)},
		{name: "replica empty too", primary: onlyDefault(), replica: onlyDefault(), opts: all(true)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := syncer.Plan(tt.primary, tt.replica, tt.opts)
			if !maps.Equal(got.Guarded, tt.guarded) {
				t.Errorf("guarded = %v, want %v", got.Guarded, tt.guarded)
			}
			for _, kind := range syncer.AllKinds {
				if n := counts(got, kind)[2]; n != tt.deletes[kind] {
					t.Errorf("%s deletes = %d, want %d", kind, n, tt.deletes[kind])
				}
			}
		})
	}
}

func TestPlan_GuardedOnlyPlanIsEmpty(t *testing.T) {
	t.Parallel()
	got := syncer.Plan(onlyDefault(), fixture(), all(true))
	if !got.Empty() || len(got.Guarded) != len(syncer.AllKinds) {
		t.Errorf("want an empty plan with every kind guarded, got %+v", got)
	}
}

func TestPlan_UnknownGroupIDWarns(t *testing.T) {
	t.Parallel()
	primary, replica := fixture(), fixture()
	primary.Domains[0].Groups = []int{0, 42, 1, 42}
	primary.Domains = append(primary.Domains, dom(allow, exact, "games.example", 43, 42))
	replica.Domains[0].Groups = []int{0, 1, 99}

	got := syncer.Plan(primary, replica, all(true))
	checkPlan(t, syncer.KindDomains, got.Domains, diff.Plan[syncer.DomainItem]{
		Adds: []syncer.DomainItem{item(allow, exact, "games.example")},
	})
	want := []string{
		"primary domain deny/exact ads.example references unknown group id 42",
		"primary domain allow/exact games.example references unknown group id 42",
		"primary domain allow/exact games.example references unknown group id 43",
	}
	if !slices.Equal(got.Warnings, want) {
		t.Errorf("warnings = %q, want %q", got.Warnings, want)
	}
}

// Plan runs once per replica against one primary snapshot, concurrently, so it must leave its
// inputs exactly as it found them.
func TestPlan_DoesNotModifyInputs(t *testing.T) {
	t.Parallel()
	inputs := func() (primary, replica syncer.Snapshot) {
		primary, replica = fixture(), fixture()
		primary.Domains[0].Groups = []int{42, 1, 0, 1}
		primary.Hosts = cfg("10.0.0.6  New.lan", "10.0.0.5 nas.lan")
		primary.AdLists[0].Groups = []int{1, 42, 0, 1}
		primary.Clients = []pihole.ClientEntry{client("AA:BB:CC:DD:EE:FF", 1, 42, 1)}
		replica.Groups = append(replica.Groups, grp(9, "local"), grp(8, "unused"))
		replica.Domains[0].Groups = []int{9, 1, 0, 1}
		replica.CNAMEs = cfg("B.lan, a.lan", "www.lan,nas.lan")
		replica.AdLists = append(replica.AdLists, adlist(allowList, "https://lists.example/a.txt", 9, 0, 9))
		replica.AdLists[0].Groups = []int{9, 1}
		replica.Clients = append(replica.Clients, client("10.0.0.20", 9, 1))
		return primary, replica
	}
	primary, replica := inputs()
	for _, opts := range []syncer.PlanOptions{all(true), without(all(true), syncer.KindGroups)} {
		if got := syncer.Plan(primary, replica, opts); got.Empty() {
			t.Fatalf("want changes to plan, got none: %+v", got)
		}
	}
	wantPrimary, wantReplica := inputs()
	if !reflect.DeepEqual(primary, wantPrimary) || !reflect.DeepEqual(replica, wantReplica) {
		t.Errorf("Plan modified its inputs:\n primary %+v\n replica %+v", primary, replica)
	}
}
