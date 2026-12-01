package redundancy

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gythialy/go60870/link"
)

// TestStartActivatesPreferredPlaneOnly proves F10.1: the group comes up on the
// preferred plane, runs the initialisation hook once and leaves the standby
// untouched.
func TestStartActivatesPreferredPlaneOnly(t *testing.T) {
	h := newHarness(t, nil)
	h.start(t)

	st := h.status()
	if st.Phase != PhaseActive {
		t.Fatalf("phase = %s, want active", st.Phase)
	}
	if st.Active != "A" {
		t.Fatalf("active plane = %q, want A", st.Active)
	}
	if st.Gen != 1 {
		t.Fatalf("generation = %d, want 1", st.Gen)
	}
	if st.Switches != 0 {
		t.Fatalf("switches = %d, want 0 on first activation", st.Switches)
	}
	if st.Initialisations != 1 {
		t.Fatalf("initialisations = %d, want 1", st.Initialisations)
	}
	if got := h.a.startCount(); got != 1 {
		t.Fatalf("plane A started %d times, want 1", got)
	}
	if got := h.b.startCount(); got != 0 {
		t.Fatalf("plane B started %d times, want 0: a cold standby is never started", got)
	}
	if got := h.b.sentCount(); got != 0 {
		t.Fatalf("plane B received %d frames, want 0", got)
	}
	if got := h.g.State(); got != link.StateTransfer {
		t.Fatalf("link state = %v, want transfer", got)
	}
	if hooks := h.hooks(); !slices.Equal(hooks, []string{"A"}) {
		t.Fatalf("hook ran on %v, want [A]", hooks)
	}

	// The named edge sequence of the documented state machine.
	want := []Event{EventStart, EventPromote, EventSwitched}
	var got []Event
	for _, tr := range h.transitions() {
		got = append(got, tr.Event)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("transitions = %v, want %v", got, want)
	}
	if first := h.transitions()[0]; first.From != PhaseCold || first.To != PhaseProbing {
		t.Fatalf("first transition = %s -> %s, want cold -> probing", first.From, first.To)
	}
}

// TestSendGoesToActivePlane proves that only the active plane is written.
func TestSendGoesToActivePlane(t *testing.T) {
	h := newHarness(t, nil)
	h.start(t)

	h.send(t, "a1")
	h.send(t, "a2")

	if got := h.a.sentCount(); got != 2 {
		t.Fatalf("plane A received %d frames, want 2", got)
	}
	if got := h.b.sentCount(); got != 0 {
		t.Fatalf("plane B received %d frames, want 0", got)
	}
	if got := h.g.Stats().SentFrames.Load(); got != 2 {
		t.Fatalf("group sent %d frames, want 2", got)
	}
}

// TestColdStandbyIsProbedWithoutTraffic proves F10.3 for the default mode: a
// cold standby receives nothing at all, not even probes.
func TestColdStandbyIsProbedWithoutTraffic(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Tstale = 10 * time.Minute // keep L3 out of this test
	})
	h.start(t)

	h.step(t)
	h.step(t)
	h.step(t)

	if got := h.b.sentCount(); got != 0 {
		t.Fatalf("cold standby received %d frames, want 0", got)
	}
	if got := h.a.sentCount(); got != 0 {
		t.Fatalf("plane A received %d frames, want 0: probes are passive in cold mode", got)
	}
	if got := h.status().Switches; got != 0 {
		t.Fatalf("switches = %d, want 0", got)
	}
}

// TestWarmStandbyIsProbedWithTestFR proves F10.3 for warm mode: both planes get
// the configured TESTFR-equivalent frame and the standby still gets no user
// data.
func TestWarmStandbyIsProbedWithTestFR(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Mode = StandbyWarm
		p.Probe = func() []byte { return probePDU }
		p.Tstale = 10 * time.Minute
	})
	if got := h.status().Phase; got != PhaseWarm {
		t.Fatalf("initial phase = %s, want warm", got)
	}
	h.start(t)

	if got := h.b.startCount(); got != 1 {
		t.Fatalf("warm standby started %d times, want 1", got)
	}
	h.step(t)

	for _, f := range []*fakeConn{h.a, h.b} {
		pdus := f.sentPDUs()
		if len(pdus) != 1 || string(pdus[0]) != string(probePDU) {
			t.Fatalf("plane %s sent %q, want one probe %q", f.name, pdus, probePDU)
		}
	}
	if got := h.status().Active; got != "A" {
		t.Fatalf("active plane = %q, want A", got)
	}
	if hooks := h.hooks(); !slices.Equal(hooks, []string{"A"}) {
		t.Fatalf("hook ran on %v, want [A]: only the active plane is initialised", hooks)
	}
}

// TestBothPlanesDownStaysDown proves the non-happy path of F10.1: with no plane
// left the group reports why and fails traffic until a plane answers again.
func TestBothPlanesDownStaysDown(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Tstale = 10 * time.Minute
		p.Failures = 1
	})
	h.b.setStartErr(errors.New("no route"))
	h.start(t)

	// Plane A's link dies: the sends fail and the probe sees a down link.
	h.a.setState(link.StateDown)
	wantErr := errors.New("black hole")
	h.a.setSendErr(wantErr)
	if err := h.g.Send(context.Background(), []byte("x"), link.SendOptions{}); !errors.Is(err, wantErr) {
		t.Fatalf("Send error = %v, want %v", err, wantErr)
	}

	waitFor(t, "the group to go down", func() bool {
		_, ok := h.findTransition(EventPlanesDown)
		return ok
	})

	st := h.status()
	if st.Active != "" {
		t.Fatalf("active plane = %q, want none", st.Active)
	}
	if st.Reason != ReasonSendFailure {
		t.Fatalf("reason = %s, want %s", st.Reason, ReasonSendFailure)
	}
	if !errors.Is(st.Err, ErrPlaneDown) {
		t.Fatalf("err = %v, want it to wrap %v", st.Err, ErrPlaneDown)
	}
	if _, ok := h.findTransition(EventPlanesDown); !ok {
		t.Fatalf("no planes-down transition: %v", h.transitions())
	}
	if err := h.g.Send(context.Background(), []byte("x"), link.SendOptions{}); !errors.Is(err, ErrAllPlanesDown) {
		t.Fatalf("Send while down = %v, want %v", err, ErrAllPlanesDown)
	}
	if got := h.g.State(); got != link.StateDown {
		t.Fatalf("link state while down = %v, want down", got)
	}
	select {
	case ev := <-h.g.Recv():
		if ev.Kind != link.EventLinkDown || !errors.Is(ev.Err, ErrPlaneDown) {
			t.Fatalf("Recv = %+v, want link-down carrying the cause", ev)
		}
	case <-time.After(testGuard):
		t.Fatal("no link-down event reported")
	}

	// A plane answering again brings the group back, without waiting for any
	// rate limit: a down group must recover.
	h.a.setState(link.StateTransfer)
	h.a.setSendErr(nil)
	h.step(t)

	st = h.status()
	if st.Phase != PhaseActive || st.Active != "A" {
		t.Fatalf("phase = %s on plane %q, want active on A", st.Phase, st.Active)
	}
	if st.Reason != ReasonRecovery {
		t.Fatalf("reason = %s, want %s", st.Reason, ReasonRecovery)
	}
	if _, ok := h.findTransition(EventRecovered); !ok {
		t.Fatalf("no recovered transition: %v", h.transitions())
	}
}

// TestInitialisationHookRunsOncePerSwitch proves F10.4: the hook runs exactly
// once per switchover, on the plane that just became active.
func TestInitialisationHookRunsOncePerSwitch(t *testing.T) {
	h := newHarness(t, nil)
	h.start(t)
	if err := h.g.Force(context.Background()); err != nil {
		t.Fatalf("Force: %v", err)
	}

	st := h.status()
	if st.Active != "B" {
		t.Fatalf("active plane = %q, want B", st.Active)
	}
	if st.Initialisations != 2 {
		t.Fatalf("initialisations = %d, want 2", st.Initialisations)
	}
	if hooks := h.hooks(); !slices.Equal(hooks, []string{"A", "B"}) {
		t.Fatalf("hook ran on %v, want [A B]", hooks)
	}
	if st.Gen != 2 {
		t.Fatalf("generation = %d, want 2", st.Gen)
	}
	if st.Switches != 1 {
		t.Fatalf("switches = %d, want 1", st.Switches)
	}
}

// TestInitialisationFailureTakesTheGroupDown proves the hook error is reported
// rather than swallowed.
func TestInitialisationFailureTakesTheGroupDown(t *testing.T) {
	h := newHarness(t, nil)
	h.start(t)
	h.setHookErr(errors.New("interrogation refused"))
	if err := h.g.Force(context.Background()); !errors.Is(err, ErrInitFailed) {
		t.Fatalf("Force = %v, want %v", err, ErrInitFailed)
	}

	st := h.status()
	if st.Phase != PhaseDown {
		t.Fatalf("phase = %s, want down", st.Phase)
	}
	if !errors.Is(st.Err, ErrInitFailed) {
		t.Fatalf("err = %v, want it to wrap %v", st.Err, ErrInitFailed)
	}
	if _, ok := h.findTransition(EventInitFailed); !ok {
		t.Fatalf("no init-failed transition: %v", h.transitions())
	}
}

// TestGenerationRejectsLateAck proves the generation guard: a frame from a
// demoted plane is dropped, while the same frame from the active plane is
// delivered.
func TestGenerationRejectsLateAck(t *testing.T) {
	h := newHarness(t, nil)
	h.start(t)
	if err := h.g.Force(context.Background()); err != nil {
		t.Fatalf("Force: %v", err)
	}
	if st := h.status(); st.Gen != 2 || st.Active != "B" {
		t.Fatalf("gen = %d on %q, want gen 2 on B", st.Gen, st.Active)
	}

	// A late acknowledgement on the plane that was demoted.
	h.a.push(link.Event{Kind: link.EventData, PDU: []byte("late-ack")})
	waitFor(t, "the stale frame to be counted", func() bool {
		return h.status().StaleDropped == 1
	})
	select {
	case ev := <-h.g.Recv():
		t.Fatalf("demoted plane's frame was applied: %+v", ev)
	default:
	}

	// The same frame on the active plane is delivered.
	h.b.push(link.Event{Kind: link.EventData, PDU: []byte("fresh")})
	select {
	case ev := <-h.g.Recv():
		if string(ev.PDU) != "fresh" {
			t.Fatalf("Recv = %q, want fresh", ev.PDU)
		}
	case <-time.After(testGuard):
		t.Fatal("frame from the active plane was not delivered")
	}
	if got := h.status().StaleDropped; got != 1 {
		t.Fatalf("stale dropped = %d, want 1", got)
	}
}

// TestNoConcurrentSend proves the split-brain guard: Send calls never overlap,
// not even across a switchover that runs the initialisation hook.
func TestNoConcurrentSend(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Tstale = 10 * time.Minute
		p.TminGap = time.Nanosecond
		p.Tdwell = time.Nanosecond
	})
	h.hookWrites() // the hook talks to the new plane too
	h.start(t)

	const senders, frames = 8, 20
	done := make(chan struct{})
	var wg sync.WaitGroup
	for i := range senders {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for range frames {
				<-done
				_ = h.g.Send(context.Background(), []byte{byte(id)}, link.SendOptions{})
			}
		}(i)
	}
	close(done) // release the senders

	// Switch planes underneath the senders, twice. The jump moves virtual time
	// past TminGap without running a probe interval.
	if err := h.g.Force(context.Background()); err != nil {
		t.Fatalf("Force: %v", err)
	}
	h.clock.Jump(h.tprobe)
	if err := h.g.Force(context.Background()); err != nil {
		t.Fatalf("second Force: %v", err)
	}
	wg.Wait()

	if got := h.wire.max.Load(); got != 1 {
		t.Fatalf("observed %d concurrent Send calls across the planes, want 1", got)
	}
	if switches := h.status().Switches; switches < 2 {
		t.Fatalf("switches = %d, want at least 2", switches)
	}
}

// TestPriorityOrderSelectsTheActivePlane proves the priority order decides which
// plane carries the session.
func TestPriorityOrderSelectsTheActivePlane(t *testing.T) {
	wire := &concurrency{}
	a := newFakeConn("A", wire)
	b := newFakeConn("B", wire)
	g, err := NewPlanes(
		Plane{Name: "A", Conn: a, Priority: 1},
		Plane{Name: "B", Conn: b, Priority: 0},
		Policy{Clock: newFakeClock()},
	)
	if err != nil {
		t.Fatalf("NewPlanes: %v", err)
	}
	defer func() { _ = g.Close() }()
	if err := g.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := g.Status().Active; got != "B" {
		t.Fatalf("active plane = %q, want B: it has the better priority", got)
	}
}

// TestOutboundQueueFreezesDuringSwitchover proves step 1 of the switchover
// order: a PDU submitted while the hook runs is held, never dispatched on the
// old plane, and leaves on the new one once the queue resumes.
func TestOutboundQueueFreezesDuringSwitchover(t *testing.T) {
	h := newHarness(t, nil)
	h.hookWrites()
	h.start(t)
	entered, release := h.blockHook()

	forced := make(chan error, 1)
	go func() { forced <- h.g.Force(context.Background()) }()
	<-entered // the hook is running, so the queue is frozen
	if got := h.g.State(); got != link.StateLinkUp {
		t.Fatalf("link state during a switchover = %v, want link up", got)
	}

	sent := make(chan error, 1)
	go func() {
		sent <- h.g.Send(context.Background(), []byte("during-switch"), link.SendOptions{})
	}()
	// A negative assertion needs a bound: the send must not complete while the
	// switchover holds the queue.
	select {
	case err := <-sent:
		t.Fatalf("Send returned during the switchover: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	release()
	if err := <-forced; err != nil {
		t.Fatalf("Force: %v", err)
	}
	if err := <-sent; err != nil {
		t.Fatalf("Send after the switchover: %v", err)
	}

	// The hook's own frame went to B first; the queued PDU followed it.
	if got := h.b.sentPDUs(); len(got) != 2 || string(got[0]) != "init" || string(got[1]) != "during-switch" {
		t.Fatalf("plane B frames = %q, want [init during-switch]", got)
	}
	if got := h.a.sentPDUs(); len(got) != 1 || string(got[0]) != "init" {
		t.Fatalf("plane A frames = %q, want only the startup hook frame", got)
	}
	if st := h.status(); st.Active != "B" || st.Switches != 1 {
		t.Fatalf("status = %s on %q after %d switches, want active on B after 1", st.Phase, st.Active, st.Switches)
	}
}

// TestPlaneLinkEventsDriveHealth proves the group consumes plane-level link
// events instead of passing them on: a failure on the active plane becomes a
// switchover and a demoted plane's events only move its health.
func TestPlaneLinkEventsDriveHealth(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Tstale = 10 * time.Minute
		p.TminGap = time.Hour
		p.Tdwell = time.Hour
	})
	h.start(t)

	// The peer on the active plane reports a lost link: criterion L1.
	h.a.push(link.Event{Kind: link.EventLinkDown, Err: errors.New("peer reset")})
	h.waitSwitch(t, 1)
	if got := h.status().Active; got != "B" {
		t.Fatalf("active plane = %q, want B", got)
	}
	select {
	case ev := <-h.g.Recv():
		t.Fatalf("plane-level event leaked to the consumer: %+v", ev)
	default:
	}

	// The demoted plane coming back changes nothing about the session.
	h.a.push(link.Event{Kind: link.EventTransferStarted})
	h.step(t)
	if got := h.status().Active; got != "B" {
		t.Fatalf("active plane = %q, want B", got)
	}

	// A stopped standby is what the group wants, so it is not a fault.
	h.a.push(link.Event{Kind: link.EventTransferStopped})
	h.step(t)
	if got := h.status().Active; got != "B" {
		t.Fatalf("active plane = %q after a stopped standby, want B", got)
	}
	if got := h.status().Switches; got != 1 {
		t.Fatalf("switches = %d, want 1", got)
	}
}

// TestPlaneRecvClosedForcesSwitch proves a plane that stops delivering events is
// treated as lost.
func TestPlaneRecvClosedForcesSwitch(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Tstale = 10 * time.Minute
		p.TminGap = time.Hour
		p.Tdwell = time.Hour
	})
	h.start(t)

	close(h.a.recv)
	h.waitSwitch(t, 1)
	if got := h.status().Active; got != "B" {
		t.Fatalf("active plane = %q, want B", got)
	}
	h.send(t, "on-b")
	if got := h.b.sentCount(); got != 1 {
		t.Fatalf("plane B received %d frames, want 1", got)
	}
}

// TestSwitchRequestWithoutCandidateKeepsRunning proves a stale active plane is
// not abandoned when the standby cannot be promoted: the session keeps running
// and the refusal is reported.
func TestSwitchRequestWithoutCandidateKeepsRunning(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Mode = StandbyWarm
		p.Probe = func() []byte { return probePDU }
		p.Tstale = 90 * time.Second
		p.TminGap = time.Hour
		p.Tdwell = time.Hour
	})
	h.b.setStartErr(errors.New("no route to B")) // the standby cannot be promoted
	h.start(t)

	for range 5 { // past Tstale
		h.step(t)
	}

	st := h.status()
	if st.Phase != PhaseActive || st.Active != "A" {
		t.Fatalf("phase = %s on %q, want active on A", st.Phase, st.Active)
	}
	if !errors.Is(st.Err, ErrNoHealthyPlane) {
		t.Fatalf("err = %v, want it to wrap %v", st.Err, ErrNoHealthyPlane)
	}
	if st.Switches != 0 {
		t.Fatalf("switches = %d, want 0", st.Switches)
	}
}

// TestStaleCheckDisabled proves a negative Tstale turns criterion L3 off.
func TestStaleCheckDisabled(t *testing.T) {
	h := newHarness(t, func(p *Policy) {
		p.Tstale = -1
		p.TminGap = time.Hour
	})
	h.start(t)

	for range 10 { // far beyond any staleness limit
		h.step(t)
	}
	if got := h.status().Switches; got != 0 {
		t.Fatalf("switches = %d with the stale check disabled, want 0", got)
	}
}

// TestSystemClock proves the production clock needs no wall-clock wait: the
// timer is stopped before it can fire.
func TestSystemClock(t *testing.T) {
	c := SystemClock()
	if now := c.Now(); now.IsZero() {
		t.Fatal("Now returned the zero time")
	}
	tm := c.NewTimer(time.Hour)
	if tm.C() == nil {
		t.Fatal("timer has no expiry channel")
	}
	if !tm.Stop() {
		t.Fatal("Stop reported a timer that had already fired")
	}
}

// TestNames pins the names that appear in transitions and errors.
func TestNames(t *testing.T) {
	phases := map[Phase]string{
		PhaseCold: "cold", PhaseWarm: "warm", PhaseProbing: "probing",
		PhaseSwitchover: "switchover", PhaseActive: "active", PhaseDown: "down",
	}
	for p, want := range phases {
		if got := p.String(); got != want {
			t.Fatalf("Phase(%d).String() = %q, want %q", p, got, want)
		}
	}
	events := map[Event]string{
		EventStart: "start", EventPromote: "promote", EventFailover: "failover",
		EventSwitched: "switched", EventAborted: "aborted", EventSuppressed: "suppressed",
		EventPlanesDown: "planes-down", EventInitFailed: "init-failed", EventRecovered: "recovered",
	}
	for e, want := range events {
		if got := e.String(); got != want {
			t.Fatalf("Event(%d).String() = %q, want %q", e, got, want)
		}
	}
	reasons := map[Reason]string{
		ReasonStartup: "startup", ReasonSendFailure: "L1 send failure",
		ReasonProbeFailures: "L2 probe failures", ReasonStale: "L3 stale active plane",
		ReasonForced: "L4 operator forced", ReasonPreferred: "priority switch-back",
		ReasonRecovery: "recovery",
	}
	for r, want := range reasons {
		if got := r.String(); got != want {
			t.Fatalf("Reason(%d).String() = %q, want %q", r, got, want)
		}
	}
	if got := StandbyWarm.String(); got != "warm" {
		t.Fatalf("StandbyWarm = %q, want warm", got)
	}
	if got := StandbyCold.String(); got != "cold" {
		t.Fatalf("StandbyCold = %q, want cold", got)
	}
}

// TestCloseIsIdempotent proves Close stops the goroutines and both planes once.
func TestCloseIsIdempotent(t *testing.T) {
	h := newHarness(t, nil)
	before := runtime.NumGoroutine()
	h.start(t)

	if err := h.g.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := h.g.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if got := h.a.closeCount(); got != 1 {
		t.Fatalf("plane A closed %d times, want 1", got)
	}
	if got := h.b.closeCount(); got != 1 {
		t.Fatalf("plane B closed %d times, want 1", got)
	}
	if _, ok := <-h.g.Recv(); ok {
		t.Fatal("Recv still open after Close")
	}
	if err := h.g.Send(context.Background(), []byte("x"), link.SendOptions{}); !errors.Is(err, link.ErrClosed) {
		t.Fatalf("Send after Close = %v, want %v", err, link.ErrClosed)
	}
	if err := h.g.Force(context.Background()); !errors.Is(err, link.ErrClosed) {
		t.Fatalf("Force after Close = %v, want %v", err, link.ErrClosed)
	}
	waitFor(t, "the group's goroutines to exit", func() bool {
		return runtime.NumGoroutine() <= before
	})
}

// TestNewRejectsBadConfiguration proves construction failures are explicit.
func TestNewRejectsBadConfiguration(t *testing.T) {
	wire := &concurrency{}
	a := newFakeConn("A", wire)
	if _, err := New(nil, a, Policy{}); !errors.Is(err, ErrNoPlane) {
		t.Fatalf("New(nil) = %v, want %v", err, ErrNoPlane)
	}
	if _, err := New(a, a, Policy{}); !errors.Is(err, ErrSameLink) {
		t.Fatalf("New(a, a) = %v, want %v", err, ErrSameLink)
	}
	if _, err := New(a, newFakeConn("B", wire), Policy{Failures: -1}); !errors.Is(err, ErrBadPolicy) {
		t.Fatalf("New(bad policy) = %v, want %v", err, ErrBadPolicy)
	}
	if _, err := New(a, newFakeConn("B", wire), Policy{Mode: StandbyWarm}); !errors.Is(err, ErrBadPolicy) {
		t.Fatalf("New(warm without probe) = %v, want %v", err, ErrBadPolicy)
	}
}
