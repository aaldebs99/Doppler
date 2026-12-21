package syncer

import (
	"fmt"
	"maps"
	"slices"

	"github.com/aaldebs99/doppler/internal/diff"
	"github.com/aaldebs99/doppler/internal/pihole"
)

// listKind describes a kind whose entries belong to groups: domains, adlists and clients. E is an
// entry as Pi-hole lists it, with group IDs; T is the item compared across instances, with group
// names, because group IDs differ per instance.
type listKind[E, T any] struct {
	kind Kind
	// noun names one entry in warnings.
	noun string
	// ids is an entry's group IDs.
	ids func(E) []int
	// item builds the item of an entry from its group names.
	item func(E, []string) T
	// key matches items across instances, and same says whether two matched items are equal.
	key  func(T) string
	same func(a, b T) bool
	// name names an item in warnings, logs and errors.
	name func(T) string
	// groups points at an item's group names.
	groups func(*T) *[]string
}

var (
	domainsKind = listKind[pihole.Domain, DomainItem]{
		kind: KindDomains, noun: "domain",
		ids:  func(d pihole.Domain) []int { return d.Groups },
		item: domainItem, key: domainKey, same: sameDomain, name: domainName,
		groups: func(d *DomainItem) *[]string { return &d.Groups },
	}
	adListsKind = listKind[pihole.AdList, AdListItem]{
		kind: KindAdLists, noun: "adlist",
		ids:  func(l pihole.AdList) []int { return l.Groups },
		item: adListItem, key: adListKey, same: sameAdList, name: adListName,
		groups: func(l *AdListItem) *[]string { return &l.Groups },
	}
	clientsKind = listKind[pihole.ClientEntry, ClientItem]{
		kind: KindClients, noun: "client",
		ids:  func(c pihole.ClientEntry) []int { return c.Groups },
		item: clientItem, key: clientKey, same: sameClient, name: clientName,
		groups: func(c *ClientItem) *[]string { return &c.Groups },
	}
)

func domainName(d DomainItem) string { return fmt.Sprintf("%s/%s %s", d.Type, d.Kind, d.Domain) }

// adListName names an adlist by its type and redacted address: user info or a query string in the
// address may carry a token. The exact address is what the planner compares and Pi-hole gets.
func adListName(a AdListItem) string { return string(a.Type) + " " + pihole.RedactAddress(a.Address) }

func clientName(c ClientItem) string { return c.Client }

// replicaLists is the replica's domains, adlists and clients as items. Planning a kind needs its
// own; protecting groups needs all three, synced or not.
type replicaLists struct {
	domains []DomainItem
	adLists []AdListItem
	clients []ClientItem
}

func replicaListsOf(replica Snapshot) replicaLists {
	return replicaLists{
		domains: domainsKind.replicaItems(replica.Domains, replica.Groups),
		adLists: adListsKind.replicaItems(replica.AdLists, replica.Groups),
		clients: clientsKind.replicaItems(replica.Clients, replica.Groups),
	}
}

// plan plans the kind: entries matched by key, group memberships compared by name. A disabled kind
// gets an empty plan.
func (k listKind[E, T]) plan(p *planner, primary []E, have []T, primaryGroups, replicaGroups []pihole.Group) diff.Plan[T] {
	if !p.opts.Kinds[k.kind] {
		return diff.Plan[T]{}
	}
	want := k.primaryItems(p, primary, primaryGroups, replicaGroups)
	if !p.opts.Kinds[KindGroups] {
		want = keepLocalMemberships(want, have, groupNameSet(primaryGroups), k.key, k.groups)
	}
	prune := p.prune(k.kind, len(want), len(have))
	return diff.Compute(want, have, k.key, k.same, prune)
}

// primaryItems turns the primary's entries into items, naming groups through the primary's
// groups; an ID that names no group is dropped with a warning. When groups are not synced, a name
// the replica lacks is dropped as well, with one warning per name: the replica could never hold
// that membership, so keeping it would plan the same update on every run. (keepLocalMemberships
// then adds the replica's own memberships.)
func (k listKind[E, T]) primaryItems(p *planner, entries []E, primaryGroups, replicaGroups []pihole.Group) []T {
	names := groupNamesByID(primaryGroups)
	filter := !p.opts.Kinds[KindGroups]
	onReplica := groupNameSet(replicaGroups)
	dropped := map[string]bool{}
	items := make([]T, 0, len(entries))
	for _, e := range entries {
		groups, unknown := resolveGroups(k.ids(e), names)
		if filter {
			groups = keepNames(groups, onReplica, dropped)
		}
		item := k.item(e, groups)
		for _, id := range unknown {
			p.warn("primary %s %s references unknown group id %d", k.noun, k.name(item), id)
		}
		items = append(items, item)
	}
	for _, name := range slices.Sorted(maps.Keys(dropped)) {
		p.warn("group sync is disabled and group %q does not exist on the replica: it is left out of %s memberships", name, k.noun)
	}
	return items
}

// replicaItems turns the replica's entries into items. A group ID the replica has no group for is
// dropped without a warning: no write could ever set it.
func (k listKind[E, T]) replicaItems(entries []E, groups []pihole.Group) []T {
	names := groupNamesByID(groups)
	items := make([]T, 0, len(entries))
	for _, e := range entries {
		resolved, _ := resolveGroups(k.ids(e), names)
		items = append(items, k.item(e, resolved))
	}
	return items
}

// keepLocalMemberships adds to each wanted item the replica's own memberships in groups the
// primary does not have. With group sync off the replica's groups are its own, so syncing an entry
// must not take it out of one; the primary still decides every group it knows. key matches the
// items and groups points at an item's group names.
func keepLocalMemberships[T any](want, have []T, onPrimary map[string]bool, key func(T) string, groups func(*T) *[]string) []T {
	local := make(map[string][]string, len(have))
	for _, h := range have {
		k := key(h)
		if _, seen := local[k]; seen {
			// Only a key's first occurrence is matched by diff.
			continue
		}
		var own []string
		for _, g := range *groups(&h) {
			if !onPrimary[g] {
				own = append(own, g)
			}
		}
		local[k] = own
	}
	out := make([]T, 0, len(want))
	for _, w := range want {
		names := groups(&w)
		merged := slices.Concat(*names, local[key(w)])
		slices.Sort(merged)
		*names = slices.Compact(merged)
		out = append(out, w)
	}
	return out
}

// usage counts, per group name, the replica's entries of the kind that list the group once plan is
// applied: an entry the plan updates by its new memberships, one it deletes not at all, and any
// other as it is now. A kind that is not synced has an empty plan, so its entries count as they
// are. Counting the old memberships of an updated entry would keep a group the same run is
// unlinking, so a group deleted on the primary would take two runs to go.
func (k listKind[E, T]) usage(have []T, plan diff.Plan[T]) map[string]int {
	updated := make(map[string][]string, len(plan.Updates))
	for _, u := range plan.Updates {
		updated[k.key(u.New)] = *k.groups(&u.New)
	}
	n := map[string]int{}
	for _, h := range surviving(have, plan.Deletes, k.key) {
		names := *k.groups(&h)
		if planned, ok := updated[k.key(h)]; ok {
			names = planned
			// diff updates a key's first occurrence only.
			delete(updated, k.key(h))
		}
		// An item's group names are de-duplicated, so each entry counts once per group.
		for _, name := range names {
			n[name]++
		}
	}
	return n
}

// surviving returns the items that deletes leaves in place. diff matches only the first occurrence
// of a key and deletes the rest, so per key the first (count - deleted) occurrences are the ones
// that stay.
func surviving[T any](have, deletes []T, key func(T) string) []T {
	left := make(map[string]int, len(have))
	for _, h := range have {
		left[key(h)]++
	}
	for _, d := range deletes {
		left[key(d)]--
	}
	var out []T
	for _, h := range have {
		if k := key(h); left[k] > 0 {
			left[k]--
			out = append(out, h)
		}
	}
	return out
}
