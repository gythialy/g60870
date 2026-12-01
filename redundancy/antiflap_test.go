package redundancy

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gythialy/go60870/link"
)

// TestMinGapSuppressesSecondSwitch proves TminGap: two switchovers never happen
// closer together than the configured gap, and a denied one is retried once the
// gap has elapsed rather than lost.
func TestMinGapSuppressesSecondSwitch(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Tstale = 10 * time.Minute
		p.TminGap = time.Minute
		p.Tdwell = 30 * time.Second
	})
	h.start(t)

	if err := h.g.Force(context.Background()); err != nil {
		t.Fatalf("Force: %v", err)
	}
	if got := h.status().Active; got != "B" {
		t.Fatalf("active plane = %q, want B", got)
	}

	// A second switchover inside TminGap is denied.
	err := h.g.Force(context.Background())
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("second Force = %v, want %v", err, ErrRateLimited)
	}
	st := h.status()
	if st.Active != "B" {
		t.Fatalf("active plane = %q after a denied switch, want B", st.Active)
	}
	if st.Switches != 1 {
		t.Fatalf("switches = %d, want 1", st.Switches)
	}
	if st.Suppressed < 1 {
		t.Fatalf("suppressed = %d, want at least 1", st.Suppressed)
	}
	if tr, ok := h.findTransition(EventSuppressed); !ok || tr.From != tr.To {
		t.Fatalf("suppressed transition = %+v, want a same-phase event", tr)
	}

	// Once the gap has passed the deferred switchover is executed.
	for range 3 {
		h.step(t) // 20 s, 40 s, 60 s
	}
	st = h.status()
	if st.Switches != 2 {
		t.Fatalf("switches = %d after the gap, want 2", st.Switches)
	}
	if st.Active != "A" {
		t.Fatalf("active plane = %q, want the preferred plane A", st.Active)
	}
}

// TestDwellSuppressesEarlySwitchBack proves Tdwell: after a failover the group
// stays on the standby for the dwell period even when the preferred plane looks
// healthy again.
func TestDwellSuppressesEarlySwitchBack(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Tstale = 10 * time.Minute
		p.TminGap = 5 * time.Second
		p.Tdwell = 30 * time.Second
		p.Failures = 1
	})
	h.start(t)

	// Fail over to B on the first send failure.
	h.a.setSendErr(errors.New("link reset"))
	if err := h.g.Send(context.Background(), []byte("x"), link.SendOptions{}); err == nil {
		t.Fatal("expected the send to fail")
	}
	h.waitSwitch(t, 1)
	if got := h.status().Active; got != "B" {
		t.Fatalf("active plane = %q, want B", got)
	}

	// A is healthy again, but the dwell period has not elapsed.
	h.a.setSendErr(nil)
	h.step(t) // 20 s: past TminGap, inside Tdwell
	st := h.status()
	if st.Active != "B" {
		t.Fatalf("active plane = %q after 20 s, want B: Tdwell not elapsed", st.Active)
	}
	if st.Switches != 1 {
		t.Fatalf("switches = %d inside Tdwell, want 1", st.Switches)
	}
	if st.Suppressed < 1 {
		t.Fatalf("suppressed = %d, want at least 1", st.Suppressed)
	}
	var sawPreferred bool
	for _, tr := range h.transitions() {
		if tr.Event == EventSuppressed && tr.Reason == ReasonPreferred {
			sawPreferred = true
		}
	}
	if !sawPreferred {
		t.Fatalf("no suppressed switch-back: %v", h.transitions())
	}

	// Past Tdwell the group returns to the preferred plane.
	h.step(t) // 40 s
	st = h.status()
	if st.Active != "A" {
		t.Fatalf("active plane = %q after 40 s, want A", st.Active)
	}
	if st.Switches != 2 {
		t.Fatalf("switches = %d, want 2", st.Switches)
	}
	if st.Reason != ReasonPreferred {
		t.Fatalf("reason = %s, want %s", st.Reason, ReasonPreferred)
	}
}
