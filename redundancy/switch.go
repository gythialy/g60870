package redundancy

import (
	"context"
	"fmt"

	"github.com/gythialy/g60870/link"
)

// This file holds the switch criteria (L1-L4) and the switchover sequence.
// Everything here runs on the supervisor goroutine, which is what keeps plane
// starts, probes and hook calls out of concurrent reach.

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
//  5. resume the queue and stop the demoted plane.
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
	var demoted *plane
	if old >= 0 && old != p.index {
		demoted = g.planes[old]
		g.switches++
		g.lastSwitch = now
	}
	g.reason = reason
	g.lastErr = nil
	g.waiting = false
	g.mu.Unlock()
	g.emit(PhaseSwitchover, PhaseActive, EventSwitched, reason, p.Name)
	g.stopDemoted(ctx, reason, demoted)
	return nil
}

// stopDemoted stops the plane a switchover demoted: the old session must not
// keep acknowledging into a void.
//
// The call runs on its own goroutine with a context bounded by
// Policy.StopTimeout, so a stuck stop frame never holds up the plane that just
// took over. The state lock is never held across the hook.
func (g *Group) stopDemoted(ctx context.Context, reason Reason, p *plane) {
	if p == nil || g.policy.Stop == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, g.policy.StopTimeout)
	// Only the supervisor goroutine reaches here, and it is counted by g.wg, so
	// the counter is non-zero and adding is safe against a concurrent Wait.
	g.wg.Go(func() {
		defer cancel()
		if err := g.policy.Stop(ctx, p.Conn); err != nil {
			g.stopFailed(reason, p, err)
			return
		}
		g.mu.Lock()
		// The next promotion restarts the link, unless this plane was already
		// promoted again while the stop was in flight.
		if g.active != p.index {
			p.stopped = true
		}
		g.mu.Unlock()
	})
}

// stopFailed reports a failed stop as a note and a same-phase transition. It is
// not fatal — the switchover already succeeded — and it runs on the stop
// goroutine, so it reports the phase without ever setting it.
func (g *Group) stopFailed(reason Reason, p *plane, err error) {
	g.note(fmt.Errorf("%w: plane %s: %w", ErrStopFailed, p.Name, err))
	if g.policy.OnTransition == nil {
		return
	}
	g.mu.Lock()
	phase := g.phase
	g.mu.Unlock()
	g.policy.OnTransition(Transition{
		From:   phase,
		To:     phase,
		Event:  EventStopFailed,
		Reason: reason,
		Plane:  p.Name,
		Gen:    g.gen.Load(),
		At:     g.clock.Now(),
	})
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

// ensureUp establishes the plane's link if it is not already up. A plane that
// was stopped after a demotion counts as not established, because resuming it
// would resume a stopped session.
func (g *Group) ensureUp(ctx context.Context, p *plane) error {
	g.mu.Lock()
	fresh := p.up && !p.broken && !p.stopped
	g.mu.Unlock()
	// A link is up before it transfers data: a passive 104 peer waits for this
	// side's STARTDT act, and until then the plane refuses I frames. Start is a
	// no-op once the plane is transferring, so ask rather than assume (issue #84).
	if fresh && p.Conn.State() == link.StateTransfer {
		return nil
	}
	if err := p.Conn.Start(ctx); err != nil {
		g.mu.Lock()
		p.up, p.broken, p.fails, p.stopped = false, true, g.policy.Failures, false
		g.mu.Unlock()
		return fmt.Errorf("%w: plane %s start: %w", ErrPlaneDown, p.Name, err)
	}
	g.mu.Lock()
	p.up, p.broken, p.fails, p.stopped = true, false, 0, false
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
