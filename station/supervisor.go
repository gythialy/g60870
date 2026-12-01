package station

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"sync"
	"time"

	"github.com/gythialy/go60870/link"
)

// Supervisor errors.
var (
	// ErrNoDialer reports a supervisor constructed without a Dial function.
	ErrNoDialer = errors.New("station: supervisor needs a dial function")
	// ErrNoLink reports a Dial function that returned no link and no error.
	ErrNoLink = errors.New("station: dial returned no link")
	// ErrStarted reports a second Start on the same supervisor.
	ErrStarted = errors.New("station: supervisor already started")
	// ErrGaveUp reports that MaxAttempts consecutive connects failed.
	ErrGaveUp = errors.New("station: reconnect attempts exhausted")
)

// Reconnect backoff defaults. They are starting points for field tuning, not
// protocol requirements; every one of them is configurable.
const (
	// DefaultMinBackoff is the wait before the first reconnect attempt.
	DefaultMinBackoff = 1 * time.Second
	// DefaultMaxBackoff caps every wait between reconnect attempts.
	DefaultMaxBackoff = 30 * time.Second
	// DefaultBackoffFactor multiplies the wait after every failed attempt.
	DefaultBackoffFactor = 2.0
	// DefaultJitter is the fraction of a wait that is randomised.
	DefaultJitter = 0.2
)

// SupervisorOptions configures a reconnect supervisor.
type SupervisorOptions struct {
	// Dial establishes a new link. It must return when ctx is cancelled.
	Dial func(ctx context.Context) (link.Conn, error)
	// Init runs the initialisation sequence on a freshly connected link, for
	// example a Master.Start. It runs exactly once per live link and must
	// return when ctx is cancelled. A nil Init only reconnects.
	Init func(ctx context.Context, c link.Conn) error
	// MinBackoff is the wait before the first reconnect attempt. Zero uses
	// DefaultMinBackoff.
	MinBackoff time.Duration
	// MaxBackoff caps every wait. Zero uses DefaultMaxBackoff; a value below
	// MinBackoff is raised to it.
	MaxBackoff time.Duration
	// Factor multiplies the wait after each failed attempt. Values at or below
	// one use DefaultBackoffFactor.
	Factor float64
	// Jitter shortens a wait by up to this fraction, so a wait never exceeds
	// MaxBackoff. Values outside [0, 1] are clamped; zero uses DefaultJitter.
	Jitter float64
	// MaxAttempts bounds consecutive failed connects; when it is reached the
	// supervisor stops with ErrGaveUp. Zero means unlimited.
	MaxAttempts int
	// Sleep waits for d and reports ctx.Err when the wait was interrupted. It
	// defaults to a timer; tests inject a deterministic one.
	Sleep func(ctx context.Context, d time.Duration) error
	// Rand returns a value in [0, 1) for the jitter. It defaults to math/rand;
	// a constant zero makes every wait exact.
	Rand func() float64
	// Watch reports when c becomes unusable. The default reads c.Recv until it
	// closes or reports a link-down event, so it must be the only consumer of
	// Recv; supply a watcher when a master dispatcher already owns it.
	Watch func(ctx context.Context, c link.Conn) <-chan error
}

// Supervisor keeps one link alive: it watches the connection, reconnects with
// exponential backoff plus jitter when the link is lost, and re-runs the
// initialisation callback exactly once per successful connect. It owns at most
// two goroutines (itself and, while a link is watched, the default watcher) and
// stops when its context is cancelled or its attempt budget is exhausted.
type Supervisor struct {
	opts SupervisorOptions

	mu       sync.Mutex
	started  bool
	cancel   context.CancelFunc
	conn     link.Conn
	attempts int
	failures int
	step     int
	lastErr  error
	err      error

	done      chan struct{}
	ready     chan struct{}
	readyOnce sync.Once
}

// NewSupervisor returns a supervisor for opts. Missing options fall back to the
// Default* values; an exhausted or impossible option is rejected, not guessed.
func NewSupervisor(opts SupervisorOptions) (*Supervisor, error) {
	if opts.Dial == nil {
		return nil, ErrNoDialer
	}
	o := opts
	if o.MinBackoff <= 0 {
		o.MinBackoff = DefaultMinBackoff
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = DefaultMaxBackoff
	}
	o.MaxBackoff = max(o.MaxBackoff, o.MinBackoff)
	if o.Factor <= 1 {
		o.Factor = DefaultBackoffFactor
	}
	if o.Jitter < 0 {
		o.Jitter = 0
	}
	if o.Jitter > 1 {
		o.Jitter = 1
	}
	if o.Jitter == 0 {
		o.Jitter = DefaultJitter
	}
	if o.MaxAttempts < 0 {
		o.MaxAttempts = 0
	}
	if o.Sleep == nil {
		o.Sleep = sleepContext
	}
	if o.Rand == nil {
		o.Rand = rand.Float64
	}
	if o.Watch == nil {
		o.Watch = watchRecv
	}
	return &Supervisor{opts: o, done: make(chan struct{}), ready: make(chan struct{})}, nil
}

// Start establishes the first link and then supervises it in the background. It
// returns nil once a link is connected and initialised, the stop reason when the
// supervisor gives up first, or the context error when ctx is cancelled before
// that. A second Start returns ErrStarted.
func (s *Supervisor) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return ErrStarted
	}
	s.started = true
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.mu.Unlock()

	go s.run(runCtx)

	select {
	case <-s.ready:
		return nil
	case <-s.done:
		return s.stopReason(ctx)
	case <-ctx.Done():
		// The run loop sees the same cancellation and closes done.
		<-s.done
		return s.stopReason(ctx)
	}
}

// Stop cancels supervision, closes the current link and waits for the supervisor
// goroutine to exit. It is idempotent, and Stop before Start does nothing.
func (s *Supervisor) Stop() {
	s.mu.Lock()
	started, cancel := s.started, s.cancel
	s.mu.Unlock()
	if !started {
		return
	}
	if cancel != nil {
		cancel()
	}
	<-s.done
}

// Done is closed once the supervisor goroutine has exited.
func (s *Supervisor) Done() <-chan struct{} { return s.done }

// Conn reports the link currently under supervision, or nil while the
// supervisor is reconnecting.
func (s *Supervisor) Conn() link.Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn
}

// Attempts reports how many connect attempts have run since Start. It counts
// failed attempts too, so it is the number of times Dial was called.
func (s *Supervisor) Attempts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attempts
}

// LastError reports the most recent failure (connect, initialisation or link
// loss), or nil when nothing has failed yet.
func (s *Supervisor) LastError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

// Err reports why the supervisor stopped: nil while it is running, ErrGaveUp
// wrapping the last failure when the attempt budget ran out, or the context
// error that cancelled it.
func (s *Supervisor) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// run is the supervisor goroutine.
func (s *Supervisor) run(ctx context.Context) {
	defer close(s.done)
	for {
		// Every attempt after the first waits out the current backoff.
		if d := s.wait(); d > 0 {
			if err := s.opts.Sleep(ctx, d); err != nil {
				s.stopWith(err)
				return
			}
		}
		if err := ctx.Err(); err != nil {
			s.stopWith(err)
			return
		}
		c, err := s.connect(ctx)
		if err != nil {
			if !s.retry(ctx, err) {
				return
			}
			continue
		}
		if err := s.initialise(ctx, c); err != nil {
			_ = c.Close()
			if !s.retry(ctx, err) {
				return
			}
			continue
		}
		s.publish(c)
		if err := s.watchLink(ctx, c); err != nil {
			s.stopWith(err)
			return
		}
	}
}

// connect runs one dial attempt and counts it.
func (s *Supervisor) connect(ctx context.Context) (link.Conn, error) {
	s.mu.Lock()
	s.attempts++
	s.mu.Unlock()
	c, err := s.opts.Dial(ctx)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, ErrNoLink
	}
	return c, nil
}

// initialise runs the initialisation callback once for a fresh link.
func (s *Supervisor) initialise(ctx context.Context, c link.Conn) error {
	if s.opts.Init == nil {
		return nil
	}
	return s.opts.Init(ctx, c)
}

// publish records a live link, resets the backoff and releases Start once.
func (s *Supervisor) publish(c link.Conn) {
	s.mu.Lock()
	s.conn = c
	s.failures = 0
	s.step = 0
	s.mu.Unlock()
	s.readyOnce.Do(func() { close(s.ready) })
}

// watchLink blocks until c is lost or ctx is cancelled and closes c either way.
// It reports the reason the supervisor must stop, or nil when a reconnect is
// due.
func (s *Supervisor) watchLink(ctx context.Context, c link.Conn) error {
	down := s.opts.Watch(ctx, c)
	var cause error
	select {
	case <-ctx.Done():
	case cause = <-down:
	}
	_ = c.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	if cause == nil {
		cause = link.ErrClosed
	}
	s.record(cause)
	// The link is gone: one minimum backoff throttles a flapping connection.
	s.mu.Lock()
	s.conn = nil
	s.failures = 0
	s.step = 1
	s.mu.Unlock()
	return nil
}

// retry records a failed attempt, enforces the attempt budget and advances the
// backoff. It reports whether another attempt may run.
func (s *Supervisor) retry(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		s.stopWith(ctx.Err())
		return false
	}
	s.mu.Lock()
	s.lastErr = err
	s.failures++
	s.step++
	failed, limit := s.failures, s.opts.MaxAttempts
	s.mu.Unlock()
	if limit > 0 && failed >= limit {
		s.stopWith(fmt.Errorf("%w: %d attempt(s): %w", ErrGaveUp, failed, err))
		return false
	}
	return true
}

// wait reports the backoff before the next attempt; zero means connect at once.
func (s *Supervisor) wait() time.Duration {
	s.mu.Lock()
	step := s.step
	s.mu.Unlock()
	if step <= 0 {
		return 0
	}
	return s.delay(step)
}

// delay reports the wait for a backoff step. The base grows exponentially and is
// capped, then jitter shortens it by up to the configured fraction, so no wait
// ever exceeds MaxBackoff.
func (s *Supervisor) delay(step int) time.Duration {
	if step < 1 {
		step = 1
	}
	capped := min(float64(s.opts.MinBackoff)*math.Pow(s.opts.Factor, float64(step-1)),
		float64(s.opts.MaxBackoff))
	if s.opts.Jitter > 0 {
		capped *= 1 - s.opts.Jitter*s.opts.Rand()
	}
	return time.Duration(capped)
}

// record stores the most recent failure.
func (s *Supervisor) record(err error) {
	s.mu.Lock()
	s.lastErr = err
	s.mu.Unlock()
}

// stopWith records the stop reason and cancels the run context.
func (s *Supervisor) stopWith(err error) {
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// stopReason reports the stop reason recorded by the run loop.
func (s *Supervisor) stopReason(ctx context.Context) error {
	if err := s.Err(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return context.Canceled
}

// sleepContext is the default Sleep: a timer that honours ctx.
func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// watchRecv is the default Watch: it drains Recv until the link closes or
// reports a link-down event.
func watchRecv(ctx context.Context, c link.Conn) <-chan error {
	down := make(chan error, 1)
	go func() {
		defer close(down)
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-c.Recv():
				if !ok {
					signal(down, link.ErrClosed)
					return
				}
				switch ev.Kind {
				case link.EventLinkDown, link.EventTransferStopped:
					err := ev.Err
					if err == nil {
						err = link.ErrClosed
					}
					signal(down, err)
					return
				}
			}
		}
	}()
	return down
}

// signal delivers err to a watcher channel without blocking.
func signal(down chan error, err error) {
	select {
	case down <- err:
	default:
	}
}
