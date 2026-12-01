package redundancy

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gythialy/go60870/link"
)

// TestL1SendFailureSwitchesOnce proves criterion L1: a failing send on the
// active plane, N times, produces exactly one switchover.
func TestL1SendFailureSwitchesOnce(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Tstale = 10 * time.Minute
		p.TminGap = time.Hour
		p.Tdwell = time.Hour
	})
	h.start(t)

	blackHole := errors.New("t1 expired")
	h.a.setSendErr(blackHole)
	for i := range DefaultFailures {
		err := h.g.Send(context.Background(), []byte{byte(i)}, link.SendOptions{})
		if !errors.Is(err, blackHole) {
			t.Fatalf("send %d = %v, want %v", i, err, blackHole)
		}
		if i < DefaultFailures-1 {
			if got := h.status().Switches; got != 0 {
				t.Fatalf("switched after %d failures, want %d", i+1, DefaultFailures)
			}
		}
	}
	waitFor(t, "the switchover to complete", func() bool {
		_, ok := h.findReason(EventSwitched, ReasonSendFailure)
		return ok
	})

	st := h.status()
	if st.Active != "B" {
		t.Fatalf("active plane = %q, want B", st.Active)
	}
	if st.Reason != ReasonSendFailure {
		t.Fatalf("reason = %s, want %s", st.Reason, ReasonSendFailure)
	}
	tr, ok := h.findTransition(EventFailover)
	if !ok {
		t.Fatalf("no failover transition: %v", h.transitions())
	}
	if tr.Reason != ReasonSendFailure || tr.Plane != "B" || tr.From != PhaseActive {
		t.Fatalf("failover transition = %+v, want L1 onto B from active", tr)
	}
	done, ok := h.findReason(EventSwitched, ReasonSendFailure)
	if !ok || done.Gen != 2 || done.Plane != "B" {
		t.Fatalf("switched transition = %+v, want generation 2 on B", done)
	}

	// Traffic resumes on the new plane and no second switchover happens.
	h.send(t, "after-failover")
	if got := h.b.sentCount(); got != 1 {
		t.Fatalf("plane B received %d frames, want 1", got)
	}
	if got := h.status().Switches; got != 1 {
		t.Fatalf("switches = %d, want exactly 1", got)
	}
}

// TestL2ProbeFailuresNeedConsecutiveFailures proves criterion L2 and the N
// threshold: the switch happens on the Nth consecutive probe failure, not
// before, and a good probe resets the streak.
func TestL2ProbeFailuresNeedConsecutiveFailures(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Mode = StandbyWarm
		p.Probe = func() []byte { return probePDU }
		p.Tstale = 10 * time.Minute
		p.TminGap = time.Hour
		p.Tdwell = time.Hour
	})
	h.start(t)

	broken := errors.New("probe lost")
	for i := range DefaultFailures - 1 {
		h.a.setSendErr(broken)
		h.step(t)
		if got := h.status().Switches; got != 0 {
			t.Fatalf("switched after %d probe failures, want %d", i+1, DefaultFailures)
		}
	}

	// A good probe clears the streak.
	h.a.setSendErr(nil)
	h.step(t)
	if got := h.status().Switches; got != 0 {
		t.Fatalf("switches = %d after a good probe, want 0", got)
	}

	h.a.setSendErr(broken)
	for range DefaultFailures {
		h.step(t)
	}
	h.waitSwitch(t, 1)

	st := h.status()
	if st.Active != "B" {
		t.Fatalf("active plane = %q, want B", st.Active)
	}
	if st.Reason != ReasonProbeFailures {
		t.Fatalf("reason = %s, want %s", st.Reason, ReasonProbeFailures)
	}
	tr, ok := h.findTransition(EventFailover)
	if !ok || tr.Reason != ReasonProbeFailures {
		t.Fatalf("failover transition = %+v, want L2", tr)
	}
	if st.Switches != 1 {
		t.Fatalf("switches = %d, want exactly 1", st.Switches)
	}
}

// TestL3StaleActivePlaneSwitchesOnce proves criterion L3: an active plane that
// stays silent beyond Tstale is replaced once.
func TestL3StaleActivePlaneSwitchesOnce(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Tstale = 90 * time.Second
		p.TminGap = time.Hour
		p.Tdwell = time.Hour
	})
	h.start(t)

	// Four silent intervals are still inside Tstale.
	for range 4 {
		h.step(t)
	}
	if got := h.status().Switches; got != 0 {
		t.Fatalf("switched %d times inside Tstale, want 0", got)
	}

	h.step(t) // 100 s of silence
	h.waitSwitch(t, 1)

	st := h.status()
	if st.Active != "B" {
		t.Fatalf("active plane = %q, want B", st.Active)
	}
	if st.Reason != ReasonStale {
		t.Fatalf("reason = %s, want %s", st.Reason, ReasonStale)
	}
	if tr, ok := h.findTransition(EventFailover); !ok || tr.Reason != ReasonStale {
		t.Fatalf("failover transition = %+v, want L3", tr)
	}
}

// TestL4ForcedSwitch proves criterion L4: Force moves the session and names the
// operator as the reason.
func TestL4ForcedSwitch(t *testing.T) {
	h := newHarness(t, nil)
	h.start(t)

	if err := h.g.Force(context.Background()); err != nil {
		t.Fatalf("Force: %v", err)
	}

	st := h.status()
	if st.Active != "B" {
		t.Fatalf("active plane = %q, want B", st.Active)
	}
	if st.Reason != ReasonForced {
		t.Fatalf("reason = %s, want %s", st.Reason, ReasonForced)
	}
	if st.Switches != 1 {
		t.Fatalf("switches = %d, want 1", st.Switches)
	}
	if tr, ok := h.findTransition(EventFailover); !ok || tr.Reason != ReasonForced {
		t.Fatalf("failover transition = %+v, want L4", tr)
	}

	// A forced frame goes to the new plane.
	h.send(t, "forced")
	if got := h.b.sentCount(); got != 1 {
		t.Fatalf("plane B received %d frames, want 1", got)
	}
}

// TestForcedSwitchWithoutUsableStandbyKeepsRunning proves the split-brain side
// of F10.1: a standby that cannot be promoted never takes the session away from
// a healthy active plane.
func TestForcedSwitchWithoutUsableStandbyKeepsRunning(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Tstale = 10 * time.Minute
	})
	h.b.setStartErr(errors.New("no route to B"))
	h.start(t)

	err := h.g.Force(context.Background())
	if !errors.Is(err, ErrPlaneDown) {
		t.Fatalf("Force = %v, want %v", err, ErrPlaneDown)
	}

	st := h.status()
	if st.Phase != PhaseActive || st.Active != "A" {
		t.Fatalf("phase = %s on %q, want active on A", st.Phase, st.Active)
	}
	if st.Switches != 0 {
		t.Fatalf("switches = %d, want 0", st.Switches)
	}
	if _, ok := h.findTransition(EventAborted); !ok {
		t.Fatalf("no aborted transition: %v", h.transitions())
	}
	h.send(t, "still-here")
	if got := h.a.sentCount(); got != 1 {
		t.Fatalf("plane A received %d frames, want 1", got)
	}
}

// TestProbeFailureStreakIsPerPlane proves a failed standby probe does not
// switch the session: only the active plane's health decides that.
func TestProbeFailureStreakIsPerPlane(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Mode = StandbyWarm
		p.Probe = func() []byte { return probePDU }
		p.Tstale = 10 * time.Minute
		p.TminGap = time.Hour
	})
	h.start(t)

	h.b.setState(link.StateDown) // the standby stops answering
	for range DefaultFailures + 1 {
		h.step(t)
	}
	if got := h.status().Switches; got != 0 {
		t.Fatalf("switches = %d, want 0: the standby is unhealthy, not the session", got)
	}
	if got := h.status().Active; got != "A" {
		t.Fatalf("active plane = %q, want A", got)
	}
}
