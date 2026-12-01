package redundancy

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gythialy/go60870/link"
)

// This file holds the per-plane readers, the supervisor loop and the liveness
// probe. The supervisor is the single owner of the state machine.

// supervise is the single owner of the state machine. It executes switchovers,
// which is what keeps every plane start, probe and hook call off the caller's
// goroutine and out of concurrent reach.
func (g *Group) supervise(ctx context.Context) {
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
		// A link that comes back up is no longer in the stopped state a
		// demotion left it in.
		p.up, p.broken, p.fails, p.stopped = true, false, 0, false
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

// probe checks one plane's liveness. A cold standby is never written to: it is
// taken to be reachable until a promotion proves otherwise. A warm plane gets
// the configured TESTFR-equivalent frame and has to have been heard from within
// Tstale. A plane that was stopped after a demotion is idle until it is
// promoted, so it has no liveness to check.
func (g *Group) probe(ctx context.Context, p *plane) error {
	g.mu.Lock()
	up, stopped := p.up, p.stopped
	g.mu.Unlock()
	if stopped {
		return nil
	}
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
