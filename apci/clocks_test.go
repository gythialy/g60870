package apci

import (
	"slices"
	"sync"
	"testing"
	"time"
)

// fakeClock is a Clock driven by tests: timers fire only when Advance moves the
// clock past their deadline, so a session test never sleeps.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
	wake   chan struct{} // signalled whenever the timer set changes
}

// newFakeClock returns a clock stopped at a fixed instant.
func newFakeClock() *fakeClock {
	return &fakeClock{
		now:  time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC),
		wake: make(chan struct{}, 1),
	}
}

// Now implements Clock.
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// NewTimer implements Clock.
func (c *fakeClock) NewTimer(d time.Duration) Timer {
	c.mu.Lock()
	t := &fakeTimer{clock: c, at: c.now.Add(d), ch: make(chan time.Time, 1)}
	c.timers = append(c.timers, t)
	c.mu.Unlock()
	c.notify()
	return t
}

// Advance moves the clock forward and fires every timer that is due, in deadline
// order. Fired timers are removed; a re-armed timer is a new one.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	now := c.now
	var due []*fakeTimer
	keep := c.timers[:0]
	for _, t := range c.timers {
		if t.at.After(now) {
			keep = append(keep, t)
		} else {
			due = append(due, t)
		}
	}
	c.timers = keep
	c.mu.Unlock()

	slices.SortFunc(due, func(a, b *fakeTimer) int { return a.at.Compare(b.at) })
	for _, t := range due {
		select {
		case t.ch <- now:
		default: // one-shot channels are buffered; this cannot happen
		}
	}
	c.notify()
}

// pending reports how many timers are armed.
func (c *fakeClock) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

// waitFor blocks until cond holds. The guard interval only bounds a hung test;
// it is not used to make an assertion pass.
func (c *fakeClock) waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	guard := time.After(5 * time.Second)
	for {
		if cond() {
			return
		}
		select {
		case <-c.wake:
		case <-guard:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// notify wakes waitFor without blocking.
func (c *fakeClock) notify() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// fakeTimer is one pending deadline of the fake clock.
type fakeTimer struct {
	clock *fakeClock
	at    time.Time
	ch    chan time.Time
}

// C implements Timer.
func (t *fakeTimer) C() <-chan time.Time { return t.ch }

// Stop implements Timer.
func (t *fakeTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	for i, x := range t.clock.timers {
		if x == t {
			t.clock.timers = append(t.clock.timers[:i], t.clock.timers[i+1:]...)
			return true
		}
	}
	return false
}
