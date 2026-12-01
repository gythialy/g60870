package redundancy

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gythialy/go60870/link"
)

// stopCountingConn is a fake plane link that counts the Policy.Stop calls made
// on it.
type stopCountingConn struct {
	*fakeConn
	stops atomic.Int32
}

// newStopCountingConn returns a stop-counting fake sharing wire.
func newStopCountingConn(name string, wire *concurrency) *stopCountingConn {
	return &stopCountingConn{fakeConn: newFakeConn(name, wire)}
}

// countStop is a Policy.Stop hook that counts on the conn it was handed.
func countStop(_ context.Context, l link.Conn) error {
	if c, ok := l.(*stopCountingConn); ok {
		c.stops.Add(1)
	}
	return nil
}

// TestStopHookRunsOncePerDemotion proves F10.6 step 5: the plane a switchover
// demoted is stopped exactly once, the active plane is never stopped, and a
// probe interval does not stop anything again.
func TestStopHookRunsOncePerDemotion(t *testing.T) {
	wire := &concurrency{}
	a := newStopCountingConn("A", wire)
	b := newStopCountingConn("B", wire)
	clock := newFakeClock()
	g, err := NewPlanes(
		Plane{Name: "A", Conn: a},
		Plane{Name: "B", Conn: b, Priority: 1},
		Policy{Clock: clock, Tstale: 10 * time.Minute, TminGap: time.Nanosecond, Stop: countStop},
	)
	if err != nil {
		t.Fatalf("NewPlanes: %v", err)
	}
	t.Cleanup(func() { _ = g.Close() })
	if err := g.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if got := a.stops.Load(); got != 0 {
		t.Fatalf("plane A stopped %d times on startup, want 0: the active plane is never stopped", got)
	}

	if err := g.Force(t.Context()); err != nil {
		t.Fatalf("Force: %v", err)
	}
	waitFor(t, "the demoted plane to be stopped", func() bool { return a.stops.Load() == 1 })
	if got := b.stops.Load(); got != 0 {
		t.Fatalf("plane B stopped %d times, want 0: it is the active plane", got)
	}

	// Switching back demotes B, and only B.
	clock.Jump(g.policy.Tprobe) // past TminGap without running a probe interval
	if err := g.Force(t.Context()); err != nil {
		t.Fatalf("second Force: %v", err)
	}
	waitFor(t, "the second demoted plane to be stopped", func() bool { return b.stops.Load() == 1 })

	// A probe interval stops nothing again: once per demotion, not per switch.
	before := clock.createdCount()
	clock.Advance(g.policy.Tprobe)
	waitFor(t, "a probe interval", func() bool { return clock.createdCount() > before })

	if got := a.stops.Load(); got != 1 {
		t.Fatalf("plane A stopped %d times after one demotion, want 1", got)
	}
	if got := b.stops.Load(); got != 1 {
		t.Fatalf("plane B stopped %d times after one demotion, want 1", got)
	}
	st := g.Status()
	if st.Phase != PhaseActive || st.Active != "A" {
		t.Fatalf("phase = %s on %q after the stops, want active on A", st.Phase, st.Active)
	}
	if st.Err != nil {
		t.Fatalf("err = %v after successful stops, want nil", st.Err)
	}
}

// stopRecorder is a Policy.Stop hook that records the context it was handed and
// can be held open or made to fail.
type stopRecorder struct {
	timeout time.Duration // StopTimeout installed in the policy

	mu        sync.Mutex
	err       error // returned by every call
	block     bool  // hold every call until its context expires
	unbounded int   // calls that arrived without a deadline
	ctxErr    error
	entered   chan string
}

// newStopRecorder returns a recorder whose hook carries timeout as its bound.
func newStopRecorder(timeout time.Duration) *stopRecorder {
	return &stopRecorder{timeout: timeout, entered: make(chan string, 4)}
}

// apply installs the hook and its timeout in p.
func (r *stopRecorder) apply(p *Policy) {
	p.StopTimeout = r.timeout
	p.Stop = r.hook
}

// hold makes every call block until its context expires.
func (r *stopRecorder) hold() {
	r.mu.Lock()
	r.block = true
	r.mu.Unlock()
}

// fail makes every call return err.
func (r *stopRecorder) fail(err error) {
	r.mu.Lock()
	r.err = err
	r.mu.Unlock()
}

// hook is the Policy.Stop implementation.
func (r *stopRecorder) hook(ctx context.Context, l link.Conn) error {
	r.mu.Lock()
	if _, ok := ctx.Deadline(); !ok {
		r.unbounded++
	}
	block, err := r.block, r.err
	r.mu.Unlock()
	if !block {
		return err
	}
	select {
	case r.entered <- planeName(l):
	default:
	}
	<-ctx.Done()
	r.mu.Lock()
	r.ctxErr = ctx.Err()
	r.mu.Unlock()
	return ctx.Err()
}

// withoutDeadline reports how many calls arrived without a deadline.
func (r *stopRecorder) withoutDeadline() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.unbounded
}

// heldErr returns the context error the blocked call saw, nil before then.
func (r *stopRecorder) heldErr() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ctxErr
}

// stoppedPlane reports whether the group recorded the named plane as stopped.
func (h *harness) stoppedPlane(name string) bool {
	h.g.mu.Lock()
	defer h.g.mu.Unlock()
	for _, p := range h.g.planes {
		if p.Name == name {
			return p.stopped
		}
	}
	return false
}

// TestStopHookIsBoundedAndOffTheActivePath proves the stop call is bounded by
// StopTimeout and never delays the switchover: a hook that hangs costs the
// group a note and nothing else.
func TestStopHookIsBoundedAndOffTheActivePath(t *testing.T) {
	const timeout = 50 * time.Millisecond
	r := newStopRecorder(timeout)
	r.hold()
	h := newHarness(t, func(p *Policy) {
		p.Tstale = 10 * time.Minute
		r.apply(p)
	})
	h.start(t)

	begin := time.Now()
	if err := h.g.Force(t.Context()); err != nil {
		t.Fatalf("Force: %v", err)
	}
	if elapsed := time.Since(begin); elapsed >= timeout {
		t.Fatalf("Force took %s, want less than the %s stop timeout", elapsed, timeout)
	}
	if st := h.status(); st.Active != "B" || st.Switches != 1 {
		t.Fatalf("status = %s on %q after %d switches, want active on B after 1", st.Phase, st.Active, st.Switches)
	}

	select {
	case name := <-r.entered:
		if name != "A" {
			t.Fatalf("the stop hook ran on plane %q, want the demoted plane A", name)
		}
	case <-time.After(testGuard):
		t.Fatal("the stop hook never ran")
	}

	waitFor(t, "the stop hook to honour its deadline", func() bool { return r.heldErr() != nil })
	if err := r.heldErr(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hook context error = %v, want %v", err, context.DeadlineExceeded)
	}

	// The failed stop is a note, not a session failure.
	waitFor(t, "the failed stop to be recorded", func() bool {
		return errors.Is(h.status().Err, ErrStopFailed)
	})
	if st := h.status(); st.Phase != PhaseActive || st.Active != "B" {
		t.Fatalf("phase = %s on %q after a failed stop, want active on B", st.Phase, st.Active)
	}
	h.send(t, "still-serving")
	if got := h.b.sentCount(); got != 1 {
		t.Fatalf("plane B received %d frames, want 1", got)
	}
}

// TestStopHookErrorIsNotedNotFatal proves a failing stop hook leaves the
// switchover alone: the group stays on the new plane and records the reason.
func TestStopHookErrorIsNotedNotFatal(t *testing.T) {
	r := newStopRecorder(time.Second)
	stopErr := errors.New("stop not acknowledged")
	r.fail(stopErr)
	h := newHarness(t, func(p *Policy) {
		p.Tstale = 10 * time.Minute
		r.apply(p)
	})
	h.start(t)

	if err := h.g.Force(t.Context()); err != nil {
		t.Fatalf("Force: %v", err)
	}
	waitFor(t, "the failed stop to be recorded", func() bool {
		return errors.Is(h.status().Err, ErrStopFailed) && errors.Is(h.status().Err, stopErr)
	})
	st := h.status()
	if st.Phase != PhaseActive || st.Active != "B" {
		t.Fatalf("phase = %s on %q, want active on B", st.Phase, st.Active)
	}
	if got := r.withoutDeadline(); got != 0 {
		t.Fatalf("%d stop calls without a deadline, want 0", got)
	}

	// The failure is also published, as a transition that does not move the
	// phase: From and To are the phase the group is already in.
	waitFor(t, "the failed stop to be published", func() bool {
		_, ok := h.findTransition(EventStopFailed)
		return ok
	})
	tr, _ := h.findTransition(EventStopFailed)
	if tr.Plane != "A" || tr.From != tr.To || tr.Reason != ReasonForced {
		t.Fatalf("stop-failed transition = %+v, want the demoted plane A without a phase change", tr)
	}
	h.send(t, "unaffected")
}

// TestStoppedPlaneIsRestartedOnPromotion proves the stop is not cosmetic: the
// next promotion re-establishes the stopped link instead of resuming a session
// the peer was told to stop.
func TestStoppedPlaneIsRestartedOnPromotion(t *testing.T) {
	r := newStopRecorder(time.Second)
	h := newHarness(t, func(p *Policy) {
		p.Tstale = 10 * time.Minute
		p.TminGap = time.Nanosecond
		r.apply(p)
	})
	h.start(t)
	if got := h.a.startCount(); got != 1 {
		t.Fatalf("plane A started %d times, want 1", got)
	}

	if err := h.g.Force(t.Context()); err != nil {
		t.Fatalf("Force: %v", err)
	}
	waitFor(t, "the demoted plane to be marked stopped", func() bool { return h.stoppedPlane("A") })

	h.clock.Jump(h.tprobe)
	if err := h.g.Force(t.Context()); err != nil {
		t.Fatalf("second Force: %v", err)
	}
	if got := h.status().Active; got != "A" {
		t.Fatalf("active plane = %q, want A", got)
	}
	if got := h.a.startCount(); got != 2 {
		t.Fatalf("plane A started %d times, want 2: a stopped plane is re-established", got)
	}
	if h.stoppedPlane("A") {
		t.Fatal("plane A is still marked stopped after its promotion")
	}
}
