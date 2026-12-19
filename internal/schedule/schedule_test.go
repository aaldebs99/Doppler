package schedule_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/schedule"
)

var t0 = time.Date(2026, 1, 2, 12, 3, 0, 0, time.UTC)

type waiter struct {
	at time.Time
	ch chan time.Time
}

// fakeClock only moves when advance is called.
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	waiters []waiter
	armed   chan struct{}
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: t0, armed: make(chan struct{}, 16)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	c.waiters = append(c.waiters, waiter{at: c.now.Add(d), ch: ch})
	c.armed <- struct{}{}
	return ch
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	rest := c.waiters[:0]
	for _, w := range c.waiters {
		if !w.at.After(c.now) {
			w.ch <- c.now
		} else {
			rest = append(rest, w)
		}
	}
	c.waiters = rest
}

func (c *fakeClock) waitArmed(t *testing.T) {
	t.Helper()
	select {
	case <-c.armed:
	case <-time.After(5 * time.Second):
		t.Fatal("loop never waited on the clock")
	}
}

func TestIntervalTrigger(t *testing.T) {
	tr, err := schedule.NewTrigger(config.Schedule{Interval: config.Duration(15 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	got, err := tr.Next(t0)
	if err != nil {
		t.Fatal(err)
	}
	if want := t0.Add(15 * time.Minute); !got.Equal(want) {
		t.Fatalf("Next = %v, want %v", got, want)
	}
}

func TestCronTrigger(t *testing.T) {
	tr, err := schedule.NewTrigger(config.Schedule{Cron: "*/10 * * * *"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := tr.Next(t0)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 1, 2, 12, 10, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("Next = %v, want %v", got, want)
	}
	// Exclusive of the reference time.
	got, err = tr.Next(got)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 1, 2, 12, 20, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("second Next = %v, want %v", got, want)
	}
}

func TestNewTrigger_Invalid(t *testing.T) {
	cases := map[string]config.Schedule{
		"neither": {},
		"both":    {Interval: config.Duration(time.Minute), Cron: "* * * * *"},
		"bad":     {Cron: "not a cron"},
	}
	for name, s := range cases {
		if _, err := schedule.NewTrigger(s); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func startLoop(t *testing.T, tr schedule.Trigger, clk schedule.Clock, run func(context.Context)) (cancel func(), done <-chan error) {
	t.Helper()
	ctx, cancelCtx := context.WithCancel(context.Background())
	ch := make(chan error, 1)
	go func() { ch <- schedule.Loop(ctx, tr, clk, run) }()
	t.Cleanup(cancelCtx)
	return cancelCtx, ch
}

func intervalTrigger(t *testing.T, d time.Duration) schedule.Trigger {
	t.Helper()
	tr, err := schedule.NewTrigger(config.Schedule{Interval: config.Duration(d)})
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestLoop_RunsImmediatelyThenOnSchedule(t *testing.T) {
	clk := newFakeClock()
	runs := make(chan time.Time, 8)
	cancel, done := startLoop(t, intervalTrigger(t, time.Minute), clk, func(context.Context) {
		runs <- clk.Now()
	})

	if got := <-runs; !got.Equal(t0) {
		t.Fatalf("first run at %v, want %v", got, t0)
	}
	clk.waitArmed(t)
	clk.advance(30 * time.Second)
	select {
	case <-runs:
		t.Fatal("ran before the interval elapsed")
	case <-time.After(50 * time.Millisecond):
	}
	clk.advance(30 * time.Second)
	if got := <-runs; !got.Equal(t0.Add(time.Minute)) {
		t.Fatalf("second run at %v", got)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("loop err = %v", err)
	}
}

func TestLoop_NoOverlap(t *testing.T) {
	clk := newFakeClock()
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	var mu sync.Mutex
	active, maxActive := 0, 0
	cancel, done := startLoop(t, intervalTrigger(t, time.Minute), clk, func(context.Context) {
		mu.Lock()
		active++
		maxActive = max(maxActive, active)
		mu.Unlock()
		started <- struct{}{}
		<-release
		mu.Lock()
		active--
		mu.Unlock()
	})

	<-started
	// The first run takes 90s of fake time; the next one is measured from its end.
	clk.advance(90 * time.Second)
	release <- struct{}{}
	clk.waitArmed(t)
	clk.advance(59 * time.Second)
	select {
	case <-started:
		t.Fatal("next run did not wait a full interval after the slow run")
	case <-time.After(50 * time.Millisecond):
	}
	clk.advance(time.Second)
	<-started
	release <- struct{}{}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("loop err = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if maxActive != 1 {
		t.Fatalf("max concurrent runs = %d, want 1", maxActive)
	}
}

func TestLoop_StopsOnCancel(t *testing.T) {
	clk := newFakeClock()
	runs := make(chan struct{}, 8)
	cancel, done := startLoop(t, intervalTrigger(t, time.Minute), clk, func(context.Context) { runs <- struct{}{} })
	<-runs
	clk.waitArmed(t)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not stop")
	}
}

type errTrigger struct{}

func (errTrigger) Next(time.Time) (time.Time, error) { return time.Time{}, errors.New("boom") }

func TestLoop_NextErrorStops(t *testing.T) {
	clk := newFakeClock()
	_, done := startLoop(t, errTrigger{}, clk, func(context.Context) {})
	if err := <-done; err == nil || err.Error() != "boom" {
		t.Fatalf("err = %v", err)
	}
}
