package apci

import (
	"testing"
	"time"
)

func TestFakeClockFiresInDeadlineOrder(t *testing.T) {
	c := newFakeClock()
	first := c.NewTimer(10 * time.Second)
	second := c.NewTimer(5 * time.Second)
	if got := c.pending(); got != 2 {
		t.Fatalf("pending %d, want 2", got)
	}

	c.Advance(5 * time.Second)
	select {
	case <-second.C():
	case <-time.After(time.Second):
		t.Fatal("the earlier deadline did not fire")
	}
	select {
	case <-first.C():
		t.Fatal("the later deadline fired early")
	default:
	}

	c.Advance(5 * time.Second)
	select {
	case <-first.C():
	case <-time.After(time.Second):
		t.Fatal("the later deadline did not fire")
	}
	if got := c.pending(); got != 0 {
		t.Fatalf("pending %d, want 0", got)
	}
	if first.Stop() {
		t.Fatal("Stop on a fired timer reported true")
	}
}

func TestFakeClockStop(t *testing.T) {
	c := newFakeClock()
	tm := c.NewTimer(time.Second)
	if !tm.Stop() {
		t.Fatal("Stop on a pending timer reported false")
	}
	if got := c.pending(); got != 0 {
		t.Fatalf("pending %d, want 0", got)
	}
	c.Advance(time.Second)
	select {
	case <-tm.C():
		t.Fatal("a stopped timer fired")
	default:
	}
}

func TestSystemClock(t *testing.T) {
	c := SystemClock()
	if d := time.Since(c.Now()); d < -time.Second || d > time.Second {
		t.Fatalf("Now is %v away from the system time", d)
	}
	tm := c.NewTimer(time.Hour)
	if tm.C() == nil {
		t.Fatal("timer without a channel")
	}
	if !tm.Stop() {
		t.Fatal("Stop on a fresh timer reported false")
	}
}

func TestTimerHelperDisarms(t *testing.T) {
	clk := newFakeClock()
	var tm timer
	tm.clock = clk
	if tm.armed() || tm.C() != nil {
		t.Fatal("zero timer is not disarmed")
	}
	tm.arm(time.Second)
	if !tm.armed() || tm.C() == nil {
		t.Fatal("armed timer has no channel")
	}
	tm.arm(2 * time.Second) // re-arm disarms the previous one
	if got := clk.pending(); got != 1 {
		t.Fatalf("pending %d after re-arm, want 1", got)
	}
	tm.stop()
	if tm.armed() || clk.pending() != 0 {
		t.Fatal("stop left the timer armed")
	}
}
