package redundancy

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gythialy/go60870/link"
)

// testGuard bounds every wait. It never makes an assertion pass; it only turns a
// hung test into a failure.
const testGuard = 5 * time.Second

// probePDU is the TESTFR-equivalent frame the tests configure.
var probePDU = []byte("probe")

// concurrency counts overlapping Send calls across both planes. The split-brain
// guard must keep the maximum at one.
type concurrency struct {
	cur atomic.Int32
	max atomic.Int32
}

func (c *concurrency) enter() {
	n := c.cur.Add(1)
	for {
		old := c.max.Load()
		if n <= old || c.max.CompareAndSwap(old, n) {
			return
		}
	}
}

func (c *concurrency) leave() { c.cur.Add(-1) }

// fakeConn is an in-process link.Conn with scripted faults.
type fakeConn struct {
	name string
	wire *concurrency

	mu       sync.Mutex
	startErr error
	sendErr  error
	state    link.State
	sent     [][]byte
	starts   int
	closes   int
	stats    link.Stats
	recv     chan link.Event
}

func newFakeConn(name string, wire *concurrency) *fakeConn {
	return &fakeConn{
		name:  name,
		wire:  wire,
		state: link.StateDown,
		recv:  make(chan link.Event, 64),
	}
}

// Start establishes the link.
func (f *fakeConn) Start(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts++
	if f.startErr != nil {
		return f.startErr
	}
	f.state = link.StateTransfer
	return nil
}

// Send records the frame, counting overlap across both planes.
func (f *fakeConn) Send(ctx context.Context, pdu []byte, _ link.SendOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.wire.enter()
	defer f.wire.leave()
	// Widen the window in which a broken split-brain guard would show up.
	runtime.Gosched()

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return f.sendErr
	}
	if f.state != link.StateTransfer {
		return link.ErrStopped
	}
	f.sent = append(f.sent, append([]byte(nil), pdu...))
	return nil
}

// Recv hands out whatever the test pushes.
func (f *fakeConn) Recv() <-chan link.Event { return f.recv }

// State reports the scripted link state.
func (f *fakeConn) State() link.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

// Stats exposes the plane's counters.
func (f *fakeConn) Stats() *link.Stats { return &f.stats }

// Close releases the fake; it is idempotent.
func (f *fakeConn) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes++
	f.state = link.StateDown
	return nil
}

// setState scripts the link state.
func (f *fakeConn) setState(s link.State) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state = s
}

// setSendErr scripts a send failure.
func (f *fakeConn) setSendErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendErr = err
}

// setStartErr scripts a start failure.
func (f *fakeConn) setStartErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startErr = err
}

// push delivers one inbound event.
func (f *fakeConn) push(ev link.Event) { f.recv <- ev }

// sentPDUs returns a copy of every frame the plane accepted.
func (f *fakeConn) sentPDUs() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]byte(nil), f.sent...)
}

// sentCount is how many frames the plane accepted.
func (f *fakeConn) sentCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

// startCount is how many times Start was called.
func (f *fakeConn) startCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts
}

// closeCount is how many times Close was called.
func (f *fakeConn) closeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closes
}

// fakeClock is a Clock driven by tests: timers fire only when Advance moves the
// clock past their deadline, so no test sleeps and no test races the clock.
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	timers  []*fakeTimer
	created int64 // timers handed out; proves the supervisor re-armed
	wake    chan struct{}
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
	c.created++
	c.mu.Unlock()
	c.notify()
	return t
}

// createdCount is how many timers have been handed out.
func (c *fakeClock) createdCount() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.created
}

// Advance moves the clock forward and fires every timer that is due.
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

	for _, t := range due {
		select {
		case t.ch <- now:
		default: // one-shot channels are buffered; this cannot happen
		}
	}
	c.notify()
}

// Jump moves the clock forward without firing pending timers: their deadlines
// shift with it. It lets a test separate two decisions in virtual time without
// running a probe interval.
func (c *fakeClock) Jump(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	for _, t := range c.timers {
		t.at = t.at.Add(d)
	}
	c.mu.Unlock()
	c.notify()
}

// notify wakes the waiters without blocking.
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

// waitFor blocks until cond holds, bounded by testGuard.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	guard := time.Now().Add(testGuard)
	for !cond() {
		if time.Now().After(guard) {
			t.Fatalf("timed out waiting for %s", what)
		}
		runtime.Gosched()
	}
}

// harness bundles a group, its two fakes and the fake clock.
type harness struct {
	g     *Group
	clock *fakeClock
	a     *fakeConn
	b     *fakeConn
	wire  *concurrency

	tprobe time.Duration

	mu          sync.Mutex
	hookErr     error
	hookWrite   bool
	hookBlock   chan struct{}
	hookEntered func()
	hookSeen    []string
	trans       []Transition
}

// newHarness builds a group over two fakes: A has the better priority.
func newHarness(t *testing.T, tweak func(*Policy)) *harness {
	t.Helper()
	h := &harness{clock: newFakeClock(), wire: &concurrency{}}
	h.a = newFakeConn("A", h.wire)
	h.b = newFakeConn("B", h.wire)

	policy := Policy{
		Clock: h.clock,
		OnTransition: func(tr Transition) {
			h.mu.Lock()
			h.trans = append(h.trans, tr)
			h.mu.Unlock()
		},
		Initialise: func(ctx context.Context, l link.Conn) error {
			h.mu.Lock()
			hookErr, writes := h.hookErr, h.hookWrite
			entered, block := h.hookEntered, h.hookBlock
			h.hookSeen = append(h.hookSeen, planeName(l))
			h.mu.Unlock()
			if entered != nil {
				entered()
			}
			if block != nil {
				<-block
			}
			if writes {
				return l.Send(ctx, []byte("init"), link.SendOptions{})
			}
			return hookErr
		},
	}
	if tweak != nil {
		tweak(&policy)
	}
	g, err := New(h.a, h.b, policy)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h.g = g
	h.tprobe = g.policy.Tprobe
	t.Cleanup(func() { _ = g.Close() })
	return h
}

// planeName names a link.Conn for assertions.
func planeName(l link.Conn) string {
	if f, ok := l.(*fakeConn); ok {
		return f.name
	}
	return "?"
}

// start brings the group up and fails the test on error.
func (h *harness) start(t *testing.T) {
	t.Helper()
	if err := h.g.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
}

// step advances the fake clock past one probe interval and waits for the
// supervisor to finish handling it.
func (h *harness) step(t *testing.T) {
	t.Helper()
	h.waitTimers(t, 1)
	before := h.clock.createdCount()
	h.clock.Advance(h.tprobe)
	waitFor(t, fmt.Sprintf("%d probe intervals", before), func() bool {
		return h.clock.createdCount() > before
	})
}

// waitTimers waits until the supervisor has handed out want timers.
func (h *harness) waitTimers(t *testing.T, want int64) {
	t.Helper()
	waitFor(t, fmt.Sprintf("%d probe timers", want), func() bool {
		return h.clock.createdCount() >= want
	})
}

// transitions returns a copy of the observed transitions.
func (h *harness) transitions() []Transition {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Transition(nil), h.trans...)
}

// hooks returns the plane names the initialisation hook ran on.
func (h *harness) hooks() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.hookSeen...)
}

// hookWrites makes the hook write one frame on the new plane.
func (h *harness) hookWrites() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hookWrite = true
}

// blockHook makes the next hook invocation block until the returned release
// function is called, and reports when the hook was entered.
func (h *harness) blockHook() (<-chan struct{}, func()) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	h.mu.Lock()
	h.hookBlock = release
	h.hookEntered = func() { once.Do(func() { close(entered) }) }
	h.mu.Unlock()
	return entered, func() {
		h.mu.Lock()
		h.hookBlock, h.hookEntered = nil, nil
		h.mu.Unlock()
		close(release)
	}
}

// setHookErr scripts a failing initialisation hook.
func (h *harness) setHookErr(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hookErr = err
}

// findTransition returns the first observed transition matching ev.
func (h *harness) findTransition(ev Event) (Transition, bool) {
	for _, tr := range h.transitions() {
		if tr.Event == ev {
			return tr, true
		}
	}
	return Transition{}, false
}

// findReason returns the first observed transition matching ev and reason.
func (h *harness) findReason(ev Event, reason Reason) (Transition, bool) {
	for _, tr := range h.transitions() {
		if tr.Event == ev && tr.Reason == reason {
			return tr, true
		}
	}
	return Transition{}, false
}

// status is a shorthand for the group's snapshot.
func (h *harness) status() Status { return h.g.Status() }

// waitSwitch waits until n switchovers have completed.
func (h *harness) waitSwitch(t *testing.T, n int) {
	t.Helper()
	waitFor(t, fmt.Sprintf("%d switchovers", n), func() bool {
		return h.status().Switches >= n
	})
}

// send is Send with a failing test on error.
func (h *harness) send(t *testing.T, frame string) {
	t.Helper()
	if err := h.g.Send(context.Background(), []byte(frame), link.SendOptions{}); err != nil {
		t.Fatalf("Send(%q): %v", frame, err)
	}
}
