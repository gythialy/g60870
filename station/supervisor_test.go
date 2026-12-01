package station

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/gythialy/go60870/link"
)

// errUnreachable is the dial failure the supervisor tests inject.
var errUnreachable = errors.New("dial: no route to host")

// dialer hands out fake links: it fails the first fail calls and then returns a
// fresh fakeConn, so a test can script a link that recovers after N attempts.
type dialer struct {
	mu    sync.Mutex
	fail  int
	err   error
	calls int
	conns []*fakeConn
}

// Dial implements the supervisor dial contract.
func (d *dialer) Dial(ctx context.Context) (link.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	if d.fail > 0 {
		d.fail--
		return nil, d.err
	}
	c := newFakeConn()
	d.conns = append(d.conns, c)
	return c, nil
}

// attempts reports how often Dial was called.
func (d *dialer) attempts() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

// last reports the most recently dialled link, or nil.
func (d *dialer) last() *fakeConn {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.conns) == 0 {
		return nil
	}
	return d.conns[len(d.conns)-1]
}

// all reports every link the dialer produced.
func (d *dialer) all() []*fakeConn {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]*fakeConn, len(d.conns))
	copy(out, d.conns)
	return out
}

// sleeps records backoff waits instead of waiting them out. A nil block channel
// returns at once; a non-nil one holds the wait until it is closed or ctx is
// cancelled, which is how the stop-while-reconnecting test parks the loop.
type sleeps struct {
	mu      sync.Mutex
	waits   []time.Duration
	block   chan struct{}
	entered chan struct{}
}

func newSleeps() *sleeps {
	return &sleeps{entered: make(chan struct{}, 32)}
}

// sleep implements the supervisor sleep contract.
func (f *sleeps) sleep(ctx context.Context, d time.Duration) error {
	f.mu.Lock()
	f.waits = append(f.waits, d)
	block := f.block
	f.mu.Unlock()
	select {
	case f.entered <- struct{}{}:
	default:
	}
	if block == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-block:
		return nil
	}
}

// recorded reports the waits seen so far.
func (f *sleeps) recorded() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]time.Duration, len(f.waits))
	copy(out, f.waits)
	return out
}

// waitEntered blocks until one sleep is in progress.
func (f *sleeps) waitEntered(t *testing.T) {
	t.Helper()
	select {
	case <-f.entered:
	case <-time.After(testTimeout):
		t.Fatal("timed out waiting for a backoff wait")
	}
}

// sleepFor parks the next wait until the returned channel is closed.
func (f *sleeps) sleepFor() chan struct{} {
	block := make(chan struct{})
	f.mu.Lock()
	f.block = block
	f.mu.Unlock()
	return block
}

// initCalls counts initialisation callbacks and fails the first fail of them.
type initCalls struct {
	mu    sync.Mutex
	fail  int
	calls int
	conns []link.Conn
}

// init implements the supervisor initialisation callback.
func (i *initCalls) init(_ context.Context, c link.Conn) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.calls++
	i.conns = append(i.conns, c)
	if i.fail > 0 {
		i.fail--
		return errUnreachable
	}
	return nil
}

// count reports how often the callback ran.
func (i *initCalls) count() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.calls
}

// links reports the link handed to each call, in order.
func (i *initCalls) links() []link.Conn {
	i.mu.Lock()
	defer i.mu.Unlock()
	out := make([]link.Conn, len(i.conns))
	copy(out, i.conns)
	return out
}

// supervisorFor builds a supervisor with a deterministic sleep and jitter and
// stops it when the test ends.
func supervisorFor(t *testing.T, opts SupervisorOptions) (*Supervisor, *dialer, *sleeps, *initCalls) {
	t.Helper()
	d := &dialer{err: errUnreachable}
	sl := newSleeps()
	in := &initCalls{}
	if opts.Dial == nil {
		opts.Dial = d.Dial
	}
	if opts.Init == nil {
		opts.Init = in.init
	}
	if opts.MinBackoff == 0 {
		opts.MinBackoff = time.Millisecond
	}
	if opts.MaxBackoff == 0 {
		opts.MaxBackoff = 8 * time.Millisecond
	}
	if opts.Sleep == nil {
		opts.Sleep = sl.sleep
	}
	if opts.Rand == nil {
		opts.Rand = func() float64 { return 0 }
	}
	s, err := NewSupervisor(opts)
	if err != nil {
		t.Fatalf("new supervisor: %v", err)
	}
	t.Cleanup(s.Stop)
	return s, d, sl, in
}

// pushDown reports a link loss on c.
func pushDown(c *fakeConn, err error) {
	c.recv <- link.Event{Kind: link.EventLinkDown, Err: err}
}

// settled waits until no more than n goroutines are running.
func settled(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for {
		if got := runtime.NumGoroutine(); got <= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines still running, want at most %d", runtime.NumGoroutine(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

// eventually polls cond until it holds or the test deadline passes.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSupervisorNewRequiresDial(t *testing.T) {
	if _, err := NewSupervisor(SupervisorOptions{}); !errors.Is(err, ErrNoDialer) {
		t.Fatalf("NewSupervisor without Dial returned %v, want ErrNoDialer", err)
	}
	s, _, _, _ := supervisorFor(t, SupervisorOptions{})
	s.Stop() // Stop before Start must not block.
	if err := s.Start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := s.Start(t.Context()); !errors.Is(err, ErrStarted) {
		t.Fatalf("second Start returned %v, want ErrStarted", err)
	}
}

func TestSupervisorReconnectsAfterLinkLoss(t *testing.T) {
	base := runtime.NumGoroutine()
	s, d, sl, in := supervisorFor(t, SupervisorOptions{})
	ctx := t.Context()
	if err := s.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	if got := s.Attempts(); got != 1 {
		t.Fatalf("%d attempts after Start, want 1", got)
	}
	if got := in.count(); got != 1 {
		t.Fatalf("initialisation ran %d times after Start, want 1", got)
	}
	first := d.last()
	if s.Conn() != first {
		t.Fatal("Conn does not report the dialled link")
	}

	pushDown(first, link.ErrTimeout)
	eventually(t, "the reconnect", func() bool { return in.count() == 2 })

	if s.Attempts() != 2 {
		t.Fatalf("%d attempts after the reconnect, want 2", s.Attempts())
	}
	if err := s.LastError(); !errors.Is(err, link.ErrTimeout) {
		t.Fatalf("LastError is %v, want the link-loss cause", err)
	}
	if s.Conn() == first {
		t.Fatal("Conn still reports the lost link")
	}
	if !first.isClosed() {
		t.Fatal("the lost link was not closed")
	}
	waits := sl.recorded()
	if len(waits) != 1 {
		t.Fatalf("%d backoff waits, want 1: %v", len(waits), waits)
	}
	if waits[0] != time.Millisecond {
		t.Fatalf("first wait is %s, want the minimum backoff", waits[0])
	}

	s.Stop()
	if err := s.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err after Stop is %v, want context.Canceled", err)
	}
	settled(t, base)
}

func TestSupervisorRecoversAfterTwoFailures(t *testing.T) {
	base := runtime.NumGoroutine()
	s, d, sl, in := supervisorFor(t, SupervisorOptions{})
	d.fail = 2

	if err := s.Start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if got := d.attempts(); got != 3 {
		t.Fatalf("dialed %d times, want 3", got)
	}
	if got := s.Attempts(); got != 3 {
		t.Fatalf("%d reported attempts, want 3", got)
	}
	if got := in.count(); got != 1 {
		t.Fatalf("initialisation ran %d times, want exactly 1", got)
	}
	waits := sl.recorded()
	if len(waits) != 2 {
		t.Fatalf("%d backoff waits, want 2: %v", len(waits), waits)
	}
	if waits[0] != time.Millisecond || waits[1] != 2*time.Millisecond {
		t.Fatalf("waits are %v, want 1ms then 2ms", waits)
	}

	// A second loss must re-run the callback exactly once, not once more per
	// earlier attempt.
	pushDown(d.last(), errUnreachable)
	eventually(t, "the second initialisation", func() bool { return in.count() == 2 })
	if got := sl.recorded(); len(got) != 3 {
		t.Fatalf("%d waits after the reconnect, want 3: %v", len(got), got)
	}
	if got := sl.recorded()[2]; got != time.Millisecond {
		t.Fatalf("reconnect wait is %s, want the minimum backoff", got)
	}

	s.Stop()
	settled(t, base)
}

func TestSupervisorGivesUpAfterMaxAttempts(t *testing.T) {
	base := runtime.NumGoroutine()
	s, d, sl, in := supervisorFor(t, SupervisorOptions{MaxAttempts: 3})
	d.fail = 100

	err := s.Start(t.Context())
	if !errors.Is(err, ErrGaveUp) {
		t.Fatalf("Start returned %v, want ErrGaveUp", err)
	}
	if !errors.Is(err, errUnreachable) {
		t.Fatalf("Start error %v does not wrap the dial failure", err)
	}
	if got := s.Attempts(); got != 3 {
		t.Fatalf("%d attempts, want the budget of 3", got)
	}
	if got := in.count(); got != 0 {
		t.Fatalf("initialisation ran %d times without a link, want 0", got)
	}
	if err := s.LastError(); !errors.Is(err, errUnreachable) {
		t.Fatalf("LastError is %v, want the dial failure", err)
	}
	if err := s.Err(); !errors.Is(err, ErrGaveUp) {
		t.Fatalf("Err is %v, want ErrGaveUp", err)
	}
	select {
	case <-s.Done():
	case <-time.After(testTimeout):
		t.Fatal("the supervisor goroutine did not exit after giving up")
	}
	if got := len(sl.recorded()); got != 2 {
		t.Fatalf("%d waits, want 2 between three attempts", got)
	}
	if s.Conn() != nil {
		t.Fatal("Conn is set although no link was ever established")
	}
	settled(t, base)
}

func TestSupervisorBackoffGrowsAndIsCapped(t *testing.T) {
	base := runtime.NumGoroutine()
	s, d, sl, in := supervisorFor(t, SupervisorOptions{
		MaxAttempts: 6,
		MinBackoff:  10 * time.Millisecond,
		MaxBackoff:  25 * time.Millisecond,
		Factor:      2,
		Jitter:      0.5,
		Rand:        func() float64 { return 0.5 },
	})
	d.fail = 100

	if err := s.Start(t.Context()); !errors.Is(err, ErrGaveUp) {
		t.Fatalf("Start returned %v, want ErrGaveUp", err)
	}
	waits := sl.recorded()
	want := []time.Duration{
		7500 * time.Microsecond,  // 10 * (1 - 0.5*0.5)
		15 * time.Millisecond,    // 20 * 0.75
		18750 * time.Microsecond, // 40 capped to 25, then jittered
		18750 * time.Microsecond,
		18750 * time.Microsecond,
	}
	if len(waits) != len(want) {
		t.Fatalf("%d waits, want %d: %v", len(waits), len(want), waits)
	}
	for i, got := range waits {
		if got != want[i] {
			t.Fatalf("wait %d is %s, want %s (%v)", i, got, want[i], waits)
		}
		if got > 25*time.Millisecond {
			t.Fatalf("wait %d is %s, above the maximum backoff", i, got)
		}
	}
	if got := in.count(); got != 0 {
		t.Fatalf("initialisation ran %d times, want 0", got)
	}
	settled(t, base)
}

func TestSupervisorInitialisationFailureRetries(t *testing.T) {
	base := runtime.NumGoroutine()
	s, d, _, in := supervisorFor(t, SupervisorOptions{})
	in.fail = 2

	if err := s.Start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if got := in.count(); got != 3 {
		t.Fatalf("initialisation ran %d times, want 3", got)
	}
	if got := s.Attempts(); got != 3 {
		t.Fatalf("%d attempts, want 3 (one per link)", got)
	}
	if err := s.LastError(); !errors.Is(err, errUnreachable) {
		t.Fatalf("LastError is %v, want the initialisation failure", err)
	}
	links := d.all()
	for i, c := range links[:2] {
		if !c.isClosed() {
			t.Fatalf("link %d of a failed initialisation was not closed", i)
		}
	}
	if got := in.links(); len(got) != 3 || got[2] != links[2] {
		t.Fatalf("initialisation saw %d links, last is %v, want the third dialled link", len(got), got)
	}
	if links[2].isClosed() {
		t.Fatal("the initialised link was closed")
	}

	s.Stop()
	if !links[2].isClosed() {
		t.Fatal("Stop did not close the supervised link")
	}
	settled(t, base)
}

func TestSupervisorStopWhileReconnecting(t *testing.T) {
	base := runtime.NumGoroutine()
	s, d, sl, in := supervisorFor(t, SupervisorOptions{MinBackoff: time.Millisecond})
	d.fail = 100
	release := sl.sleepFor()
	defer close(release)

	started := make(chan error, 1)
	go func() { started <- s.Start(t.Context()) }()

	sl.waitEntered(t)
	s.Stop()

	select {
	case err := <-started:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Start returned %v, want context.Canceled", err)
		}
	case <-time.After(testTimeout):
		t.Fatal("Start did not return after Stop")
	}
	if got := d.attempts(); got != 1 {
		t.Fatalf("dialed %d times after Stop, want the single failed attempt", got)
	}
	if in.count() != 0 {
		t.Fatalf("initialisation ran %d times, want 0", in.count())
	}
	if err := s.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err is %v, want context.Canceled", err)
	}
	s.Stop() // idempotent.
	settled(t, base)
}

func TestSupervisorStopsWhenContextCancelled(t *testing.T) {
	base := runtime.NumGoroutine()
	s, d, _, in := supervisorFor(t, SupervisorOptions{})
	ctx, cancel := context.WithCancel(t.Context())
	if err := s.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	link1 := d.last()
	cancel()
	select {
	case <-s.Done():
	case <-time.After(testTimeout):
		t.Fatal("the supervisor goroutine did not exit on cancellation")
	}
	if err := s.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err is %v, want context.Canceled", err)
	}
	if !link1.isClosed() {
		t.Fatal("cancellation did not close the supervised link")
	}
	if in.count() != 1 {
		t.Fatalf("initialisation ran %d times, want 1", in.count())
	}
	settled(t, base)
}

func TestSupervisorCustomWatch(t *testing.T) {
	base := runtime.NumGoroutine()
	lost := make(chan chan error, 4)
	watch := func(_ context.Context, _ link.Conn) <-chan error {
		ch := make(chan error, 1)
		lost <- ch
		return ch
	}
	s, d, _, in := supervisorFor(t, SupervisorOptions{Watch: watch})
	if err := s.Start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	// The supervisor must leave Recv alone, so a data event is not a loss.
	d.last().recv <- link.Event{Kind: link.EventData, PDU: []byte{1}}
	select {
	case ch := <-lost:
		ch <- link.ErrClosed
	case <-time.After(testTimeout):
		t.Fatal("no watcher channel")
	}
	eventually(t, "the reconnect", func() bool { return in.count() == 2 })
	if s.Attempts() != 2 {
		t.Fatalf("%d attempts, want 2", s.Attempts())
	}
	s.Stop()
	settled(t, base)
}

func TestSupervisorNilLinkIsAnError(t *testing.T) {
	base := runtime.NumGoroutine()
	s, _, _, _ := supervisorFor(t, SupervisorOptions{
		MaxAttempts: 1,
		Dial:        func(context.Context) (link.Conn, error) { return nil, nil },
	})
	err := s.Start(t.Context())
	if !errors.Is(err, ErrNoLink) {
		t.Fatalf("Start returned %v, want ErrNoLink", err)
	}
	settled(t, base)
}
