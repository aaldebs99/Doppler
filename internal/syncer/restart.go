package syncer

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/pihole"
)

// The wait for a replica's API after an FTL restart: polls start readyPoll apart, double up to
// eight times that, and give up after readyTimeout.
const (
	readyTimeout = 60 * time.Second
	readyPoll    = 250 * time.Millisecond
)

// lockHeavy takes the Syncer's heavy-operation lock for a part of the sync that may restart FTL or
// rebuild gravity: the CNAME writes with their restartdns fallback, the retry of a restart an
// earlier run missed, or a gravity run. FTL re-imports its query history when it starts, and
// gravity re-downloads every list, so replicas behind one Service doing either together would all
// be slow together; the lock lets one replica at a time through. The returned function ends the
// part: if FTL restarted meanwhile, it first waits for the API to answer again, so that the next
// replica's restart or gravity run and this replica's logout all come after FTL is back (a logout
// racing the restart would leave a session that FTL restores from its database).
func (r *replicaRun) lockHeavy(ctx context.Context) (unlock func()) {
	r.s.heavyMu.Lock()
	r.restartedAt = time.Time{}
	return func() {
		if !r.restartedAt.IsZero() {
			r.awaitAPI(ctx, r.restartedAt)
		}
		r.s.heavyMu.Unlock()
	}
}

// awaitAPI polls the replica until it answers from an FTL that started at or after since, the
// moment just before the request that restarted it. An answer alone is not enough: FTL answers
// the restarting request first and goes down about a second later. A 401 is enough, because the
// restart dropped the session. After readyTimeout it gives up with a warning, and marks FTL gone
// for the rest of the run.
func (r *replicaRun) awaitAPI(ctx context.Context, since time.Time) {
	ctx, cancel := context.WithTimeout(ctx, r.s.readyTimeout)
	defer cancel()
	r.log.Debug("waiting for the API after the FTL restart")
	pause := r.s.readyPoll
	for !r.apiBack(ctx, since) {
		if err := wait(ctx, pause); err != nil {
			r.ftlGone = true
			r.warn(fmt.Sprintf("%s did not come back within %ss after the FTL restart",
				r.url, strconv.FormatFloat(r.s.readyTimeout.Seconds(), 'f', -1, 64)))
			return
		}
		pause = min(2*pause, 8*r.s.readyPoll)
	}
}

// apiBack says whether the replica answers from an FTL that started at or after since.
func (r *replicaRun) apiBack(ctx context.Context, since time.Time) bool {
	uptime, err := r.c.FTLUptime(ctx)
	if err != nil {
		return pihole.IsUnauthorized(err)
	}
	return !r.s.now().Add(-uptime).Before(since)
}

// wait pauses for d, or until ctx is done.
func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// cnames sends the CNAME writes and settles the restart, holding the heavy-operation lock
// throughout. FTL saves CNAMEs even with ?restart=false, so once any CNAME write went through, or
// may have, the change must be made live: by the last write's own restart, by one restartdns when
// that write did not go through, or, under defer, by whoever restarts FTL next.
func (r *replicaRun) cnames(ctx context.Context, ws []write) {
	if len(ws) == 0 || r.stopped {
		return
	}
	unlock := r.lockHeavy(ctx)
	defer unlock()
	start := r.s.now()
	o := r.run(ctx, ws)
	switch r.s.cfg.Sync.CNAMEs.OnChange {
	case config.OnChangeRestart:
		r.settleRestart(ctx, o, start)
	case config.OnChangeDefer:
		if o.sent > 0 {
			r.warn(fmt.Sprintf("%d CNAME changes pending FTL restart", o.sent))
		}
	}
}

// settleRestart makes the CNAME writes live under the restart policy. When the last write went
// through, FTL restarts on its own after answering it, which also makes live anything an earlier
// run left pending. When it did not but an earlier write did, or the failed write may have been
// saved anyway (its outcome is unknown), restartdns stands in for it; if that fails too, the
// replica is marked pending from now, so the next run of this Syncer can tell whether FTL has
// restarted since. start is the moment before the first CNAME write.
func (r *replicaRun) settleRestart(ctx context.Context, o outcome, start time.Time) {
	switch {
	case o.all:
		r.rep.Restarted = true
		r.rep.RestartPending = false
		r.s.clearPending(r.url)
		r.restartedAt = start
	case o.sent > 0 || o.unknown:
		if !r.restartDNS(ctx) {
			r.s.markPending(r.url)
		}
	}
}

// restartDNS restarts FTL with restartdns and says whether it did. A success clears any pending
// flag; a failure is an error that leaves the flag as it is.
func (r *replicaRun) restartDNS(ctx context.Context) bool {
	since := r.s.now()
	if err := r.c.RestartDNS(ctx); err != nil {
		r.rep.RestartPending = true
		r.fail(fmt.Sprintf("CNAME changes saved but FTL not restarted on %s; restart FTL there (e.g. 'pihole restartdns') "+
			"or enable webserver.api.allow_destructive — Doppler notices the restart on its next run", r.url), "err", err)
		return false
	}
	r.s.clearPending(r.url)
	r.rep.Restarted = true
	r.restartedAt = since
	return true
}

// settlePendingRestart deals with a replica whose earlier CNAME changes never went live, before
// anything is read. If FTL has started since (someone restarted it by hand, say), the changes are
// live and the flag goes. Otherwise Doppler tries restartdns again, under the heavy-operation
// lock; if that fails too, the replica stays pending from the same moment. A dry run leaves the
// flag alone.
func (r *replicaRun) settlePendingRestart(ctx context.Context) {
	if r.s.cfg.DryRun {
		return
	}
	since, pending := r.s.pending(r.url)
	if !pending {
		return
	}
	if r.ftlStartedAfter(ctx, since) {
		r.s.clearPending(r.url)
		r.log.Info("FTL restarted since the missed restart; pending flag cleared")
		return
	}
	r.log.Info("retrying the FTL restart a previous run could not make")
	unlock := r.lockHeavy(ctx)
	defer unlock()
	r.restartDNS(ctx)
}

// ftlStartedAfter says whether FTL on the replica (re)started after t, from its uptime. Only
// Doppler's clock is involved, so clock skew between the hosts does not matter. An unreadable
// uptime counts as no restart.
func (r *replicaRun) ftlStartedAfter(ctx context.Context, t time.Time) bool {
	uptime, err := r.c.FTLUptime(ctx)
	if err != nil {
		r.warn(fmt.Sprintf("could not read FTL uptime on %s: %v", r.url, err))
		return false
	}
	return r.s.now().Add(-uptime).After(t)
}

// pending reports whether the replica is restart-pending, and since when.
func (s *Syncer) pending(url string) (since time.Time, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	since, ok = s.pendingSince[url]
	return since, ok
}

// markPending records that the replica's CNAME changes were saved just now without a restart.
func (s *Syncer) markPending(url string) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pendingSince[url] = now
}

func (s *Syncer) clearPending(url string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pendingSince, url)
}
