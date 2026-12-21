package syncer

import (
	"fmt"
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
	have := replicaListsOf(replica)
	p.out.Domains = domainsKind.plan(&p, primary.Domains, have.domains, primary.Groups, replica.Groups)
	p.out.AdLists = adListsKind.plan(&p, primary.AdLists, have.adLists, primary.Groups, replica.Groups)
	p.out.Clients = clientsKind.plan(&p, primary.Clients, have.clients, primary.Groups, replica.Groups)
	// After the lists: whether an entry still holds a group depends on the plan's updates and
	// deletes.
	p.protectGroups(have)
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
// once this plan is applied: listed by an adlist, a client or a domain as the plan leaves it.
// Deleting it would silently unlink the replica's own entries. An entry of a kind that is not
// synced is the replica's own, so it counts as it is. Each kept group is recorded with its use
// counts.
func (p *planner) protectGroups(have replicaLists) {
	if len(p.out.Groups.Deletes) == 0 {
		return
	}
	adLists := adListsKind.usage(have.adLists, p.out.AdLists)
	clients := clientsKind.usage(have.clients, p.out.Clients)
	domains := domainsKind.usage(have.domains, p.out.Domains)
	var deletes []GroupItem
	// Deletes are sorted by name, so Kept is too.
	for _, g := range p.out.Groups.Deletes {
		kept := KeptGroup{Name: g.Name, AdLists: adLists[g.Name], Clients: clients[g.Name], Domains: domains[g.Name]}
		if kept.AdLists+kept.Clients+kept.Domains == 0 {
			deletes = append(deletes, g)
			continue
		}
		p.out.Kept = append(p.out.Kept, kept)
	}
	p.out.Groups.Deletes = deletes
}
