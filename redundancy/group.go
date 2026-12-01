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

	"github.com/gythialy/go60870/link"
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
			g.wg.Add(1)
			go g.read(runCtx, p)
		}
		err = g.activate(ctx)
		g.wg.Add(1)
		go g.supervise(runCtx)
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

// supervise is the single owner of the state machine. It executes switchovers,
// which is what keeps every plane start, probe and hook call off the caller's
// goroutine and out of concurrent reach.
func (g *Group) supervise(ctx context.Context) {
	defer g.wg.Done()
	t := &timer{clock: g.clock}
	t.arm(g.policy.Tprobe)
	defer t.stop()
	for {
		select {
		case <-ctx.Done():
			return
		case req := <-g.requests:
			err := g.handleSwitch(ctx, req)
			if req.done != nil {
				req.done <- err
			} else {
				g.note(err)
			}
		case <-t.C():
			t.clear()
			g.tick(ctx)
			t.arm(g.policy.Tprobe)
		}
	}
}

// read is one plane's single Recv consumer.
func (g *Group) read(ctx context.Context, p *plane) {
	defer g.wg.Done()
	recv := p.Conn.Recv()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-recv:
			if !ok {
				g.lost(p)
				return
			}
			g.observe(p, ev)
		}
	}
}

// lost records a plane whose Recv closed under us.
func (g *Group) lost(p *plane) {
	g.mu.Lock()
	p.up, p.broken = false, true
	active := g.phase == PhaseActive && g.active == p.index
	g.mu.Unlock()
	if active {
		g.request(switchRequest{reason: ReasonSendFailure})
	}
}

// observe updates one plane's health from an inbound event. Data is forwarded
// only when its plane is active at the current generation; everything else is
// evidence of life and nothing more.
func (g *Group) observe(p *plane, ev link.Event) {
	now := g.clock.Now()
	switch ev.Kind {
	case link.EventData:
		g.touch(p, now)
		g.deliver(p, ev)
	case link.EventLinkUp, link.EventTransferStarted:
		g.touch(p, now)
		g.mu.Lock()
		p.up, p.broken, p.fails = true, false, 0
		g.mu.Unlock()
	case link.EventLinkDown:
		g.mu.Lock()
		p.up, p.broken = false, true
		active := g.phase == PhaseActive && g.active == p.index
		g.mu.Unlock()
		if active {
			g.request(switchRequest{reason: ReasonSendFailure})
		}
	case link.EventTransferStopped:
		// A stopped standby is what the group wants; on the active plane it
		// means the peer will take no more data.
		g.mu.Lock()
		active := g.phase == PhaseActive && g.active == p.index
		if active {
			p.broken = true
		}
		g.mu.Unlock()
		if active {
			g.request(switchRequest{reason: ReasonSendFailure})
		}
	}
}

// deliver forwards one data frame from p to Recv. A frame from a demoted plane
// is a late acknowledgement: it is dropped by generation, never applied.
func (g *Group) deliver(p *plane, ev link.Event) {
	g.mu.Lock()
	if g.closed || g.phase != PhaseActive || g.active != p.index || p.gen != g.gen.Load() {
		g.stale++
		g.mu.Unlock()
		return
	}
	// The state lock is held across the hand-off so that no switchover can land
	// between the generation check and the consumer seeing the frame.
	select {
	case g.out <- ev:
	case <-g.shut:
	}
	g.mu.Unlock()
	g.stats.RecvFrames.Add(1)
	g.stats.QueueDepth.Store(int64(len(g.out)))
}

// push delivers a group-level event to Recv.
func (g *Group) push(ev link.Event) {
	g.stats.QueueDepth.Store(int64(len(g.out)))
	select {
	case g.out <- ev:
	case <-g.shut:
	}
}

// request hands a switchover to the supervisor without blocking.
func (g *Group) request(req switchRequest) {
	select {
	case g.requests <- req:
	case <-g.shut:
	default:
		// A request is already queued; the supervisor re-evaluates the criteria
		// on every probe interval.
	}
}

// tick runs one probe interval.
func (g *Group) tick(ctx context.Context) {
	if reason, ok := g.retry(); ok {
		g.note(g.handleSwitch(ctx, switchRequest{reason: reason}))
	}
	g.mu.Lock()
	phase, active := g.phase, g.activePlaneLocked()
	g.mu.Unlock()
	switch phase {
	case PhaseActive:
		g.checkActive(ctx, active)
		g.mu.Lock()
		stillActive := g.phase == PhaseActive
		g.mu.Unlock()
		if !stillActive {
			return
		}
		g.probeStandby(ctx)
		g.switchBack(ctx)
	case PhaseDown:
		g.recover(ctx)
	}
}

// checkActive applies criteria L2 and L3 to the active plane.
func (g *Group) checkActive(ctx context.Context, p *plane) {
	if p == nil {
		return
	}
	if stale := g.staleFor(p); stale > 0 && stale > g.policy.Tstale {
		g.note(g.handleSwitch(ctx, switchRequest{reason: ReasonStale}))
		return
	}
	if err := g.probe(ctx, p); err != nil {
		if g.failPlane(p) {
			g.note(g.handleSwitch(ctx, switchRequest{reason: ReasonProbeFailures}))
		}
		return
	}
	g.okPlane(p)
}

// probeStandby keeps the inactive plane's health current without ever sending
// user data on it.
func (g *Group) probeStandby(ctx context.Context) {
	p := g.standby()
	if p == nil {
		return
	}
	if err := g.probe(ctx, p); err != nil {
		g.failPlane(p)
		return
	}
	g.okPlane(p)
}

// switchBack returns to the preferred plane once Tdwell has elapsed and it is
// usable again.
func (g *Group) switchBack(ctx context.Context) {
	g.mu.Lock()
	preferred, active := g.planes[0], g.active
	usable := g.usableLocked(preferred)
	g.mu.Unlock()
	if active <= 0 || !usable {
		return
	}
	g.note(g.handleSwitch(ctx, switchRequest{reason: ReasonPreferred}))
}

// recover brings the group back up after both planes were down.
func (g *Group) recover(ctx context.Context) {
	var errs error
	for _, p := range g.planes {
		g.mu.Lock()
		up := p.up
		g.mu.Unlock()
		if up {
			continue
		}
		if err := g.ensureUp(ctx, p); err != nil {
			errs = errors.Join(errs, err)
			continue
		}
	}
	for _, p := range g.planes {
		if err := g.probe(ctx, p); err != nil {
			g.failPlane(p)
			continue
		}
		g.okPlane(p)
	}
	p, ok := g.candidate(ReasonRecovery)
	if !ok {
		cause := fmt.Errorf("%w: no plane recovered", ErrAllPlanesDown)
		if errs != nil {
			cause = fmt.Errorf("%w: %w", cause, errs)
		}
		g.note(cause)
		return
	}
	g.setPhase(PhaseProbing, EventRecovered, ReasonRecovery, p.Name)
	g.note(g.switchTo(ctx, p, ReasonRecovery))
}

// handleSwitch executes or defers one switchover request. It runs only in the
// supervisor goroutine.
func (g *Group) handleSwitch(ctx context.Context, req switchRequest) error {
	if err := g.rateLimited(req.reason); err != nil {
		g.deferSwitch(req.reason)
		return err
	}
	p, ok := g.candidate(req.reason)
	if !ok {
		if g.activeUsable() {
			return fmt.Errorf("%w: %s", ErrNoHealthyPlane, req.reason)
		}
		cause := fmt.Errorf("%w: %s, no plane to switch to", ErrNoHealthyPlane, req.reason)
		g.goDown(req.reason, cause)
		return cause
	}
	return g.switchTo(ctx, p, req.reason)
}

// switchTo performs the enforced switchover sequence (F10.6):
//
//  1. freeze the outbound queue;
//  2. drain the dispatch in flight and snapshot the outstanding work — with the
//     gate held nothing is in flight, which is what keeps two planes from being
//     written at once;
//  3. swap planes and bump the generation, so late acknowledgements from the old
//     plane are dropped by generation instead of applied;
//  4. re-run the initialisation hook exactly once on the new plane;
//  5. resume the queue.
func (g *Group) switchTo(ctx context.Context, p *plane, reason Reason) error {
	resume := g.gate.freeze()
	defer resume()

	g.mu.Lock()
	from, old := g.phase, g.active
	g.phase = PhaseSwitchover
	g.mu.Unlock()
	ev := EventPromote
	if from == PhaseActive {
		ev = EventFailover
	}
	g.emit(from, PhaseSwitchover, ev, reason, p.Name)

	if err := g.ensureUp(ctx, p); err != nil {
		g.abortSwitch(reason, old, err)
		return err
	}

	g.mu.Lock()
	g.active = p.index
	p.gen = g.gen.Add(1)
	g.mu.Unlock()

	if err := g.initialise(ctx, p); err != nil {
		g.mu.Lock()
		p.broken = true
		g.mu.Unlock()
		g.goDown(reason, err)
		return err
	}

	now := g.clock.Now()
	g.mu.Lock()
	g.phase = PhaseActive
	if old >= 0 && old != p.index {
		g.switches++
		g.lastSwitch = now
	}
	g.reason = reason
	g.lastErr = nil
	g.waiting = false
	g.mu.Unlock()
	g.emit(PhaseSwitchover, PhaseActive, EventSwitched, reason, p.Name)
	return nil
}

// abortSwitch handles a promotion that could not be completed: the previous
// plane keeps the session when it is still usable, otherwise the group goes
// down. A failed promotion must never cost a working session.
func (g *Group) abortSwitch(reason Reason, old int, cause error) {
	g.mu.Lock()
	restore := old >= 0 && g.usableLocked(g.planes[old])
	if restore {
		g.active = old
		g.reason = reason
		g.lastErr = cause
		g.waiting = false
	}
	g.mu.Unlock()
	if !restore {
		g.goDown(reason, cause)
		return
	}
	g.emit(PhaseSwitchover, PhaseActive, EventAborted, reason, g.planes[old].Name)
}

// activeUsable reports whether the plane in charge is still usable.
func (g *Group) activeUsable() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.active >= 0 && g.usableLocked(g.planes[g.active])
}

// ensureUp establishes the plane's link if it is not already up.
func (g *Group) ensureUp(ctx context.Context, p *plane) error {
	g.mu.Lock()
	fresh := p.up && !p.broken
	g.mu.Unlock()
	if fresh {
		return nil
	}
	if err := p.Conn.Start(ctx); err != nil {
		g.mu.Lock()
		p.up, p.broken, p.fails = false, true, g.policy.Failures
		g.mu.Unlock()
		return fmt.Errorf("%w: plane %s start: %w", ErrPlaneDown, p.Name, err)
	}
	g.mu.Lock()
	p.up, p.broken, p.fails = true, false, 0
	g.mu.Unlock()
	g.touch(p, g.clock.Now())
	return nil
}

// initialise runs the D12 hook exactly once for this switchover.
func (g *Group) initialise(ctx context.Context, p *plane) error {
	if g.policy.Initialise == nil {
		return nil
	}
	g.mu.Lock()
	g.initRuns++
	g.mu.Unlock()
	if err := g.policy.Initialise(ctx, p.Conn); err != nil {
		return fmt.Errorf("%w: plane %s: %w", ErrInitFailed, p.Name, err)
	}
	return nil
}

// probe checks one plane's liveness. A cold standby is never written to: it is
// taken to be reachable until a promotion proves otherwise. A warm plane gets
// the configured TESTFR-equivalent frame and has to have been heard from within
// Tstale.
func (g *Group) probe(ctx context.Context, p *plane) error {
	g.mu.Lock()
	up := p.up
	g.mu.Unlock()
	if !up {
		if g.policy.Mode == StandbyCold {
			return nil
		}
		return fmt.Errorf("%w: plane %s is not established", ErrPlaneDown, p.Name)
	}
	if p.Conn.State() == link.StateDown {
		return fmt.Errorf("%w: plane %s reports state down", ErrPlaneDown, p.Name)
	}
	if g.policy.Mode != StandbyWarm {
		return nil
	}
	release, err := g.gate.enter(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := p.Conn.Send(ctx, g.policy.Probe(), link.SendOptions{}); err != nil {
		return fmt.Errorf("%w: plane %s probe: %w", ErrPlaneDown, p.Name, err)
	}
	g.stats.SentFrames.Add(1)
	if silent := g.staleFor(p); silent > 0 && silent > g.policy.Tstale {
		return fmt.Errorf("%w: plane %s silent for %s", ErrPlaneDown, p.Name, silent)
	}
	return nil
}

// candidate returns the plane a switchover should activate.
func (g *Group) candidate(reason Reason) (*plane, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if reason == ReasonPreferred {
		preferred := g.planes[0]
		if preferred.index != g.active && g.usableLocked(preferred) {
			return preferred, true
		}
		return nil, false
	}
	for _, p := range g.planes {
		if p.index == g.active || !g.usableLocked(p) {
			continue
		}
		return p, true
	}
	return nil, false
}

// usableLocked reports whether p may be promoted. A cold standby is not
// started, so its reachability can only be inferred from the absence of a
// recorded failure.
func (g *Group) usableLocked(p *plane) bool {
	if p.broken || p.fails >= g.policy.Failures {
		return false
	}
	if !p.up {
		return g.policy.Mode == StandbyCold
	}
	return true
}

// rateLimited reports why a switchover is refused right now, or nil.
func (g *Group) rateLimited(reason Reason) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.rateLimitedLocked(reason)
}

// rateLimitedLocked is rateLimited with the state lock already held. A group
// without an active plane is never rate limited: coming back up must not wait.
func (g *Group) rateLimitedLocked(reason Reason) error {
	if g.active < 0 || g.lastSwitch.IsZero() {
		return nil
	}
	since := g.clock.Now().Sub(g.lastSwitch)
	if since < g.policy.TminGap {
		return fmt.Errorf("%w: %s since the last switchover, TminGap is %s", ErrRateLimited, since, g.policy.TminGap)
	}
	if reason == ReasonPreferred && since < g.policy.Tdwell {
		return fmt.Errorf("%w: %s on this plane, Tdwell is %s", ErrRateLimited, since, g.policy.Tdwell)
	}
	return nil
}

// deferSwitch records a denied switchover. A forced or preferred one is retried
// on the next probe interval; a fault-driven one is not, because the criteria
// are re-evaluated from scratch anyway.
func (g *Group) deferSwitch(reason Reason) {
	g.mu.Lock()
	if reason == ReasonForced || reason == ReasonPreferred {
		g.waiting = true
		g.pending = reason
	}
	g.suppressed++
	from := g.phase
	g.mu.Unlock()
	g.emit(from, from, EventSuppressed, reason, "")
}

// retry returns a switchover that rate limiting deferred and that is due now.
func (g *Group) retry() (Reason, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.waiting || g.rateLimitedLocked(g.pending) != nil {
		return ReasonStartup, false
	}
	g.waiting = false
	return g.pending, true
}

// goDown reports that no plane is usable: traffic fails until a probe finds one.
func (g *Group) goDown(reason Reason, cause error) {
	g.mu.Lock()
	from := g.phase
	g.phase = PhaseDown
	g.active = -1
	g.reason = reason
	g.lastErr = cause
	g.waiting = false
	g.mu.Unlock()
	ev := EventPlanesDown
	if errors.Is(cause, ErrInitFailed) {
		ev = EventInitFailed
	}
	g.emit(from, PhaseDown, ev, reason, "")
	g.push(link.Event{Kind: link.EventLinkDown, Err: cause})
}

// setPhase moves to to and reports it.
func (g *Group) setPhase(to Phase, ev Event, reason Reason, plane string) {
	g.mu.Lock()
	from := g.phase
	g.mu.Unlock()
	g.emit(from, to, ev, reason, plane)
}

// emit records and publishes one transition.
func (g *Group) emit(from, to Phase, ev Event, reason Reason, plane string) {
	g.mu.Lock()
	g.phase = to
	g.mu.Unlock()
	if g.policy.OnTransition == nil {
		return
	}
	g.policy.OnTransition(Transition{
		From:   from,
		To:     to,
		Event:  ev,
		Reason: reason,
		Plane:  plane,
		Gen:    g.gen.Load(),
		At:     g.clock.Now(),
	})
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

// failPlane records one failure signal and reports whether p crossed the
// consecutive-failure threshold.
func (g *Group) failPlane(p *plane) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	p.fails++
	return p.fails >= g.policy.Failures
}

// okPlane clears the failure streak of p.
func (g *Group) okPlane(p *plane) {
	g.mu.Lock()
	p.broken, p.fails = false, 0
	g.mu.Unlock()
}

// touch records inbound activity on p: the only evidence of a live plane that
// the group accepts.
func (g *Group) touch(p *plane, now time.Time) {
	if st := p.Conn.Stats(); st != nil {
		st.Touch(now)
	}
}

// staleFor reports how long p has been silent, or 0 when the check is disabled
// or the link does not report activity.
func (g *Group) staleFor(p *plane) time.Duration {
	if g.policy.Tstale < 0 {
		return 0
	}
	st := p.Conn.Stats()
	if st == nil {
		return 0
	}
	return st.Idle(g.clock.Now())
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
