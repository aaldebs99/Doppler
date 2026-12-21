package syncer

import (
	"slices"
	"strings"

	"github.com/aaldebs99/doppler/internal/pihole"
)

// HostKey normalises a dns.hosts entry ("IP name [name...]"): lowercase, runs of whitespace
// collapsed to one space, no leading or trailing space. A blank entry gives "".
func HostKey(raw string) string {
	return strings.ToLower(strings.Join(strings.Fields(raw), " "))
}

// CNAMEKey normalises a dns.cnameRecords entry ("cname,target[,ttl]"): every comma-separated
// part trimmed and lowercased, joined by bare commas. A TTL stays part of the key, so "a,b,300" and
// "a,b" are different records. A blank entry gives "".
func CNAMEKey(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	parts := strings.Split(raw, ",")
	for i, p := range parts {
		// Lowercasing an all-digit TTL leaves it as it is, so every part can take the same path.
		parts[i] = strings.ToLower(strings.TrimSpace(p))
	}
	return strings.Join(parts, ",")
}

// configEntries keys each value of a config array, dropping blank ones.
func configEntries(values []string, key func(string) string) []ConfigEntry {
	out := make([]ConfigEntry, 0, len(values))
	for _, raw := range values {
		if k := key(raw); k != "" {
			out = append(out, ConfigEntry{Raw: raw, Key: k})
		}
	}
	return out
}

func configEntryKey(e ConfigEntry) string { return e.Key }

// sameConfigEntry is the equality of config entries: entries with one key are the same entry, so
// a config kind never has updates, only deletes of the replica's string and adds of the primary's.
func sameConfigEntry(ConfigEntry, ConfigEntry) bool { return true }

func groupItem(g pihole.Group) GroupItem {
	return GroupItem{Name: g.Name, Comment: g.Comment, Enabled: g.Enabled}
}

func groupKey(g GroupItem) string { return g.Name }

func sameGroup(a, b GroupItem) bool { return a == b }

func domainKey(d DomainItem) string { return string(d.Type) + "|" + string(d.Kind) + "|" + d.Domain }

func sameDomain(a, b DomainItem) bool {
	return a.Type == b.Type && a.Kind == b.Kind && a.Domain == b.Domain &&
		a.Comment == b.Comment && a.Enabled == b.Enabled && slices.Equal(a.Groups, b.Groups)
}

func domainItem(d pihole.Domain, groups []string) DomainItem {
	return DomainItem{Type: d.Type, Kind: d.Kind, Domain: d.Domain, Comment: d.Comment, Enabled: d.Enabled, Groups: groups}
}

func adListKey(a AdListItem) string { return string(a.Type) + "|" + a.Address }

// sameAdList compares what an adlist update changes; the type and the exact address are its key.
func sameAdList(a, b AdListItem) bool {
	return a.Comment == b.Comment && a.Enabled == b.Enabled && slices.Equal(a.Groups, b.Groups)
}

func adListItem(l pihole.AdList, groups []string) AdListItem {
	return AdListItem{Type: l.Type, Address: l.Address, Comment: l.Comment, Enabled: l.Enabled, Groups: groups}
}

// clientKey ignores case: Pi-hole stores a client's identifier as it was given, so the same MAC or
// hostname may be spelled differently on each instance.
func clientKey(c ClientItem) string { return strings.ToLower(c.Client) }

// sameClient compares what a client update changes; the identifier, up to case, is its key.
func sameClient(a, b ClientItem) bool {
	return a.Comment == b.Comment && slices.Equal(a.Groups, b.Groups)
}

func clientItem(c pihole.ClientEntry, groups []string) ClientItem {
	return ClientItem{Client: c.Client, Comment: c.Comment, Groups: groups}
}

// groupNamesByID maps each group's ID to its name.
func groupNamesByID(groups []pihole.Group) map[int]string {
	names := make(map[int]string, len(groups))
	for _, g := range groups {
		names[g.ID] = g.Name
	}
	return names
}

// resolveGroups turns group IDs into sorted, de-duplicated names. IDs with no name come back
// separately, sorted and de-duplicated. Neither result shares memory with ids.
func resolveGroups(ids []int, names map[int]string) (resolved []string, unknown []int) {
	for _, id := range ids {
		if name, ok := names[id]; ok {
			resolved = append(resolved, name)
		} else {
			unknown = append(unknown, id)
		}
	}
	slices.Sort(resolved)
	slices.Sort(unknown)
	return slices.Compact(resolved), slices.Compact(unknown)
}

// keepNames returns the names that are in present, adding every other name to dropped.
func keepNames(names []string, present, dropped map[string]bool) []string {
	var kept []string
	for _, n := range names {
		if present[n] {
			kept = append(kept, n)
		} else {
			dropped[n] = true
		}
	}
	return kept
}

// groupNameSet is the set of the groups' names.
func groupNameSet(groups []pihole.Group) map[string]bool {
	set := make(map[string]bool, len(groups))
	for _, g := range groups {
		set[g.Name] = true
	}
	return set
}
