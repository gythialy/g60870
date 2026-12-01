package redundancy

import "time"

// Clock creates the timers the group runs on. It is injectable so that tests
// advance time explicitly: the group never calls time.AfterFunc and never
// sleeps.
type Clock interface {
	// Now reports the current time.
	Now() time.Time
	// NewTimer starts a single-shot timer that fires once after d.
	NewTimer(d time.Duration) Timer
}

// Timer is a single-shot timer created by a Clock. Its channel delivers exactly
// one value when the timer expires.
type Timer interface {
	// C is the expiry channel.
	C() <-chan time.Time
	// Stop aborts the timer and reports whether it was still pending.
	Stop() bool
}

// SystemClock returns the Clock backed by the system time.
func SystemClock() Clock { return systemClock{} }

var (
	_ Clock = systemClock{}
	_ Timer = (*systemTimer)(nil)
)

// systemClock is the production Clock.
type systemClock struct{}

// Now implements Clock.
func (systemClock) Now() time.Time { return time.Now() }

// NewTimer implements Clock.
func (systemClock) NewTimer(d time.Duration) Timer { return &systemTimer{t: time.NewTimer(d)} }

// systemTimer adapts time.Timer to Timer.
type systemTimer struct{ t *time.Timer }

// C implements Timer.
func (s *systemTimer) C() <-chan time.Time { return s.t.C }

// Stop implements Timer.
func (s *systemTimer) Stop() bool { return s.t.Stop() }

// timer is a restartable single-shot timer. A disarmed timer exposes a nil
// channel, so a select statement ignores it and no "stop and drain" case is
// needed anywhere in the supervisor.
type timer struct {
	clock Clock
	t     Timer
}

// arm restarts the timer with a fresh one-shot of duration d.
func (t *timer) arm(d time.Duration) {
	t.stop()
	t.t = t.clock.NewTimer(d)
}

// stop disarms the timer, if armed.
func (t *timer) stop() {
	if t.t != nil {
		t.t.Stop()
		t.t = nil
	}
}

// clear disarms a timer whose expiry has just been consumed. It is separate
// from stop because a fired timer must not be stopped again.
func (t *timer) clear() { t.t = nil }

// C is the expiry channel, nil while the timer is disarmed.
func (t *timer) C() <-chan time.Time {
	if t.t == nil {
		return nil
	}
	return t.t.C()
}
