package syncer

import (
	"context"
	"fmt"
	"slices"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/pihole"
)

// gravity settles the replica's adlist changes under the gravity policy, once every other write is
// done. Pi-hole saves an adlist change at once, but only a new list, or one enabled again, blocks
// from its domains once gravity is rebuilt (see enablesAdList); every other adlist change is live
// already. o is how the adlist adds and updates went: a write that needs gravity and went through,
// or may have (its outcome is unknown), changed what gravity must hold, even when a later write
// stopped the replica.
func (r *replicaRun) gravity(ctx context.Context, o outcome) {
	switch r.s.cfg.Sync.AdLists.Gravity {
	case config.GravityOnChange:
		switch {
		case o.gravity == 0 && !o.gravityUnknown:
		case r.ftlGone:
			r.warn(fmt.Sprintf("skipping gravity on %s: FTL did not come back after its restart", r.url))
		default:
			r.runGravity(ctx)
		}
	case config.GravityNever:
		if o.gravity > 0 {
			r.warn(fmt.Sprintf("%d adlist changes take effect at the next gravity run on %s", o.gravity, r.url))
		}
	}
}

// runGravity rebuilds gravity on the replica under the heavy-operation lock, so that replicas take
// turns, as they do for FTL restarts. A rebuild already in progress is only a warning: it may have
// read the adlists before Doppler wrote them, and its database swap can then discard those writes,
// but the next sync finds them missing and makes them again.
func (r *replicaRun) runGravity(ctx context.Context) {
	unlock := r.lockHeavy(ctx)
	defer unlock()
	r.log.Info("running gravity")
	err := r.callGravity(ctx)
	switch {
	case err == nil:
		r.rep.GravityRan = true
		r.log.Info("gravity ran")
	case pihole.IsGravityRunning(err):
		r.warn(fmt.Sprintf("gravity already running on %s; changes it did not include are re-applied on the next sync", r.url))
	default:
		r.fail(fmt.Sprintf("gravity on %s: %v; run 'pihole -g' there", r.url, err))
	}
}

// callGravity asks for the gravity run. A 401 means the session is gone and gravity never started:
// FTL restarted without restoring sessions, or the replica waited for the heavy-operation lock
// longer than the session timeout. Then it logs in again once and asks once more.
func (r *replicaRun) callGravity(ctx context.Context) error {
	err := r.c.RunGravity(ctx)
	if !pihole.IsUnauthorized(err) {
		return err
	}
	r.log.Info("session gone; logging in again for gravity")
	if err := r.c.Login(ctx); err != nil {
		return err
	}
	return r.c.RunGravity(ctx)
}

// plannedGravity logs the gravity run a dry run would make: under onChange, when an adlist write
// it plans needs gravity.
func (r *replicaRun) plannedGravity(adLists []write) {
	switch r.s.cfg.Sync.AdLists.Gravity {
	case config.GravityOnChange:
		if slices.ContainsFunc(adLists, func(w write) bool { return w.gravity }) {
			r.log.Info("planned gravity", "planned", true)
		}
	case config.GravityNever:
	}
}
