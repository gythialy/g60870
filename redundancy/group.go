package redundancy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gythialy/g60870/link"
)

// Group presents two link.Conn planes as one link.Conn (D8). Exactly one plane
// is active and owns Send; the other stays idle and is only probed. A
// switchover runs Policy.Initialise once before user traffic resumes.
//
// A Group is safe for concurrent use. The zero value is not usable: call New or
// NewPlanes.
type Group struct {
	policy Policy
	clock  Clock

	gen atomic.Int64 // bumped by every switchover; stale work is rejected by it

	mu         sync.Mutex
	planes     []*plane // priority order, preferred first
	active     int      // index into planes, -1 when no plane is active
	phase      Phase
	lastSwitch time.Time
	switches   int
	suppressed int
	initRuns   int
	stale      uint64
	pending    Reason // switchover deferred by rate limiting
	waiting    bool   // pending is set
	reason     Reason
	lastErr    error
	closed     bool

	out      chan link.Event
	gate     gate
	stats    link.Stats
	requests chan switchRequest

	shut      chan struct{}
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	startOnce sync.Once
	closeOnce sync.Once
	closeErr  error
}

// Compile-time proof that a Group is a link.Conn.
var _ link.Conn = (*Group)(nil)

// switchRequest is one queued switchover. done is nil for a request that needs
// no answer.
type switchRequest struct {
	reason Reason
	done   chan error
}

// New returns a group over two planes named "A" and "B", in that priority
// order.
func New(a, b link.Conn, p Policy) (*Group, error) {
	return NewPlanes(Plane{Name: "A", Conn: a}, Plane{Name: "B", Conn: b, Priority: 1}, p)
}

// NewPlanes returns a group over two explicitly described planes. The plane
// with the lower Priority is activated first; equal priorities keep the
// argument order.
func NewPlanes(a, b Plane, p Policy) (*Group, error) {
	if a.Conn == nil || b.Conn == nil {
		return nil, ErrNoPlane
	}
	if a.Conn == b.Conn {
		return nil, ErrSameLink
	}
	policy, err := p.normalize()
	if err != nil {
		return nil, err
	}
	configured := []Plane{a, b}
	for i := range configured {
		if configured[i].Name == "" {
			configured[i].Name = string(rune('A' + i))
		}
	}
	slices.SortStableFunc(configured, func(x, y Plane) int { return cmp.Compare(x.Priority, y.Priority) })

	g := &Group{
		policy:   policy,
		clock:    policy.Clock,
		active:   -1,
		phase:    PhaseCold,
		out:      make(chan link.Event, policy.QueueDepth),
		requests: make(chan switchRequest, 4),
		shut:     make(chan struct{}),
	}
	if policy.Mode == StandbyWarm {
		g.phase = PhaseWarm
	}
	for i, c := range configured {
		g.planes = append(g.planes, &plane{Plane: c, index: i})
	}
	g.gate = newGate(g.shut)
	return g, nil
}

// Start brings the group up: it launches the plane readers, establishes the
// preferred plane and runs the initialisation hook on it, then starts the
// supervisor. A standby is not started in cold mode and is started at the link
// level only in warm mode; either way it receives no user data before it is
// promoted.
//
// The caller's context covers the starts and the hook; the group's own
// goroutines outlive it and stop at Close.
func (g *Group) Start(ctx context.Context) error {
	var err error
	g.startOnce.Do(func() {
		runCtx, cancel := context.WithCancel(context.Background())
		g.cancel = cancel
		for _, p := range g.planes {
			g.wg.Go(func() { g.read(runCtx, p) })
		}
		err = g.activate(ctx)
		g.wg.Go(func() { g.supervise(runCtx) })
	})
	return err
}

// activate establishes the planes and promotes the preferred one.
func (g *Group) activate(ctx context.Context) error {
	g.setPhase(PhaseProbing, EventStart, ReasonStartup, "")
	var errs error
	started := 0
	for _, p := range g.planes {
		// A cold standby is left untouched, so only one plane is started; a
		// warm standby needs its link up to answer the probes.
		if g.policy.Mode == StandbyCold && started > 0 {
			break
		}
		if err := g.ensureUp(ctx, p); err != nil {
			errs = errors.Join(errs, err)
			continue
		}
		started++
	}
	p, ok := g.candidate(ReasonStartup)
	if !ok {
		cause := fmt.Errorf("%w: no plane could be established", ErrAllPlanesDown)
		if errs != nil {
			cause = fmt.Errorf("%w: %w", cause, errs)
		}
		g.goDown(ReasonStartup, cause)
		return cause
	}
	if err := g.switchTo(ctx, p, ReasonStartup); err != nil {
		return err
	}
	g.note(errs)
	return nil
}

// Send transmits one PDU on the active plane. It blocks while a switchover
// freezes the outbound queue, returns ErrAllPlanesDown when no plane is active,
// and reports ErrStaleGeneration when the plane was demoted before the call
// returned, in which case the plane's acknowledgement is discarded.
func (g *Group) Send(ctx context.Context, pdu []byte, opts link.SendOptions) error {
	release, err := g.gate.enter(ctx)
	if err != nil {
		return err
	}
	defer release()

	p, gen := g.target()
	if p == nil {
		return ErrAllPlanesDown
	}
	err = p.Conn.Send(ctx, pdu, opts)
	if g.gen.Load() != gen {
		return fmt.Errorf("%w: plane %s", ErrStaleGeneration, p.Name)
	}
	if err != nil {
		if g.failPlane(p) {
			g.request(switchRequest{reason: ReasonSendFailure})
		}
		return err
	}
	g.stats.SentFrames.Add(1)
	return nil
}

// Recv delivers the data frames of whichever plane is active. Plane-level link
// events are consumed by the group; it emits EventLinkDown carrying its own
// error only when no plane is left.
func (g *Group) Recv() <-chan link.Event { return g.out }

// State maps the phase onto link.State: only an active plane is in data
// transfer.
func (g *Group) State() link.State {
	switch g.Status().Phase {
	case PhaseActive:
		return link.StateTransfer
	case PhaseProbing, PhaseSwitchover:
		return link.StateLinkUp
	default:
		return link.StateDown
	}
}

// Stats exposes the group's own counters.
func (g *Group) Stats() *link.Stats { return &g.stats }

// Status returns a snapshot of the group.
func (g *Group) Status() Status {
	g.mu.Lock()
	defer g.mu.Unlock()
	st := Status{
		Phase:           g.phase,
		Gen:             g.gen.Load(),
		Reason:          g.reason,
		Err:             g.lastErr,
		Switches:        g.switches,
		Suppressed:      g.suppressed,
		Initialisations: g.initRuns,
		StaleDropped:    g.stale,
		LastSwitch:      g.lastSwitch,
	}
	if g.active >= 0 {
		st.Active = g.planes[g.active].Name
	}
	return st
}

// Force performs an operator switchover (criterion L4) to the standby plane and
// waits for it. With no plane active it promotes any usable plane, like a
// recovery. It returns ErrRateLimited when TminGap denies the switch and
// reports why a plane could not be promoted.
func (g *Group) Force(ctx context.Context) error {
	done := make(chan error, 1)
	select {
	case g.requests <- switchRequest{reason: ReasonForced, done: done}:
	case <-g.shut:
		return link.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-done:
		return err
	case <-g.shut:
		return link.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close stops the group and closes both planes. It is idempotent.
func (g *Group) Close() error {
	g.closeOnce.Do(func() {
		g.mu.Lock()
		g.closed = true
		g.phase = PhaseDown
		g.active = -1
		g.mu.Unlock()
		close(g.shut)
		if g.cancel != nil {
			g.cancel()
		}
		g.wg.Wait()
		var errs error
		for _, p := range g.planes {
			errs = errors.Join(errs, p.Conn.Close())
		}
		close(g.out)
		g.closeErr = errs
	})
	return g.closeErr
}

// activePlaneLocked returns the active plane, nil when none is active.
func (g *Group) activePlaneLocked() *plane {
	if g.active < 0 {
		return nil
	}
	return g.planes[g.active]
}

// standby returns the plane that is not active, nil when there is none.
func (g *Group) standby() *plane {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, p := range g.planes {
		if p.index != g.active {
			return p
		}
	}
	return nil
}

// target returns the plane a Send must use and the generation it is sent under.
func (g *Group) target() (*plane, int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.activePlaneLocked(), g.gen.Load()
}

// note records the error of the last failed step. A rate-limited switchover is
// a decision, not a fault, so it never overwrites the recorded fault.
func (g *Group) note(err error) {
	if err == nil || errors.Is(err, ErrRateLimited) {
		return
	}
	g.mu.Lock()
	g.lastErr = err
	g.mu.Unlock()
}

// Wrap presents two links as one link.Conn using the redundancy group. The
// policy defaults (cold standby, probes off) apply when zero.
func Wrap(primary, secondary link.Conn, policy Policy) link.Conn {
	g, err := New(primary, secondary, policy)
	if err != nil {
		return nil
	}
	return g
}
