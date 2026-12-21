package syncer

import (
	"log/slog"
	"time"
)

// Counts tallies the writes of one kind on one replica: successful writes, or in a dry run the
// planned ones. Config kinds are only ever added and deleted.
type Counts struct {
	Added   int `json:"added"`
	Updated int `json:"updated"`
	Deleted int `json:"deleted"`
}

// ReplicaReport is what one run did on one replica.
type ReplicaReport struct {
	URL string `json:"url"`
	// Counts holds an entry for each kind with at least one write.
	Counts map[Kind]Counts `json:"counts"`
	// Kept lists the replica-only groups prune left because the replica still uses them.
	Kept []KeptGroup `json:"kept"`
	// Guarded maps each kind whose prune the empty-primary guard blocked to the replica's count.
	Guarded map[Kind]int `json:"guarded"`
	// Skipped maps each kind the plan left out to the reason (env-pinned, read-only).
	Skipped  map[Kind]string `json:"skipped"`
	Warnings []string        `json:"warnings"`
	// Errors fail the run; any error makes the replica failed.
	Errors []string `json:"errors"`
	// Restarted says FTL restarted on the replica during this run.
	Restarted bool `json:"restarted"`
	// RestartPending says CNAME changes are saved on the replica but not live yet; the next run
	// of the same Syncer retries the restart first.
	RestartPending bool `json:"restartPending"`
	// GravityRan says the replica rebuilt gravity during this run, after its adlists changed.
	GravityRan bool `json:"gravityRan"`
}

// Report is the outcome of one run.
type Report struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	DryRun   bool      `json:"dryRun"`
	// PrimaryError is why the primary could not be read; no replica is touched then.
	PrimaryError string `json:"primaryError,omitempty"`
	// Replicas are in the order of the configuration.
	Replicas []ReplicaReport `json:"replicas"`
	// Failed is set by a primary error or by any replica with errors.
	Failed bool `json:"failed"`
}

// Writes is the number of writes the run made on all replicas. A dry run makes none: its counts
// describe planned writes.
func (r Report) Writes() int {
	if r.DryRun {
		return 0
	}
	n := 0
	for _, rep := range r.Replicas {
		for _, c := range rep.Counts {
			n += c.Added + c.Updated + c.Deleted
		}
	}
	return n
}

// warn records a warning and logs it.
func (r *replicaRun) warn(msg string) {
	r.rep.Warnings = append(r.rep.Warnings, msg)
	r.log.Warn(msg)
}

// fail records an error, which fails the run, and logs it with any extra attributes.
func (r *replicaRun) fail(msg string, attrs ...any) {
	r.rep.Errors = append(r.rep.Errors, msg)
	r.log.Error(msg, attrs...)
}

// count adds one write of w's kind and verb to the report.
func (r *replicaRun) count(w write) {
	c := r.rep.Counts[w.kind]
	switch w.verb {
	case verbAdd:
		c.Added++
	case verbUpdate:
		c.Updated++
	case verbDelete:
		c.Deleted++
	}
	r.rep.Counts[w.kind] = c
}

// summary logs the replica's one summary line: the counts per kind, or no changes.
func (r *replicaRun) summary() {
	var attrs []any
	for _, k := range AllKinds {
		if c, ok := r.rep.Counts[k]; ok {
			attrs = append(attrs, slog.Group(string(k), "added", c.Added, "updated", c.Updated, "deleted", c.Deleted))
		}
	}
	if n := len(r.rep.Errors); n > 0 {
		attrs = append(attrs, "errors", n)
	}
	msg := "synced"
	switch {
	case len(r.rep.Counts) == 0:
		msg = "no changes"
	case r.s.cfg.DryRun:
		msg = "planned changes"
		attrs = append(attrs, "planned", true)
	}
	r.log.Info(msg, attrs...)
}
