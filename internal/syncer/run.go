package syncer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/pihole"
)

// maxInFlight is how many replicas sync at once.
const maxInFlight = 4

// The oldest FTL a replica may run: v6.3 added ?restart=false to config writes.
const (
	minMajor = 6
	minMinor = 3
)

// Syncer runs syncs from the primary to every replica. It remembers, across runs, the replicas
// whose CNAME changes are saved but not yet live.
type Syncer struct {
	cfg     config.Config
	factory ClientFactory
	log     *slog.Logger
	opts    PlanOptions

	mu             sync.Mutex
	pendingRestart map[string]bool // by replica URL
}

// New builds a Syncer. A nil log discards everything.
func New(cfg config.Config, factory ClientFactory, log *slog.Logger) *Syncer {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	opts := PlanOptions{
		Kinds: map[Kind]bool{
			KindGroups:  cfg.Sync.Groups,
			KindDomains: cfg.Sync.Domains,
			KindHosts:   cfg.Sync.DNSHosts,
			KindCNAMEs:  cfg.Sync.CNAMEs.Enabled,
		},
		Prune:             cfg.Prune.Enabled,
		AllowEmptyPrimary: cfg.Prune.AllowEmptyPrimary,
	}
	return &Syncer{cfg: cfg, factory: factory, log: log, opts: opts, pendingRestart: map[string]bool{}}
}

// Run syncs once: it reads the primary, then syncs the replicas concurrently. If the primary cannot
// be read in full, no replica is even contacted, so a broken primary can never prune anything.
func (s *Syncer) Run(ctx context.Context) Report {
	rep := Report{Started: time.Now(), DryRun: s.cfg.DryRun, Replicas: []ReplicaReport{}}
	primary, err := s.readPrimary(ctx)
	if err != nil {
		rep.PrimaryError = err.Error()
		rep.Failed = true
		s.log.Error("cannot read the primary; no replica was touched", "err", err)
	} else {
		rep.Replicas = s.syncReplicas(ctx, primary)
	}
	for _, r := range rep.Replicas {
		rep.Failed = rep.Failed || len(r.Errors) > 0
	}
	rep.Finished = time.Now()
	return rep
}

// syncReplicas syncs every replica, at most maxInFlight at a time, and reports them in the
// configured order.
func (s *Syncer) syncReplicas(ctx context.Context, primary Snapshot) []ReplicaReport {
	out := make([]ReplicaReport, len(s.cfg.Replicas))
	slots := make(chan struct{}, maxInFlight)
	var wg sync.WaitGroup
	for i, inst := range s.cfg.Replicas {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			out[i] = s.syncReplica(ctx, inst, primary)
		})
	}
	wg.Wait()
	return out
}

// replicaRun is one replica's part of one run.
type replicaRun struct {
	s   *Syncer
	url string
	c   Client
	log *slog.Logger
	rep *ReplicaReport
	// groupIDs maps the replica's group names to IDs, for domain writes.
	groupIDs map[string]int
	// stopped is set by the first failed write; no write follows it.
	stopped bool
}

func (s *Syncer) syncReplica(ctx context.Context, inst config.Instance, primary Snapshot) ReplicaReport {
	r := &replicaRun{
		s: s, url: inst.URL, log: s.log.With("replica", inst.URL),
		rep: &ReplicaReport{URL: inst.URL, Counts: map[Kind]Counts{}, Guarded: map[Kind]int{}, Skipped: map[Kind]string{}},
	}
	r.sync(ctx, inst, primary)
	r.summary()
	return *r.rep
}

// sync is login, version check, pending restart, read, plan, then apply or log the plan. The
// session is closed on every path.
func (r *replicaRun) sync(ctx context.Context, inst config.Instance, primary Snapshot) {
	c, err := r.s.factory(inst)
	if err != nil {
		r.fail(fmt.Sprintf("create client for %s: %v", r.url, err))
		return
	}
	r.c = c
	defer func() {
		if err := logout(ctx, c); err != nil {
			r.warn(fmt.Sprintf("logout from %s failed: %v", r.url, err))
		}
	}()
	if err := c.Login(ctx); err != nil {
		r.fail(fmt.Sprintf("login on %s: %v", r.url, err))
		return
	}
	if !r.versionOK(ctx) {
		return
	}
	r.retryPendingRestart(ctx)
	snap, err := readSnapshot(ctx, c, replicaReads(r.s.opts), r.url)
	if err != nil {
		r.fail(err.Error())
		return
	}
	plan := Plan(primary, snap, r.s.opts)
	r.record(plan)
	r.groupIDs = groupIDsByName(snap.Groups)
	ws := schedule(plan, r.s.cfg.Sync.CNAMEs.OnChange)
	if r.s.cfg.DryRun {
		r.planned(ws.all())
		return
	}
	r.apply(ctx, ws)
}

// versionOK checks that the replica runs FTL v6.3 or newer. A version FTL reports in a form that
// does not parse (a development build, say) is let through with a warning.
func (r *replicaRun) versionOK(ctx context.Context) bool {
	v, err := r.c.Version(ctx)
	switch {
	case errors.Is(err, pihole.ErrUnparsableVersion):
		r.warn(fmt.Sprintf("could not parse FTL version %q; assuming >= %d.%d", v.Raw, minMajor, minMinor))
	case err != nil:
		r.fail(fmt.Sprintf("read version on %s: %v", r.url, err))
		return false
	case !v.AtLeast(minMajor, minMinor):
		r.fail(fmt.Sprintf("FTL %s on %s is older than v%d.%d (needed for ?restart=false); skipping", v.Raw, r.url, minMajor, minMinor))
		return false
	}
	return true
}

// retryPendingRestart restarts FTL on a replica whose earlier CNAME changes never went live,
// before anything is read. A dry run leaves it pending.
func (r *replicaRun) retryPendingRestart(ctx context.Context) {
	if r.s.cfg.DryRun || !r.s.pending(r.url) {
		return
	}
	r.log.Info("retrying the FTL restart a previous run could not make")
	r.restartDNS(ctx)
}

// record copies into the report what planning decided not to do. A guarded kind is an error:
// the primary may have lost its data.
func (r *replicaRun) record(p ReplicaPlan) {
	for _, k := range AllKinds {
		if reason, ok := p.Skipped[k]; ok {
			r.rep.Skipped[k] = reason
			r.log.Warn("kind skipped", "kind", k, "reason", reason)
		}
		if n, ok := p.Guarded[k]; ok {
			r.rep.Guarded[k] = n
			r.fail(fmt.Sprintf("refusing to prune %s on %s: primary has none, replica has %d (set prune.allowEmptyPrimary to allow)", k, r.url, n))
		}
	}
	r.rep.Kept = p.Kept
	for _, g := range p.Kept {
		r.log.Info("kept group: still used on the replica", "group", g.Name, "adLists", g.AdLists, "clients", g.Clients, "domains", g.Domains)
	}
	for _, w := range p.Warnings {
		r.warn(w)
	}
}

// planned logs each write a dry run would send and counts it, sending nothing.
func (r *replicaRun) planned(ws []write) {
	for _, w := range ws {
		r.log.Info("planned write", "planned", true, "kind", w.kind, "op", w.verb, "item", w.item)
		r.count(w)
	}
}

func (s *Syncer) pending(url string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pendingRestart[url]
}

func (s *Syncer) markPending(url string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pendingRestart[url] = true
}

func (s *Syncer) clearPending(url string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pendingRestart, url)
}
