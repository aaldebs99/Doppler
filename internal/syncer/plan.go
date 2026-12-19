package syncer

import (
	"fmt"
	"maps"
	"slices"

	"github.com/aaldebs99/doppler/internal/diff"
	"github.com/aaldebs99/doppler/internal/pihole"
)

// defaultGroupID is the ID of the Default group, which every Pi-hole has and nothing may delete.
const defaultGroupID = 0

// planner accumulates one replica's plan.
type planner struct {
	opts PlanOptions
	out  ReplicaPlan
}

// Plan works out every change that makes replica match primary. It is pure: it reads and writes
// nothing, and reports what it worked around in Warnings and what it declined to do in Kept,
// Guarded and Skipped. A disabled kind gets an empty plan and no entry anywhere.
func Plan(primary, replica Snapshot, opts PlanOptions) ReplicaPlan {
	p := planner{opts: opts, out: ReplicaPlan{Guarded: map[Kind]int{}, Skipped: map[Kind]string{}}}
	if opts.Kinds[KindGroups] {
		p.out.Groups = p.groups(primary.Groups, replica.Groups)
	}
	if opts.Kinds[KindDomains] {
		p.out.Domains = p.domains(primary, replica)
	}
	// After the domains: whether a domain still holds a group depends on the domain deletes.
	p.protectGroups(replica)
	p.out.Hosts = p.config(hostsKind, primary.Hosts, replica.Hosts, replica.ReadOnly)
	p.out.CNAMEs = p.config(cnamesKind, primary.CNAMEs, replica.CNAMEs, replica.ReadOnly)
	return p.out
}

func (p *planner) warn(format string, args ...any) {
	p.out.Warnings = append(p.out.Warnings, fmt.Sprintf(format, args...))
}

// prune says whether kind prunes. The empty-primary guard turns pruning off for a kind the primary
// has none of while the replica has some (a primary that lost its data but still answers), and
// records the replica's count so that the run can be failed.
func (p *planner) prune(kind Kind, primaryCount, replicaCount int) bool {
	switch {
	case !p.opts.Prune:
		return false
	case p.opts.AllowEmptyPrimary, primaryCount > 0, replicaCount == 0:
		return true
	}
	p.out.Guarded[kind] = replicaCount
	return false
}

// groups plans groups by name; IDs differ between instances. The Default group counts for neither
// side of the empty-primary guard and is never deleted, though it is updated like any other.
func (p *planner) groups(primary, replica []pihole.Group) diff.Plan[GroupItem] {
	prune := p.prune(KindGroups, countNonDefault(primary), countNonDefault(replica))
	plan := diff.Compute(groupItems(primary), groupItems(replica), groupKey, sameGroup, prune)
	defaults := map[string]bool{}
	for _, g := range replica {
		if g.ID == defaultGroupID {
			defaults[g.Name] = true
		}
	}
	plan.Deletes = slices.DeleteFunc(plan.Deletes, func(g GroupItem) bool { return defaults[g.Name] })
	return plan
}

func countNonDefault(groups []pihole.Group) int {
	n := 0
	for _, g := range groups {
		if g.ID != defaultGroupID {
			n++
		}
	}
	return n
}

func groupItems(groups []pihole.Group) []GroupItem {
	items := make([]GroupItem, 0, len(groups))
	for _, g := range groups {
		items = append(items, groupItem(g))
	}
	return items
}

// domains plans domain entries by (type, kind, domain), comparing group memberships by name.
func (p *planner) domains(primary, replica Snapshot) diff.Plan[DomainItem] {
	want := p.primaryDomains(primary, replica.Groups)
	have := replicaDomains(replica)
	if !p.opts.Kinds[KindGroups] {
		want = keepLocalMemberships(want, have, groupNameSet(primary.Groups))
	}
	prune := p.prune(KindDomains, len(want), len(have))
	return diff.Compute(want, have, domainKey, sameDomain, prune)
}

// keepLocalMemberships adds to each wanted domain the replica's own memberships in groups the
// primary does not have. With group sync off the replica's groups are its own, so syncing a
// domain must not take it out of one; the primary still decides every group it knows.
func keepLocalMemberships(want, have []DomainItem, onPrimary map[string]bool) []DomainItem {
	local := make(map[string][]string, len(have))
	for _, d := range have {
		k := domainKey(d)
		if _, seen := local[k]; seen {
			// Only a key's first occurrence is matched by diff.
			continue
		}
		var own []string
		for _, g := range d.Groups {
			if !onPrimary[g] {
				own = append(own, g)
			}
		}
		local[k] = own
	}
	out := make([]DomainItem, 0, len(want))
	for _, d := range want {
		groups := slices.Concat(d.Groups, local[domainKey(d)])
		slices.Sort(groups)
		d.Groups = slices.Compact(groups)
		out = append(out, d)
	}
	return out
}

// primaryDomains turns the primary's domains into items, naming groups through the primary's
// groups; an ID that names no group is dropped with a warning. When groups are not synced, a name
// the replica lacks is dropped as well, with one warning per name: the replica could never hold
// that membership, so keeping it would plan the same update on every run. (keepLocalMemberships
// then adds the replica's own memberships.)
func (p *planner) primaryDomains(primary Snapshot, replicaGroups []pihole.Group) []DomainItem {
	names := groupNamesByID(primary.Groups)
	filter := !p.opts.Kinds[KindGroups]
	onReplica := groupNameSet(replicaGroups)
	dropped := map[string]bool{}
	items := make([]DomainItem, 0, len(primary.Domains))
	for _, d := range primary.Domains {
		groups, unknown := resolveGroups(d.Groups, names)
		for _, id := range unknown {
			p.warn("primary domain %s/%s %s references unknown group id %d", d.Type, d.Kind, d.Domain, id)
		}
		if filter {
			groups = keepNames(groups, onReplica, dropped)
		}
		items = append(items, domainItem(d, groups))
	}
	for _, name := range slices.Sorted(maps.Keys(dropped)) {
		p.warn("group sync is disabled and group %q does not exist on the replica: it is left out of domain memberships", name)
	}
	return items
}

// replicaDomains turns the replica's domains into items. A group ID the replica has no group for
// is dropped without a warning: no write could ever set it.
func replicaDomains(replica Snapshot) []DomainItem {
	names := groupNamesByID(replica.Groups)
	items := make([]DomainItem, 0, len(replica.Domains))
	for _, d := range replica.Domains {
		groups, _ := resolveGroups(d.Groups, names)
		items = append(items, domainItem(d, groups))
	}
	return items
}

// config plans a config-array kind. Entries are matched by normalised key and never updated. A
// replica that pins the array through FTLCONF, or has misc.readOnly set, cannot take writes to it,
// so the kind is skipped there.
func (p *planner) config(c configKind, primary, replica pihole.ConfigArray, readOnly bool) diff.Plan[ConfigEntry] {
	if !p.opts.Kinds[c.kind] {
		return diff.Plan[ConfigEntry]{}
	}
	if reason := c.skipReason(replica, readOnly); reason != "" {
		p.out.Skipped[c.kind] = reason
		return diff.Plan[ConfigEntry]{}
	}
	want, have := configEntries(primary.Values, c.key), configEntries(replica.Values, c.key)
	prune := p.prune(c.kind, len(want), len(have))
	return diff.Compute(want, have, configEntryKey, sameConfigEntry, prune)
}

// protectGroups takes out of the group deletes every replica-only group the replica still uses
// once this plan is applied: listed by an adlist, a client, or a domain as the plan leaves it.
// Deleting it would silently unlink the replica's own adlists and clients. Each kept group is
// recorded with its use counts.
func (p *planner) protectGroups(replica Snapshot) {
	if len(p.out.Groups.Deletes) == 0 {
		return
	}
	ids := make(map[string]int, len(replica.Groups))
	for _, g := range replica.Groups {
		ids[g.Name] = g.ID
	}
	adLists := usage(replica.AdLists, func(l pihole.AdList) []int { return l.Groups })
	clients := usage(replica.Clients, func(c pihole.ClientEntry) []int { return c.Groups })
	domains := domainUsage(replica.Domains, p.out.Domains, ids)
	var deletes []GroupItem
	// Deletes are sorted by name, so Kept is too.
	for _, g := range p.out.Groups.Deletes {
		id := ids[g.Name]
		kept := KeptGroup{Name: g.Name, AdLists: adLists[id], Clients: clients[id], Domains: domains[id]}
		if kept.AdLists+kept.Clients+kept.Domains == 0 {
			deletes = append(deletes, g)
			continue
		}
		p.out.Kept = append(p.out.Kept, kept)
	}
	p.out.Groups.Deletes = deletes
}

// usage counts, per group ID, the entries that list it. An entry that lists an ID twice counts once.
func usage[T any](entries []T, groupsOf func(T) []int) map[int]int {
	n := map[int]int{}
	for _, e := range entries {
		ids := slices.Clone(groupsOf(e))
		slices.Sort(ids)
		for _, id := range slices.Compact(ids) {
			n[id]++
		}
	}
	return n
}

// domainUsage counts, per replica group ID, the replica's domains that list the group once plan is
// applied: a domain the plan updates by its new memberships, one it deletes not at all, and any
// other as it is now. Counting the old memberships of an updated domain would keep a group the
// same run is unlinking, so a group deleted on the primary would take two runs to go.
func domainUsage(domains []pihole.Domain, plan diff.Plan[DomainItem], ids map[string]int) map[int]int {
	updated := make(map[string][]int, len(plan.Updates))
	for _, u := range plan.Updates {
		var groups []int
		for _, name := range u.New.Groups {
			if id, ok := ids[name]; ok {
				groups = append(groups, id)
			}
		}
		updated[domainKey(u.New)] = groups
	}
	return usage(survivingDomains(domains, plan.Deletes), func(d pihole.Domain) []int {
		k := domainKeyOf(d.Type, d.Kind, d.Domain)
		groups, ok := updated[k]
		if !ok {
			return d.Groups
		}
		// diff updates a key's first occurrence only.
		delete(updated, k)
		return groups
	})
}

// survivingDomains returns the replica's domains that deletes leaves in place. diff matches only
// the first occurrence of a key and deletes the rest, so per key the first (count - deleted)
// occurrences are the ones that stay.
func survivingDomains(domains []pihole.Domain, deletes []DomainItem) []pihole.Domain {
	left := make(map[string]int, len(domains))
	for _, d := range domains {
		left[domainKeyOf(d.Type, d.Kind, d.Domain)]++
	}
	for _, d := range deletes {
		left[domainKey(d)]--
	}
	var out []pihole.Domain
	for _, d := range domains {
		if k := domainKeyOf(d.Type, d.Kind, d.Domain); left[k] > 0 {
			left[k]--
			out = append(out, d)
		}
	}
	return out
}
