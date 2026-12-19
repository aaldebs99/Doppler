package syncer

import "time"

// SetClock replaces the clock a Syncer reads, so that tests can place a pending restart and FTL's
// start in time.
func (s *Syncer) SetClock(now func() time.Time) { s.now = now }
