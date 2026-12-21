package syncer

import (
	"context"
	"fmt"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/diff"
	"github.com/aaldebs99/doppler/internal/pihole"
)

// gravity settles the replica's adlist changes under the gravity policy, once every other write is
// done. Pi-hole saves an adlist change at once but blocks from the lists only once gravity is
// rebuilt. upserts and deletes are how the two phases of adlist writes went: a write that went
// through, or may have (its outcome is unknown), changed the lists, even when a later write
// stopped the replica.
func (r *replicaRun) gravity(ctx context.Context, upserts, deletes outcome) {
	sent := upserts.sent + deletes.sent
	switch r.s.cfg.Sync.AdLists.Gravity {
	case config.GravityOnChange:
		if sent > 0 || upserts.unknown || deletes.unknown {
			r.runGravity(ctx)
		}
	case config.GravityNever:
		if sent > 0 {
			r.warn(fmt.Sprintf("%d adlist changes take effect at the next gravity run on %s", sent, r.url))
		}
	}
}

// runGravity rebuilds gravity on the replica under the heavy-operation lock, so that replicas take
// turns, as they do for FTL restarts. A rebuild already in progress reads the new lists itself, so
// it is only a warning.
func (r *replicaRun) runGravity(ctx context.Context) {
	unlock := r.lockHeavy(ctx)
	defer unlock()
	r.log.Info("running gravity")
	err := r.c.RunGravity(ctx)
	switch {
	case err == nil:
		r.rep.GravityRan = true
		r.log.Info("gravity ran")
	case pihole.IsGravityRunning(err):
		r.warn(fmt.Sprintf("gravity already running on %s; it will pick up the adlist changes", r.url))
	default:
		r.fail(fmt.Sprintf("gravity on %s: %v", r.url, err))
	}
}

// plannedGravity logs the gravity run a dry run would make: under onChange, when the plan changes
// any adlist.
func (r *replicaRun) plannedGravity(p diff.Plan[AdListItem]) {
	switch r.s.cfg.Sync.AdLists.Gravity {
	case config.GravityOnChange:
		if !p.Empty() {
			r.log.Info("planned gravity", "planned", true)
		}
	case config.GravityNever:
	}
}
