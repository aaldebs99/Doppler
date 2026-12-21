// Package syncer plans and applies the changes that bring each Pi-hole replica in line with the
// primary. The package is not called sync so that it never shadows the standard library.
package syncer

import "github.com/aaldebs99/doppler/internal/pihole"

// Kind names one category of synced data.
type Kind string

// The kinds Doppler syncs. The values match the keys of the `sync` config block.
const (
	KindGroups  Kind = "groups"
	KindDomains Kind = "domains"
	KindHosts   Kind = "dnsHosts"
	KindCNAMEs  Kind = "cnames"
	KindAdLists Kind = "adlists"
	KindClients Kind = "clients"
)

// AllKinds lists every kind, groups first because domains, adlists and clients refer to them.
var AllKinds = []Kind{KindGroups, KindDomains, KindHosts, KindCNAMEs, KindAdLists, KindClients}

// skipReadOnly is the Skipped reason for both config kinds on a replica with misc.readOnly set.
const skipReadOnly = "read-only: misc.readOnly is true"

// configKind describes a kind that lives in a Pi-hole config array.
type configKind struct {
	kind Kind
	// key normalises an entry, so that cosmetic differences are no change.
	key func(string) string
	// pinned is the Skipped reason when the replica pins the array through an FTLCONF variable.
	pinned string
}

var (
	hostsKind  = configKind{KindHosts, HostKey, "env-pinned: dns.hosts is set via FTLCONF environment variable"}
	cnamesKind = configKind{KindCNAMEs, CNAMEKey, "env-pinned: dns.cnameRecords is set via FTLCONF environment variable"}
)

// skipReason says why the kind cannot be written on a replica, or "" when it can.
func (c configKind) skipReason(replica pihole.ConfigArray, readOnly bool) string {
	switch {
	case readOnly:
		return skipReadOnly
	case replica.EnvVar:
		return c.pinned
	}
	return ""
}
