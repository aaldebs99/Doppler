// Package schedule runs a function on an interval or a cron expression, one run at a time.
package schedule

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/adhocore/gronx"

	"github.com/aaldebs99/doppler/internal/config"
)

// Trigger computes when the next run is due.
type Trigger interface {
	// Next returns the first run time after the given time.
	Next(after time.Time) (time.Time, error)
}

// Clock abstracts time so tests can drive the loop.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// RealClock is the wall clock.
type RealClock struct{}

// Now returns the current time.
func (RealClock) Now() time.Time { return time.Now() }

// After waits for d.
func (RealClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

type intervalTrigger time.Duration

func (i intervalTrigger) Next(after time.Time) (time.Time, error) {
	return after.Add(time.Duration(i)), nil
}

type cronTrigger string

func (c cronTrigger) Next(after time.Time) (time.Time, error) {
	next, err := gronx.NextTickAfter(string(c), after, false)
	if err != nil {
		return time.Time{}, fmt.Errorf("next cron tick: %w", err)
	}
	return next, nil
}

// NewTrigger builds the trigger for a schedule; exactly one of interval and cron must be set.
func NewTrigger(s config.Schedule) (Trigger, error) {
	hasInterval := s.Interval.Std() != 0
	hasCron := s.Cron != ""
	switch {
	case hasInterval && hasCron:
		return nil, errors.New("schedule: set either interval or cron, not both")
	case hasInterval:
		if s.Interval.Std() < 0 {
			return nil, errors.New("schedule: interval must be positive")
		}
		return intervalTrigger(s.Interval.Std()), nil
	case hasCron:
		if !gronx.New().IsValid(s.Cron) {
			return nil, fmt.Errorf("schedule: invalid cron expression %q", s.Cron)
		}
		return cronTrigger(s.Cron), nil
	default:
		return nil, errors.New("schedule: set either interval or cron")
	}
}

// Loop calls run now and then at every trigger time, one run at a time. The next time is computed
// when a run ends, so a slow run delays the next one instead of overlapping or bursting. It
// returns ctx.Err() once ctx is done, or the trigger's error.
func Loop(ctx context.Context, t Trigger, clock Clock, run func(context.Context)) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		run(ctx)
		now := clock.Now()
		next, err := t.Next(now)
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-clock.After(next.Sub(now)):
		}
	}
}
