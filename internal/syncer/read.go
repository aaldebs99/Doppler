package syncer

import (
	"context"
	"fmt"
	"time"

	"github.com/aaldebs99/doppler/internal/pihole"
)

// logoutTimeout bounds the logout that ends every session. Pi-hole caps concurrent API sessions,
// so a logout still runs when the run's context is already cancelled.
const logoutTimeout = 5 * time.Second

// reads selects what to read from one Pi-hole: only what the enabled kinds need.
type reads struct {
	groups, domains, adLists, clients, hosts, cnames, readOnly bool
}

// lists says whether any kind whose entries name their groups by ID is enabled: those need the
// groups too.
func lists(k map[Kind]bool) bool { return k[KindDomains] || k[KindAdLists] || k[KindClients] }

// primaryReads is what the plan needs from the primary.
func primaryReads(opts PlanOptions) reads {
	k := opts.Kinds
	return reads{
		groups:  k[KindGroups] || lists(k),
		domains: k[KindDomains],
		adLists: k[KindAdLists],
		clients: k[KindClients],
		hosts:   k[KindHosts],
		cnames:  k[KindCNAMEs],
	}
}

// replicaReads is what the plan needs from a replica. Pruning groups needs everything that may
// still use a group, synced or not: domains, adlists and clients.
func replicaReads(opts PlanOptions) reads {
	k := opts.Kinds
	protect := k[KindGroups] && opts.Prune
	return reads{
		groups:   k[KindGroups] || lists(k),
		domains:  k[KindDomains] || protect,
		adLists:  k[KindAdLists] || protect,
		clients:  k[KindClients] || protect,
		hosts:    k[KindHosts],
		cnames:   k[KindCNAMEs],
		readOnly: k[KindHosts] || k[KindCNAMEs],
	}
}

// readSnapshot reads what rs selects, stopping at the first failure, which it names by step.
func readSnapshot(ctx context.Context, c Client, rs reads, url string) (Snapshot, error) {
	var s Snapshot
	steps := []struct {
		name string
		on   bool
		read func() error
	}{
		{"groups", rs.groups, func() (err error) { s.Groups, err = c.Groups(ctx); return err }},
		{"domains", rs.domains, func() (err error) { s.Domains, err = c.Domains(ctx); return err }},
		{"dns.hosts", rs.hosts, func() (err error) { s.Hosts, err = c.ConfigArray(ctx, pihole.PathDNSHosts); return err }},
		{"dns.cnameRecords", rs.cnames, func() (err error) {
			s.CNAMEs, err = c.ConfigArray(ctx, pihole.PathCNAMERecords)
			return err
		}},
		{"misc.readOnly", rs.readOnly, func() (err error) { s.ReadOnly, err = c.ConfigReadOnly(ctx); return err }},
		{"adlists", rs.adLists, func() (err error) { s.AdLists, err = c.AdLists(ctx); return err }},
		{"clients", rs.clients, func() (err error) { s.Clients, err = c.Clients(ctx); return err }},
	}
	for _, step := range steps {
		if !step.on {
			continue
		}
		if err := step.read(); err != nil {
			return Snapshot{}, fmt.Errorf("read %s on %s: %w", step.name, url, err)
		}
	}
	return s, nil
}

// readPrimary logs in to the primary, reads what the plan needs and logs out. A logout failure
// is only logged: the snapshot is complete by then.
func (s *Syncer) readPrimary(ctx context.Context) (Snapshot, error) {
	url := s.cfg.Primary.URL
	c, err := s.factory(s.cfg.Primary)
	if err != nil {
		return Snapshot{}, fmt.Errorf("create client for %s: %w", url, err)
	}
	log := s.log.With("primary", url)
	defer func() {
		if err := logout(ctx, c); err != nil {
			log.Warn("logout failed", "err", err)
		}
	}()
	if err := c.Login(ctx); err != nil {
		return Snapshot{}, fmt.Errorf("login on %s: %w", url, err)
	}
	return readSnapshot(ctx, c, primaryReads(s.opts), url)
}

// logout ends the session on its own short deadline, even when ctx is already cancelled.
func logout(ctx context.Context, c Client) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), logoutTimeout)
	defer cancel()
	return c.Logout(ctx)
}
