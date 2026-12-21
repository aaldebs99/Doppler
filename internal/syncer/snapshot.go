package syncer

import (
	"github.com/aaldebs99/doppler/internal/diff"
	"github.com/aaldebs99/doppler/internal/pihole"
)

// Snapshot is everything Doppler reads from one Pi-hole before planning.
type Snapshot struct {
	Groups   []pihole.Group
	Domains  []pihole.Domain
	Hosts    pihole.ConfigArray
	CNAMEs   pihole.ConfigArray
	ReadOnly bool
	AdLists  []pihole.AdList
	Clients  []pihole.ClientEntry
}

// GroupItem is a group as compared across instances: by name, never by ID.
type GroupItem struct {
	Name    string
	Comment string
	Enabled bool
}

// DomainItem is a domain entry as compared across instances. Groups holds the sorted,
// de-duplicated names of the groups the entry belongs to, because group IDs differ per instance.
type DomainItem struct {
	Type    pihole.ListType
	Kind    pihole.MatchKind
	Domain  string
	Comment string
	Enabled bool
	Groups  []string
}

// AdListItem is an adlist as compared across instances. Groups holds the sorted, de-duplicated
// names of its groups, as for DomainItem.
type AdListItem struct {
	Type    pihole.AdListType
	Address string
	Comment string
	Enabled bool
	Groups  []string
}

// ClientItem is a client as compared across instances. Client is the identifier exactly as read
// (an IP, a CIDR, a MAC, a hostname or an interface); Groups holds the sorted, de-duplicated names
// of its groups, as for DomainItem.
type ClientItem struct {
	Client  string
	Comment string
	Groups  []string
}

// ConfigEntry is one dns.hosts or dns.cnameRecords entry. Raw is the exact string as read, which
// is what a delete on the replica or an add from the primary must send; Key is its normalised form.
type ConfigEntry struct {
	Raw string
	Key string
}

// KeptGroup is a replica-only group that prune left in place because the replica still uses it,
// with the number of adlists, clients and domains that still reference it once the plan is
// applied (as they are now, for a kind that is not synced).
type KeptGroup struct {
	Name    string `json:"name"`
	AdLists int    `json:"adLists"`
	Clients int    `json:"clients"`
	Domains int    `json:"domains"`
}

// PlanOptions selects the kinds to plan and how replica-only entries are treated.
type PlanOptions struct {
	// Kinds enables each kind; a missing kind is disabled.
	Kinds map[Kind]bool
	// Prune deletes replica entries the primary does not have.
	Prune bool
	// AllowEmptyPrimary lets Prune empty a kind on the replica when the primary has none of it.
	AllowEmptyPrimary bool
}

// ReplicaPlan is every change one replica needs, per kind, plus what planning decided not to do.
type ReplicaPlan struct {
	Groups  diff.Plan[GroupItem]
	Domains diff.Plan[DomainItem]
	AdLists diff.Plan[AdListItem]
	Clients diff.Plan[ClientItem]
	Hosts   diff.Plan[ConfigEntry]
	CNAMEs  diff.Plan[ConfigEntry]
	// Kept lists the replica-only groups that prune kept because they are still referenced,
	// sorted by name.
	Kept []KeptGroup
	// Guarded maps a kind to the replica's entry count whose prune the empty-primary guard blocked.
	Guarded map[Kind]int
	// Skipped maps a kind to the reason it was not planned at all (env-pinned, read-only).
	Skipped map[Kind]string
	// Warnings are problems in the input that planning worked around.
	Warnings []string
}

// Empty reports whether the plan makes no writes. Warnings, kept groups, guards and skipped kinds
// are not writes.
func (p ReplicaPlan) Empty() bool {
	return p.Groups.Empty() && p.Domains.Empty() && p.AdLists.Empty() && p.Clients.Empty() &&
		p.Hosts.Empty() && p.CNAMEs.Empty()
}
