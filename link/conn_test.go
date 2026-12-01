package link_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gythialy/go60870/link"
)

// TestStatsZeroValue checks that a Stats a caller never touched reports no
// idle time instead of the time since the unix epoch.
func TestStatsZeroValue(t *testing.T) {
	var s link.Stats
	now := time.Now()
	if got := s.Idle(now); got != 0 {
		t.Fatalf("Idle on a zero Stats = %v, want 0", got)
	}
	if got := s.Idle(time.Time{}); got != 0 {
		t.Fatalf("Idle on a zero Stats at the zero time = %v, want 0", got)
	}
	if got := s.LastActivity.Load(); got != 0 {
		t.Fatalf("LastActivity on a zero Stats = %d, want 0", got)
	}
}

// TestStatsTouchAndIdle pins the value Touch stores and the duration Idle
// derives from it, including sub-second precision.
func TestStatsTouchAndIdle(t *testing.T) {
	var s link.Stats
	t0 := time.Unix(1_700_000_000, 123_456_789)
	s.Touch(t0)
	if got, want := s.LastActivity.Load(), t0.UnixNano(); got != want {
		t.Fatalf("LastActivity = %d, want %d", got, want)
	}
	for _, elapsed := range []time.Duration{0, time.Millisecond, 250 * time.Millisecond, 1500 * time.Millisecond, time.Hour} {
		if got := s.Idle(t0.Add(elapsed)); got != elapsed {
			t.Fatalf("Idle(t0+%v) = %v, want %v", elapsed, got, elapsed)
		}
	}
}

// TestStatsIdleMonotonic checks that Idle never runs backwards while the clock
// moves forward and that a later Touch restarts the measurement.
func TestStatsIdleMonotonic(t *testing.T) {
	var s link.Stats
	t0 := time.Unix(1_700_000_000, 0)
	s.Touch(t0)

	prev := time.Duration(-1)
	for i := range 10 {
		now := t0.Add(time.Duration(i) * 100 * time.Millisecond)
		got := s.Idle(now)
		if got < prev {
			t.Fatalf("Idle at step %d = %v, less than the previous %v", i, got, prev)
		}
		if want := time.Duration(i) * 100 * time.Millisecond; got != want {
			t.Fatalf("Idle at step %d = %v, want %v", i, got, want)
		}
		prev = got
	}

	later := t0.Add(time.Hour)
	s.Touch(later)
	if got := s.Idle(later); got != 0 {
		t.Fatalf("Idle right after a second Touch = %v, want 0", got)
	}
	if got := s.Idle(later.Add(2 * time.Second)); got != 2*time.Second {
		t.Fatalf("Idle 2s after the second Touch = %v, want 2s", got)
	}
}

// TestStatsIdleNegativeElapsed pins what a clock that steps backwards produces:
// Idle reports the negative duration as it is. A caller that feeds Idle a
// timestamp from another clock must treat a negative result as "just active";
// the helpers do not clamp it.
func TestStatsIdleNegativeElapsed(t *testing.T) {
	var s link.Stats
	t0 := time.Unix(1_700_000_000, 0)
	s.Touch(t0)
	if got, want := s.Idle(t0.Add(-250*time.Millisecond)), -250*time.Millisecond; got != want {
		t.Fatalf("Idle before the last Touch = %v, want %v", got, want)
	}
}

// TestStatsCounters checks that the counters a Conn increments start at zero
// and stay independent, and that a queue depth may go negative while a queue
// drains.
func TestStatsCounters(t *testing.T) {
	var s link.Stats
	s.SentFrames.Add(1)
	s.RecvFrames.Add(2)
	s.QueueDepth.Add(-1)
	if v := s.SentFrames.Load(); v != 1 {
		t.Fatalf("SentFrames = %d, want 1", v)
	}
	if v := s.RecvFrames.Load(); v != 2 {
		t.Fatalf("RecvFrames = %d, want 2", v)
	}
	if v := s.Retransmits.Load(); v != 0 {
		t.Fatalf("Retransmits = %d, want 0", v)
	}
	if v := s.QueueDepth.Load(); v != -1 {
		t.Fatalf("QueueDepth = %d, want -1", v)
	}
}

// TestStatsConcurrentUse checks the concurrency the contract promises: several
// goroutines record activity while another reads it, with no lock in sight.
func TestStatsConcurrentUse(t *testing.T) {
	var s link.Stats
	stop := make(chan struct{})
	var readers, writers sync.WaitGroup
	readers.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				_ = s.Idle(time.Now())
			}
		}
	})
	for range 4 {
		writers.Go(func() {
			for range 100 {
				s.Touch(time.Now())
				s.SentFrames.Add(1)
			}
		})
	}
	writers.Wait()
	close(stop)
	readers.Wait()
	if got := s.SentFrames.Load(); got != 400 {
		t.Fatalf("SentFrames = %d, want 400", got)
	}
	if got := s.Idle(time.Now().Add(time.Hour)); got <= 0 {
		t.Fatalf("Idle an hour into the future = %v, want a positive duration", got)
	}
}

// TestEnumDefaults documents the enum values the two protocol profiles depend
// on: the zero State is "down", the zero event is a data unit and the 101
// classes keep their wire coding.
func TestEnumDefaults(t *testing.T) {
	var state link.State
	if state != link.StateDown {
		t.Fatalf("zero State = %d, want StateDown", state)
	}
	if link.StateLinkUp == link.StateTransfer || link.StateDown == link.StateLinkUp {
		t.Fatal("link states are not distinct")
	}
	var kind link.EventKind
	if kind != link.EventData {
		t.Fatalf("zero EventKind = %d, want EventData", kind)
	}
	if link.Class1 != 1 || link.Class2 != 2 {
		t.Fatalf("classes = %d, %d, want 1 and 2", link.Class1, link.Class2)
	}
}

// TestSentinelIdentity checks that every sentinel is a non-nil error, matches
// itself through errors.Is, survives wrapping and stays distinguishable from
// its siblings, because callers branch on errors.Is rather than on strings.
func TestSentinelIdentity(t *testing.T) {
	sentinels := []struct {
		name string
		err  error
	}{
		{"ErrClosed", link.ErrClosed},
		{"ErrStopped", link.ErrStopped},
		{"ErrTimeout", link.ErrTimeout},
		{"ErrStandby", link.ErrStandby},
		{"ErrBusy", link.ErrBusy},
	}
	for _, s := range sentinels {
		if s.err == nil {
			t.Fatalf("%s is nil", s.name)
		}
		if s.err.Error() == "" {
			t.Fatalf("%s has an empty message", s.name)
		}
		if !errors.Is(s.err, s.err) {
			t.Fatalf("errors.Is(%s, %s) = false", s.name, s.name)
		}
		wrapped := fmt.Errorf("sending frame: %w", s.err)
		if !errors.Is(wrapped, s.err) {
			t.Fatalf("a wrapped %s does not match it", s.name)
		}
		for _, other := range sentinels {
			if other.name == s.name {
				continue
			}
			if errors.Is(s.err, other.err) {
				t.Fatalf("%s matches %s", s.name, other.name)
			}
			if s.err.Error() == other.err.Error() {
				t.Fatalf("%s and %s share the message %q", s.name, other.name, s.err.Error())
			}
		}
	}
}

// fakeConn is the smallest type that satisfies link.Conn. It runs nothing in
// the background, which is all a contract test needs.
type fakeConn struct {
	stats  link.Stats
	events chan link.Event
}

func newFakeConn() *fakeConn { return &fakeConn{events: make(chan link.Event, 1)} }

func (c *fakeConn) Start(context.Context) error { return nil }

func (c *fakeConn) Send(context.Context, []byte, link.SendOptions) error { return nil }

func (c *fakeConn) Recv() <-chan link.Event { return c.events }

func (c *fakeConn) State() link.State { return link.StateTransfer }

func (c *fakeConn) Stats() *link.Stats { return &c.stats }

func (c *fakeConn) Close() error { return nil }

// The contract cannot grow a method without every implementation noticing.
var _ link.Conn = (*fakeConn)(nil)

// TestConnThroughFake exercises the contract through the interface so the fake
// stays a faithful stand-in and the assertion above stays honest.
func TestConnThroughFake(t *testing.T) {
	fake := newFakeConn()
	var c link.Conn = fake
	if err := c.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	opts := link.SendOptions{Class: link.Class1, NoReply: true, Addr: 7}
	if err := c.Send(t.Context(), []byte{0x68, 0x04}, opts); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if got := c.State(); got != link.StateTransfer {
		t.Fatalf("State = %d, want StateTransfer", got)
	}
	c.Stats().Touch(time.Unix(1_700_000_000, 0))
	if got := c.Stats().Idle(time.Unix(1_700_000_001, 0)); got != time.Second {
		t.Fatalf("Idle = %v, want 1s", got)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// A real implementation delivers events in order and closes the channel
	// when the link stops; the fake must at least deliver one.
	fake.events <- link.Event{Kind: link.EventLinkDown, Err: link.ErrTimeout}
	got := <-c.Recv()
	if got.Kind != link.EventLinkDown || !errors.Is(got.Err, link.ErrTimeout) {
		t.Fatalf("event = %+v, want a link-down carrying ErrTimeout", got)
	}
}
