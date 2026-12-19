package syncer

import (
	"context"
	"fmt"
	"slices"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/diff"
	"github.com/aaldebs99/doppler/internal/pihole"
)

// verb is what a write does to one item.
type verb string

const (
	verbAdd    verb = "add"
	verbUpdate verb = "update"
	verbDelete verb = "delete"
)

// restartPolicy says which writes of a config kind ask FTL to restart.
type restartPolicy string

const (
	// restartNever sends every write with ?restart=false.
	restartNever restartPolicy = "never"
	// restartLast sends the kind's last write with ?restart=true, so FTL restarts once, after
	// the last change is saved.
	restartLast restartPolicy = "last"
)

// cnamePolicy maps the configured CNAME policy to the restart flags of the CNAME writes.
func cnamePolicy(mode config.OnChange) restartPolicy {
	switch mode {
	case config.OnChangeRestart:
		return restartLast
	case config.OnChangeDefer:
		return restartNever
	}
	return restartNever
}

// write is one planned API write.
type write struct {
	kind Kind
	verb verb
	// item names the item in logs and errors.
	item string
	// config marks a config-array write: an app_sudo 403 or an env-pinned answer skips the rest of
	// its kind instead of stopping the replica.
	config bool
	// restart is the ?restart= flag of a config write.
	restart bool
	send    func(ctx context.Context, r *replicaRun) error
}

// writeSet is a plan's writes, grouped by the phases of the write order.
type writeSet struct {
	groups       []write // adds, then updates
	domains      []write // adds, updates, then deletes
	groupDeletes []write // after the domains, so no domain is left pointing at a deleted group
	hosts        []write // deletes, then adds, so a changed entry never collides with itself
	cnames       []write // the same; the last one may restart FTL
}

// all is every write, in the order they are sent.
func (ws writeSet) all() []write {
	return slices.Concat(ws.groups, ws.domains, ws.groupDeletes, ws.hosts, ws.cnames)
}

// schedule turns a plan into its writes.
func schedule(p ReplicaPlan, mode config.OnChange) writeSet {
	return writeSet{
		groups:       groupWrites(p.Groups),
		domains:      domainWrites(p.Domains),
		groupDeletes: groupDeletes(p.Groups.Deletes),
		hosts:        configWrites(KindHosts, pihole.PathDNSHosts, p.Hosts, restartNever),
		cnames:       configWrites(KindCNAMEs, pihole.PathCNAMERecords, p.CNAMEs, cnamePolicy(mode)),
	}
}

func groupInput(g GroupItem) pihole.GroupInput {
	return pihole.GroupInput{Name: g.Name, Comment: g.Comment, Enabled: g.Enabled}
}

func groupWrites(p diff.Plan[GroupItem]) []write {
	ws := make([]write, 0, len(p.Adds)+len(p.Updates))
	for _, g := range p.Adds {
		ws = append(ws, write{kind: KindGroups, verb: verbAdd, item: g.Name, send: func(ctx context.Context, r *replicaRun) error {
			return r.c.AddGroup(ctx, groupInput(g))
		}})
	}
	for _, u := range p.Updates {
		ws = append(ws, write{kind: KindGroups, verb: verbUpdate, item: u.Old.Name, send: func(ctx context.Context, r *replicaRun) error {
			return r.c.UpdateGroup(ctx, u.Old.Name, groupInput(u.New))
		}})
	}
	return ws
}

func groupDeletes(deletes []GroupItem) []write {
	ws := make([]write, 0, len(deletes))
	for _, g := range deletes {
		ws = append(ws, write{kind: KindGroups, verb: verbDelete, item: g.Name, send: func(ctx context.Context, r *replicaRun) error {
			return r.c.DeleteGroup(ctx, g.Name)
		}})
	}
	return ws
}

func domainName(d DomainItem) string { return fmt.Sprintf("%s/%s %s", d.Type, d.Kind, d.Domain) }

func domainWrites(p diff.Plan[DomainItem]) []write {
	ws := make([]write, 0, p.Len())
	for _, d := range p.Adds {
		ws = append(ws, write{kind: KindDomains, verb: verbAdd, item: domainName(d), send: func(ctx context.Context, r *replicaRun) error {
			in, err := r.domainInput(d)
			if err != nil {
				return err
			}
			return r.c.AddDomain(ctx, in)
		}})
	}
	for _, u := range p.Updates {
		ws = append(ws, write{kind: KindDomains, verb: verbUpdate, item: domainName(u.New), send: func(ctx context.Context, r *replicaRun) error {
			in, err := r.domainInput(u.New)
			if err != nil {
				return err
			}
			return r.c.UpdateDomain(ctx, in)
		}})
	}
	for _, d := range p.Deletes {
		ws = append(ws, write{kind: KindDomains, verb: verbDelete, item: domainName(d), send: func(ctx context.Context, r *replicaRun) error {
			return r.c.DeleteDomain(ctx, d.Type, d.Kind, d.Domain)
		}})
	}
	return ws
}

// configWrites sends the replica's exact strings to delete and the primary's to add, deletes
// first. Under restartLast the last write carries ?restart=true.
func configWrites(kind Kind, path pihole.ConfigPath, p diff.Plan[ConfigEntry], policy restartPolicy) []write {
	n := len(p.Deletes) + len(p.Adds)
	restartAt := -1
	switch policy {
	case restartLast:
		restartAt = n - 1
	case restartNever:
	}
	ws := make([]write, 0, n)
	for _, e := range p.Deletes {
		restart := len(ws) == restartAt
		ws = append(ws, write{
			kind: kind, verb: verbDelete, item: e.Raw, config: true, restart: restart,
			send: func(ctx context.Context, r *replicaRun) error {
				return r.c.DeleteConfigItem(ctx, path, e.Raw, restart)
			},
		})
	}
	for _, e := range p.Adds {
		restart := len(ws) == restartAt
		ws = append(ws, write{
			kind: kind, verb: verbAdd, item: e.Raw, config: true, restart: restart,
			send: func(ctx context.Context, r *replicaRun) error {
				return r.c.AddConfigItem(ctx, path, e.Raw, restart)
			},
		})
	}
	return ws
}

// apply sends the writes in the fixed order. The first failing write stops the replica, apart
// from a config kind the replica refuses to change, which only skips the rest of that kind.
func (r *replicaRun) apply(ctx context.Context, ws writeSet) {
	r.run(ctx, ws.groups)
	if r.rep.Counts[KindGroups].Added > 0 {
		r.refreshGroupIDs(ctx)
	}
	r.run(ctx, ws.domains)
	r.run(ctx, ws.groupDeletes)
	r.run(ctx, ws.hosts)
	r.cnames(ctx, ws.cnames)
}

// run sends ws in order until one fails. It returns how many went through and whether all of
// them did, the last one included.
func (r *replicaRun) run(ctx context.Context, ws []write) (sent int, all bool) {
	for _, w := range ws {
		if r.stopped {
			return sent, false
		}
		if err := w.send(ctx, r); err != nil {
			r.writeFailed(w, err)
			return sent, false
		}
		sent++
		r.count(w)
		r.log.Debug("wrote", "kind", w.kind, "op", w.verb, "item", w.item, "restart", w.restart)
	}
	return sent, sent > 0
}

// writeFailed records a failed write. A config write the replica refuses for its session
// (403 without app_sudo) or because FTLCONF pins the array is a warning; anything else is an
// error that stops every remaining write on the replica.
func (r *replicaRun) writeFailed(w write, err error) {
	switch {
	case w.config && pihole.IsForbidden(err):
		r.warn(fmt.Sprintf("%s skipped on %s: app password session cannot change config; set webserver.api.app_sudo=true on the replica", w.kind, r.url))
	case w.config && pihole.IsEnvPinned(err):
		r.warn(fmt.Sprintf("%s skipped on %s: set via FTLCONF environment variable", w.kind, r.url))
	default:
		r.stopped = true
		r.fail(fmt.Sprintf("%s %s %s on %s: %v", w.kind, w.verb, w.item, r.url, err))
	}
}

// refreshGroupIDs re-reads the replica's groups after group adds, for the IDs the new groups got.
func (r *replicaRun) refreshGroupIDs(ctx context.Context) {
	if r.stopped {
		return
	}
	groups, err := r.c.Groups(ctx)
	if err != nil {
		r.stopped = true
		r.fail(fmt.Sprintf("read groups on %s: %v", r.url, err))
		return
	}
	r.groupIDs = groupIDsByName(groups)
}

func groupIDsByName(groups []pihole.Group) map[string]int {
	ids := make(map[string]int, len(groups))
	for _, g := range groups {
		ids[g.Name] = g.ID
	}
	return ids
}

// domainInput is d with its group names turned into the replica's group IDs.
func (r *replicaRun) domainInput(d DomainItem) (pihole.DomainInput, error) {
	ids := make([]int, 0, len(d.Groups))
	for _, name := range d.Groups {
		id, ok := r.groupIDs[name]
		if !ok {
			return pihole.DomainInput{}, fmt.Errorf("group %q does not exist on the replica", name)
		}
		ids = append(ids, id)
	}
	return pihole.DomainInput{Domain: d.Domain, Type: d.Type, Kind: d.Kind, Comment: d.Comment, Groups: ids, Enabled: d.Enabled}, nil
}

// cnames sends the CNAME writes and settles the restart. FTL saves CNAMEs even with
// ?restart=false, so once any CNAME write went through, the change must be made live: by the last
// write's own restart, by one restartdns when that write did not go through, or, under defer, by
// whoever restarts FTL next.
func (r *replicaRun) cnames(ctx context.Context, ws []write) {
	sent, all := r.run(ctx, ws)
	switch r.s.cfg.Sync.CNAMEs.OnChange {
	case config.OnChangeRestart:
		r.settleRestart(ctx, sent, all)
	case config.OnChangeDefer:
		if sent > 0 {
			r.warn(fmt.Sprintf("%d CNAME changes pending FTL restart", sent))
		}
	}
}

// settleRestart makes the CNAME writes live under the restart policy. When the last write went
// through, FTL restarts on its own after answering it, which also makes live anything an earlier
// run left pending. When it did not but an earlier write did, restartdns stands in for it; if that
// fails too, the replica is marked pending from now, so the next run of this Syncer can tell
// whether FTL has restarted since.
func (r *replicaRun) settleRestart(ctx context.Context, sent int, all bool) {
	switch {
	case all:
		r.rep.Restarted = true
		r.rep.RestartPending = false
		r.s.clearPending(r.url)
	case sent > 0:
		if !r.restartDNS(ctx) {
			r.s.markPending(r.url)
		}
	}
}

// restartDNS restarts FTL with restartdns and says whether it did. A success clears any pending
// flag; a failure is an error that leaves the flag as it is.
func (r *replicaRun) restartDNS(ctx context.Context) bool {
	if err := r.c.RestartDNS(ctx); err != nil {
		r.rep.RestartPending = true
		r.fail(fmt.Sprintf("CNAME changes saved but FTL not restarted on %s; restart FTL there (e.g. 'pihole restartdns') "+
			"or enable webserver.api.allow_destructive — Doppler notices the restart on its next run", r.url), "err", err)
		return false
	}
	r.s.clearPending(r.url)
	r.rep.Restarted = true
	return true
}
