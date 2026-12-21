package syncer

import "time"

// SetClock replaces the clock a Syncer reads, so that tests can place a pending restart and FTL's
// start in time.
func (s *Syncer) SetClock(now func() time.Time) { s.now = now }

// SetReadyWait replaces how long a Syncer waits for a replica's API after an FTL restart, and the
// first pause between its polls, so that tests run fast.
func (s *Syncer) SetReadyWait(poll, timeout time.Duration) {
	s.readyPoll = poll
	s.readyTimeout = timeout
}

// HoldHeavyLock takes the lock that serialises FTL restarts and gravity runs across replicas, as a
// replica in its CNAME or gravity phase would, and returns the function that releases it.
func (s *Syncer) HoldHeavyLock() (release func()) {
	s.heavyMu.Lock()
	return s.heavyMu.Unlock
}
