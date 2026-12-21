package syncer_test

import (
	"slices"
	"testing"

	"github.com/aaldebs99/doppler/internal/diff"
	"github.com/aaldebs99/doppler/internal/pihole"
	"github.com/aaldebs99/doppler/internal/syncer"
)

// Adlists and clients compare by group name, like domains: the same entries on a replica whose
// groups have other IDs, listed in another order and with IDs repeated, are no change, with group
// sync on or off.
func TestPlan_AdListsAndClientsNoOpWhenEqual(t *testing.T) {
	t.Parallel()
	primary := syncer.Snapshot{
		Groups: []pihole.Group{grp(0, "Default"), grp(1, "kids"), grp(2, "guests")},
		AdLists: []pihole.AdList{
			adlist(blockList, "https://lists.example/hosts.txt", 0, 1),
			{Type: allowList, Address: "https://lists.example/ok.txt", Comment: "fine", Groups: []int{2}},
		},
		Clients: []pihole.ClientEntry{client("10.0.0.0/24", 1), {Client: "laptop.lan", Comment: "work", Groups: []int{0, 2}}},
	}
	replica := syncer.Snapshot{
		Groups: []pihole.Group{grp(0, "Default"), grp(7, "guests"), grp(8, "kids")},
		AdLists: []pihole.AdList{
			{Type: allowList, Address: "https://lists.example/ok.txt", Comment: "fine", Groups: []int{7, 7}},
			adlist(blockList, "https://lists.example/hosts.txt", 8, 0),
		},
		Clients: []pihole.ClientEntry{{Client: "laptop.lan", Comment: "work", Groups: []int{7, 0}}, client("10.0.0.0/24", 8)},
	}
	for _, prune := range []bool{false, true} {
		for _, opts := range []syncer.PlanOptions{all(prune), without(all(prune), syncer.KindGroups)} {
			got := syncer.Plan(primary, replica, opts)
			if !got.Empty() || len(got.Warnings)+len(got.Kept)+len(got.Guarded)+len(got.Skipped) > 0 {
				t.Errorf("prune=%v, groups=%v: want nothing to do, got %+v", prune, opts.Kinds[syncer.KindGroups], got)
			}
		}
	}
}

// An adlist's address is its identity exactly as written: URLs are case-sensitive past the host,
// and Pi-hole stores the address as given, so no normalisation may merge two of them.
func TestPlan_AdListKeyExact(t *testing.T) {
	t.Parallel()
	const query = "https://lists.example/hosts.txt?raw=1&x=%20y"
	replace := func(from, to string) diff.Plan[syncer.AdListItem] {
		return diff.Plan[syncer.AdListItem]{
			Adds:    []syncer.AdListItem{adlistItem(blockList, to, "Default")},
			Deletes: []syncer.AdListItem{adlistItem(blockList, from, "Default")},
		}
	}
	tests := []struct {
		name             string
		primary, replica string
		want             diff.Plan[syncer.AdListItem]
	}{
		{name: "query string and escapes", primary: query, replica: query},
		{name: "scheme and host case", primary: "HTTPS://Lists.example/a", replica: "https://lists.example/a", want: replace("https://lists.example/a", "HTTPS://Lists.example/a")},
		{name: "escape case", primary: query, replica: "https://lists.example/hosts.txt?raw=1&x=%20Y", want: replace("https://lists.example/hosts.txt?raw=1&x=%20Y", query)},
		{name: "trailing slash", primary: "https://lists.example/a/", replica: "https://lists.example/a", want: replace("https://lists.example/a", "https://lists.example/a/")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			primary, replica := onlyDefault(), onlyDefault()
			primary.AdLists = []pihole.AdList{adlist(blockList, tt.primary, 0)}
			replica.AdLists = []pihole.AdList{adlist(blockList, tt.replica, 0)}
			got := syncer.Plan(primary, replica, all(true))
			checkPlan(t, syncer.KindAdLists, got.AdLists, tt.want)
		})
	}
}

// Pi-hole keys adlists on (address, type), so moving one between allow and block is a delete of
// the old entry and an add of the new one.
func TestPlan_AdListTypeMoveIsDeleteAndAdd(t *testing.T) {
	t.Parallel()
	const address = "https://lists.example/hosts.txt"
	for _, tt := range []struct {
		name     string
		from, to pihole.AdListType
	}{
		{"allow to block", allowList, blockList},
		{"block to allow", blockList, allowList},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			primary, replica := onlyDefault(), onlyDefault()
			primary.AdLists = []pihole.AdList{adlist(tt.to, address, 0)}
			replica.AdLists = []pihole.AdList{adlist(tt.from, address, 0)}
			got := syncer.Plan(primary, replica, all(true))
			checkPlan(t, syncer.KindAdLists, got.AdLists, diff.Plan[syncer.AdListItem]{
				Adds:    []syncer.AdListItem{adlistItem(tt.to, address, "Default")},
				Deletes: []syncer.AdListItem{adlistItem(tt.from, address, "Default")},
			})
		})
	}
}

// Client identifiers that differ only in case are one client: a MAC or hostname written in another
// case must not be deleted and re-added on every run. An update addresses the replica's entry by
// its own identifier and carries the primary's fields.
func TestPlan_ClientKeyIgnoresCase(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, primary, replica string }{
		{"MAC", "AA:BB:CC:DD:EE:FF", "aa:bb:cc:dd:ee:ff"},
		{"hostname", "Laptop.LAN", "laptop.lan"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			primary, replica := fixture(), fixture()
			primary.Clients = []pihole.ClientEntry{client(tt.primary, 1)}
			replica.Clients = []pihole.ClientEntry{client(tt.replica, 1)}
			if got := syncer.Plan(primary, replica, all(true)); !got.Empty() {
				t.Errorf("same client in another case: want no change, got %+v", got)
			}

			primary.Clients[0].Comment = "laptop"
			got := syncer.Plan(primary, replica, all(true))
			checkPlan(t, syncer.KindClients, got.Clients, diff.Plan[syncer.ClientItem]{Updates: []diff.Update[syncer.ClientItem]{{
				Old: clientItem(tt.replica, "kids"),
				New: syncer.ClientItem{Client: tt.primary, Comment: "laptop", Groups: []string{"kids"}},
			}}})
		})
	}
}

// With group sync off the replica's groups are its own. A synced adlist or client gets the
// primary's memberships in the groups the replica has (a name it lacks is dropped with a warning),
// plus the replica's own memberships in groups the primary does not have, as a domain does.
func TestPlan_GroupsDisabledKeepsLocalMemberships(t *testing.T) {
	t.Parallel()
	const address = "https://lists.example/hosts.txt"
	opts := without(all(true), syncer.KindGroups)
	tests := []struct {
		name string
		// primary, replica and synced set the kind's entries: the primary's, the replica's, and the
		// replica's once the plan is applied.
		primary, replica, synced func(*syncer.Snapshot)
		check                    func(*testing.T, syncer.ReplicaPlan)
		warnings                 []string
	}{
		{
			name: "adlist",
			primary: func(s *syncer.Snapshot) {
				s.AdLists = []pihole.AdList{{Type: blockList, Address: address, Comment: "new", Groups: []int{0, 4}, Enabled: true}}
			},
			replica: func(s *syncer.Snapshot) {
				s.AdLists = []pihole.AdList{{Type: blockList, Address: address, Comment: "old", Groups: []int{2, 3}, Enabled: true}}
			},
			synced: func(s *syncer.Snapshot) {
				s.AdLists = []pihole.AdList{{Type: blockList, Address: address, Comment: "new", Groups: []int{0, 3}, Enabled: true}}
			},
			check: func(t *testing.T, got syncer.ReplicaPlan) {
				t.Helper()
				checkPlan(t, syncer.KindAdLists, got.AdLists, diff.Plan[syncer.AdListItem]{Updates: []diff.Update[syncer.AdListItem]{{
					Old: syncer.AdListItem{Type: blockList, Address: address, Comment: "old", Enabled: true, Groups: []string{"kids", "local"}},
					New: syncer.AdListItem{Type: blockList, Address: address, Comment: "new", Enabled: true, Groups: []string{"Default", "local"}},
				}}})
			},
			warnings: []string{`group sync is disabled and group "guests" does not exist on the replica: it is left out of adlist memberships`},
		},
		{
			name: "client",
			primary: func(s *syncer.Snapshot) {
				s.Clients = []pihole.ClientEntry{{Client: "AA:BB:CC:DD:EE:FF", Comment: "new", Groups: []int{0, 4}}}
			},
			replica: func(s *syncer.Snapshot) {
				s.Clients = []pihole.ClientEntry{{Client: "aa:bb:cc:dd:ee:ff", Comment: "old", Groups: []int{2, 3}}}
			},
			synced: func(s *syncer.Snapshot) {
				s.Clients = []pihole.ClientEntry{{Client: "aa:bb:cc:dd:ee:ff", Comment: "new", Groups: []int{0, 3}}}
			},
			check: func(t *testing.T, got syncer.ReplicaPlan) {
				t.Helper()
				checkPlan(t, syncer.KindClients, got.Clients, diff.Plan[syncer.ClientItem]{Updates: []diff.Update[syncer.ClientItem]{{
					Old: syncer.ClientItem{Client: "aa:bb:cc:dd:ee:ff", Comment: "old", Groups: []string{"kids", "local"}},
					New: syncer.ClientItem{Client: "AA:BB:CC:DD:EE:FF", Comment: "new", Groups: []string{"Default", "local"}},
				}}})
			},
			warnings: []string{`group sync is disabled and group "guests" does not exist on the replica: it is left out of client memberships`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// kids is on both sides and the primary's entry is not in it, so that membership goes.
			// local is only on the replica, so the replica's membership in it stays. guests is only
			// on the primary, so the replica cannot hold it.
			primary := syncer.Snapshot{Groups: []pihole.Group{grp(0, "Default"), grp(1, "kids"), grp(4, "guests")}}
			replica := syncer.Snapshot{Groups: []pihole.Group{grp(0, "Default"), grp(2, "kids"), grp(3, "local")}}
			tt.primary(&primary)
			tt.replica(&replica)
			got := syncer.Plan(primary, replica, opts)
			tt.check(t, got)
			wantStrings(t, "warnings", got.Warnings, tt.warnings)

			tt.synced(&replica)
			if again := syncer.Plan(primary, replica, opts); !again.Empty() {
				t.Errorf("second plan on the synced replica: want empty, got %+v", again)
			}
		})
	}
}

// A group the primary deleted together with its last adlist or client membership goes in the same
// run: protection counts the memberships the plan leaves, not the ones the replica has now.
func TestPlan_GroupDeletedWithItsLastAdListOrClientInOneRun(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		kind   syncer.Kind
		mutate func(*syncer.Snapshot)
		want   [3]int
	}{
		{"adlist updated out of the group", syncer.KindAdLists, func(s *syncer.Snapshot) { s.AdLists[0].Groups = []int{0, 1, 5} }, [3]int{0, 1, 0}},
		{"client updated out of the group", syncer.KindClients, func(s *syncer.Snapshot) { s.Clients[0].Groups = []int{1, 5} }, [3]int{0, 1, 0}},
		{
			"adlist deleted", syncer.KindAdLists,
			func(s *syncer.Snapshot) {
				s.AdLists = append(s.AdLists, adlist(blockList, "https://lists.example/old.txt", 5))
			},
			[3]int{0, 0, 1},
		},
		{"client deleted", syncer.KindClients, func(s *syncer.Snapshot) { s.Clients = append(s.Clients, client("10.0.0.99", 5)) }, [3]int{0, 0, 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			replica := fixture()
			replica.Groups = append(replica.Groups, grp(5, "old"))
			tt.mutate(&replica)
			got := syncer.Plan(fixture(), replica, all(true))
			if c := counts(got, tt.kind); c != tt.want {
				t.Errorf("%s changes = %v, want %v", tt.kind, c, tt.want)
			}
			if want := []syncer.GroupItem{gi("old")}; !slices.Equal(got.Groups.Deletes, want) {
				t.Errorf("group deletes = %+v, want %+v", got.Groups.Deletes, want)
			}
			if len(got.Kept) > 0 {
				t.Errorf("kept = %+v, want none", got.Kept)
			}
		})
	}
}

// An adlist or client whose kind is not synced is the replica's own, so it keeps its groups from
// being pruned, as before adlists and clients were synced. Once the kind is synced, the same
// replica-only entry is pruned in the same plan and no longer holds the group.
func TestPlan_UnsyncedAdListsStillProtectGroups(t *testing.T) {
	t.Parallel()
	localList := func(s *syncer.Snapshot) {
		s.AdLists = append(s.AdLists, adlist(blockList, "https://lists.example/local.txt", 9))
	}
	localClient := func(s *syncer.Snapshot) { s.Clients = append(s.Clients, client("10.0.0.99", 9)) }
	tests := []struct {
		name    string
		mutate  func(*syncer.Snapshot)
		disable []syncer.Kind
		deletes []syncer.GroupItem
		kept    []syncer.KeptGroup
	}{
		{name: "adlists off", mutate: localList, disable: []syncer.Kind{syncer.KindAdLists}, kept: []syncer.KeptGroup{{Name: "local", AdLists: 1}}},
		{name: "clients off", mutate: localClient, disable: []syncer.Kind{syncer.KindClients}, kept: []syncer.KeptGroup{{Name: "local", Clients: 1}}},
		{name: "adlists on", mutate: localList, deletes: []syncer.GroupItem{gi("local")}},
		{name: "clients on", mutate: localClient, deletes: []syncer.GroupItem{gi("local")}},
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
			for _, kind := range tt.disable {
				if c := counts(got, kind); c != [3]int{} {
					t.Errorf("disabled %s planned %v", kind, c)
				}
			}
		})
	}
}
