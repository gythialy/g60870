package apci

import (
	"bytes"
	"context"
	"errors"
	"net"
	"runtime"
	"testing"
	"time"

	"github.com/gythialy/g60870/link"
)

// interrogationASDU is a well formed C_IC_NA_1 request with a known type id.
var interrogationASDU = []byte{0x64, 0x01, 0x06, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x14}

// finish closes the session and the peer and asserts nothing is left running.
func finish(t *testing.T, c *Conn, p *peer, before int) {
	t.Helper()
	_ = c.Close()
	p.close()
	checkGoroutines(t, before)
}

func TestSendBeforeStartIsRejected(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _, p := newPipeSession(t, testOptions())
	waitEvent(t, c.Recv(), link.EventLinkUp)

	err := c.Send(t.Context(), interrogationASDU, link.SendOptions{})
	if !errors.Is(err, link.ErrStopped) {
		t.Fatalf("want link.ErrStopped, got %v", err)
	}
	if got := c.Stats().SentFrames.Load(); got != 0 {
		t.Fatalf("%d frames written before STARTDT", got)
	}
	if got := c.State(); got != link.StateLinkUp {
		t.Fatalf("state %v, want link up", got)
	}
	p.silent()
	finish(t, c, p, before)
}

func TestStartConfirmsTransfer(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _, p := newPipeSession(t, testOptions())

	startTransfer(t, c, p)
	waitEvent(t, c.Recv(), link.EventTransferStarted)
	if got := c.State(); got != link.StateTransfer {
		t.Fatalf("state %v, want transfer", got)
	}
	if err := c.Send(t.Context(), interrogationASDU, link.SendOptions{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	f := p.next()
	if f.Format != FormatI || f.Send != 0 || f.Recv != 0 {
		t.Fatalf("want I(ns=0 nr=0), got %v", f)
	}
	if !bytes.Equal(f.ASDU, interrogationASDU) {
		t.Fatalf("asdu % x, want % x", f.ASDU, interrogationASDU)
	}
	finish(t, c, p, before)
}

func TestStartIsIdempotentInTransfer(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _, p := newPipeSession(t, testOptions())
	startTransfer(t, c, p)

	if err := c.Start(t.Context()); err != nil {
		t.Fatalf("second start: %v", err)
	}
	p.silent() // no second STARTDT act
	finish(t, c, p, before)
}

func TestSendWindowBlocksAndUnblocks(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	opts.K = 2
	opts.W = 1
	c, _, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	ctx := t.Context()
	for _, b := range [][]byte{{0x01}, {0x02}} {
		if err := c.Send(ctx, b, link.SendOptions{}); err != nil {
			t.Fatalf("send: %v", err)
		}
	}
	if f := p.next(); f.Send != 0 {
		t.Fatalf("first frame %v", f)
	}
	if f := p.next(); f.Send != 1 {
		t.Fatalf("second frame %v", f)
	}

	// The window is full: the third send must wait, and nothing may be written.
	held := make(chan error, 1)
	go func() { held <- c.Send(ctx, []byte{0x03}, link.SendOptions{}) }()
	select {
	case err := <-held:
		t.Fatalf("send returned with a full window: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	p.silent()
	if got := c.Stats().QueueDepth.Load(); got != 1 {
		t.Fatalf("queue depth %d, want 1", got)
	}

	// An acknowledgement releases the window and the held frame.
	p.send(SFrame(2))
	f := p.next()
	if f.Send != 2 || !bytes.Equal(f.ASDU, []byte{0x03}) {
		t.Fatalf("released frame %v", f)
	}
	select {
	case err := <-held:
		if err != nil {
			t.Fatalf("held send: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("held send never returned")
	}
	finish(t, c, p, before)
}

func TestSendWindowContextCancel(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	opts.K = 1
	opts.W = 1
	c, _, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	if err := c.Send(t.Context(), []byte{0x01}, link.SendOptions{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	p.next()

	ctx, cancel := context.WithCancel(t.Context())
	held := make(chan error, 1)
	go func() { held <- c.Send(ctx, []byte{0x02}, link.SendOptions{}) }()
	select {
	case err := <-held:
		t.Fatalf("send returned with a full window: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-held:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want context.Canceled, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled send never returned")
	}
	finish(t, c, p, before)
}

func TestT1ExpiryClosesLink(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	opts.K = 1
	opts.W = 1
	c, clk, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	if err := c.Send(t.Context(), interrogationASDU, link.SendOptions{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	p.next()
	// t3 is armed before the frame reaches the peer, t1 right after: two
	// pending timers means the send is fully accounted for.
	clk.waitFor(t, "t1 armed", func() bool { return clk.pending() >= 2 })

	clk.Advance(opts.T1)
	ev := waitEvent(t, c.Recv(), link.EventLinkDown)
	if !errors.Is(ev.Err, link.ErrTimeout) {
		t.Fatalf("want link.ErrTimeout, got %v", ev.Err)
	}
	if got := c.State(); got != link.StateDown {
		t.Fatalf("state %v, want down", got)
	}
	if got := c.Stats().Timeouts.Load(); got != 1 {
		t.Fatalf("timeouts %d, want 1", got)
	}
	finish(t, c, p, before)
}

func TestT1ClearedByAck(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	opts.K = 2
	opts.W = 1
	c, clk, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	if err := c.Send(t.Context(), interrogationASDU, link.SendOptions{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	p.next()
	clk.waitFor(t, "t1 armed", func() bool { return clk.pending() >= 2 })
	p.send(SFrame(1))
	// Wait for the acknowledgement to be applied, not for a timer count: the
	// counter is the cause, the timer is one of its effects.
	clk.waitFor(t, "acknowledgement applied", func() bool { return c.Stats().Acks.Load() == 1 })
	clk.waitFor(t, "t1 disarmed by the acknowledgement", func() bool { return clk.pending() == 1 })

	// A full t1 period after the acknowledgement must not close the link.
	clk.Advance(opts.T1)
	clk.waitFor(t, "t3 armed again", func() bool { return clk.pending() >= 1 })
	if got := c.State(); got != link.StateTransfer {
		t.Fatalf("state %v, want transfer", got)
	}
	p.silent()
	finish(t, c, p, before)
}

func TestT2SendsAcknowledgement(t *testing.T) {
	before := runtime.NumGoroutine()
	c, clk, p := newPipeSession(t, testOptions())
	startTransfer(t, c, p)

	p.send(IFrame(0, 0, interrogationASDU))
	if ev := waitEvent(t, c.Recv(), link.EventData); !bytes.Equal(ev.PDU, interrogationASDU) {
		t.Fatalf("pdu % x", ev.PDU)
	}
	p.silent() // nothing before t2 expires

	clk.Advance(c.opts.T2)
	f := p.next()
	if f.Format != FormatS || f.Recv != 1 {
		t.Fatalf("want S(nr=1), got %v", f)
	}
	finish(t, c, p, before)
}

func TestReceiveWindowSendsAcknowledgement(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	opts.K = 4
	opts.W = 2
	c, _, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	p.send(IFrame(0, 0, interrogationASDU))
	waitEvent(t, c.Recv(), link.EventData)
	p.silent() // one frame is below w: the acknowledgement waits for t2

	// w reached with the second frame: the acknowledgement is immediate.
	p.send(IFrame(1, 0, interrogationASDU))
	waitEvent(t, c.Recv(), link.EventData)
	if f := p.next(); f.Format != FormatS || f.Recv != 2 {
		t.Fatalf("want S(nr=2), got %v", f)
	}
	finish(t, c, p, before)
}

func TestT3SendsTestFrame(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	c, clk, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	clk.Advance(opts.T3)
	if f := p.next(); f.Format != FormatU || f.U != TestFRAct {
		t.Fatalf("want TESTFR act, got %v", f)
	}
	// Confirm with a further act behind it: the owner applies frames in order,
	// so its confirmation reply proves the TESTFR con was consumed.
	p.send(UFrame(TestFRCon))
	p.send(UFrame(TestFRAct))
	if f := p.next(); f.U != TestFRCon {
		t.Fatalf("want TESTFR con, got %v", f)
	}
	if got := c.State(); got != link.StateTransfer {
		t.Fatalf("state %v after TESTFR, want transfer", got)
	}

	// A second idle period starts another test.
	clk.Advance(opts.T3)
	if f := p.next(); f.U != TestFRAct {
		t.Fatalf("want TESTFR act, got %v", f)
	}
	p.send(UFrame(TestFRCon))
	finish(t, c, p, before)
}

func TestT3ResetByTraffic(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	c, clk, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	// Traffic restarts t3. The acknowledgement the session owes for the
	// received frame is itself traffic, so it pushes the idle deadline out.
	p.send(IFrame(0, 0, interrogationASDU))
	waitEvent(t, c.Recv(), link.EventData)
	clk.Advance(opts.T2) // t2: the session acknowledges, t3 restarts
	if f := p.next(); f.Format != FormatS || f.Recv != 1 {
		t.Fatalf("want S(nr=1), got %v", f)
	}
	clk.Advance(opts.T2) // past the original t3 deadline, before the new one
	p.silent()
	clk.Advance(opts.T3)
	if f := p.next(); f.U != TestFRAct {
		t.Fatalf("want TESTFR act, got %v", f)
	}
	finish(t, c, p, before)
}

func TestStopDTStopsTransfer(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _, p := newPipeSession(t, testOptions())
	startTransfer(t, c, p)
	waitEvent(t, c.Recv(), link.EventTransferStarted)

	p.send(UFrame(StopDTAct))
	if f := p.next(); f.U != StopDTCon {
		t.Fatalf("want STOPDT con, got %v", f)
	}
	waitEvent(t, c.Recv(), link.EventTransferStopped)
	if got := c.State(); got != link.StateLinkUp {
		t.Fatalf("state %v, want link up", got)
	}
	err := c.Send(t.Context(), interrogationASDU, link.SendOptions{})
	if !errors.Is(err, link.ErrStopped) {
		t.Fatalf("want link.ErrStopped, got %v", err)
	}

	// Transfer can be established again.
	startTransfer(t, c, p)
	finish(t, c, p, before)
}

func TestIFrameWhileStoppedClosesLink(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	c, _, p := newPipeSession(t, opts)
	waitEvent(t, c.Recv(), link.EventLinkUp)

	p.send(IFrame(0, 0, interrogationASDU))
	ev := waitEvent(t, c.Recv(), link.EventLinkDown)
	if !errors.Is(ev.Err, ErrFormat) {
		t.Fatalf("want ErrFormat, got %v", ev.Err)
	}
	p.close()
	_ = c.Close()
	checkGoroutines(t, before)
}

func TestUnknownTypeIsAnsweredWithNegativeConfirm(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _, p := newPipeSession(t, testOptions())
	startTransfer(t, c, p)

	asdu := []byte{0xC8, 0x01, 0x03, 0x00, 0x01, 0x00, 0x05, 0x00, 0x00, 0x01}
	p.send(IFrame(0, 0, asdu))
	if ev := waitEvent(t, c.Recv(), link.EventData); !bytes.Equal(ev.PDU, asdu) {
		t.Fatalf("pdu % x, want the original asdu", ev.PDU)
	}

	f := p.next()
	if f.Format != FormatI || f.Send != 0 || f.Recv != 1 {
		t.Fatalf("want I(ns=0 nr=1), got %v", f)
	}
	want := append([]byte(nil), asdu...)
	want[2] = 0x6C // cause 44 (unknown type) with the negative confirm flag
	if !bytes.Equal(f.ASDU, want) {
		t.Fatalf("mirrored asdu % x, want % x", f.ASDU, want)
	}
	finish(t, c, p, before)
}

func TestUnknownTypeDropped(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	opts.DropUnknown = true
	c, _, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	asdu := []byte{0xC8, 0x01, 0x03, 0x00, 0x01, 0x00, 0x05, 0x00, 0x00, 0x01}
	p.send(IFrame(0, 0, asdu))
	waitEvent(t, c.Recv(), link.EventData)
	p.silent()
	finish(t, c, p, before)
}

func TestSequenceGapStrictClosesLink(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	opts.Strict = true
	c, _, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	p.send(IFrame(0, 0, interrogationASDU))
	waitEvent(t, c.Recv(), link.EventData)
	p.send(IFrame(5, 0, interrogationASDU))

	ev := waitEvent(t, c.Recv(), link.EventLinkDown)
	if !errors.Is(ev.Err, ErrSequence) {
		t.Fatalf("want ErrSequence, got %v", ev.Err)
	}
	p.close()
	_ = c.Close()
	checkGoroutines(t, before)
}

func TestSequenceGapLenientContinues(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	opts.Strict = false
	c, _, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	p.send(IFrame(0, 0, interrogationASDU))
	waitEvent(t, c.Recv(), link.EventData)
	p.send(IFrame(5, 0, interrogationASDU))
	waitEvent(t, c.Recv(), link.EventData)
	// The receive sequence adopts the peer's numbering, so 6 continues it.
	p.send(IFrame(6, 0, interrogationASDU))
	waitEvent(t, c.Recv(), link.EventData)

	if got := c.State(); got != link.StateTransfer {
		t.Fatalf("state %v, want transfer", got)
	}
	finish(t, c, p, before)
}

func TestAcknowledgementOutsideWindow(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	opts.K = 2
	opts.W = 1
	c, _, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	// N(R)=1 with nothing outstanding is a protocol violation in strict mode.
	p.send(SFrame(1))
	ev := waitEvent(t, c.Recv(), link.EventLinkDown)
	if !errors.Is(ev.Err, ErrSequence) {
		t.Fatalf("want ErrSequence, got %v", ev.Err)
	}
	p.close()
	_ = c.Close()
	checkGoroutines(t, before)
}

func TestPiggybackedAcknowledgementReleasesWindow(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	opts.K = 1
	opts.W = 1
	c, _, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	if err := c.Send(t.Context(), interrogationASDU, link.SendOptions{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	p.next()

	// The peer's I frame acknowledges ours in its N(R). With w=1 the session
	// acknowledges the reception first, then the released send goes out.
	p.send(IFrame(0, 1, interrogationASDU))
	waitEvent(t, c.Recv(), link.EventData)
	if f := p.next(); f.Format != FormatS || f.Recv != 1 {
		t.Fatalf("want S(nr=1), got %v", f)
	}
	if err := c.Send(t.Context(), []byte{0x64, 0x01}, link.SendOptions{}); err != nil {
		t.Fatalf("send after piggybacked ack: %v", err)
	}
	if f := p.next(); f.Send != 1 {
		t.Fatalf("second frame %v", f)
	}
	finish(t, c, p, before)
}

func TestResponderRoleAcceptsStartDT(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _, p := newPipeSession(t, testOptions())
	waitEvent(t, c.Recv(), link.EventLinkUp)

	p.send(UFrame(StartDTAct))
	if f := p.next(); f.U != StartDTCon {
		t.Fatalf("want STARTDT con, got %v", f)
	}
	waitEvent(t, c.Recv(), link.EventTransferStarted)
	if got := c.State(); got != link.StateTransfer {
		t.Fatalf("state %v, want transfer", got)
	}
	if err := c.Send(t.Context(), interrogationASDU, link.SendOptions{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if f := p.next(); f.Format != FormatI {
		t.Fatalf("want I frame, got %v", f)
	}
	finish(t, c, p, before)
}

// TestPassiveSessionWaitsForStartDTAct covers issue #84: the controlled station
// never sends STARTDT act and does not wait for a confirmation. The first frame
// on the wire is the con to the master's act.
func TestPassiveSessionWaitsForStartDTAct(t *testing.T) {
	t.Run("option", func(t *testing.T) { checkPassiveStart(t, true, false) })
	t.Run("setter", func(t *testing.T) { checkPassiveStart(t, false, true) })
}

// checkPassiveStart builds a passive session, by option or by the setter, and
// asserts Start returns without writing anything: the first frame on the wire
// is the con to the peer's act.
func checkPassiveStart(t *testing.T, byOption, bySetter bool) {
	t.Helper()
	before := runtime.NumGoroutine()
	opts := testOptions()
	opts.Passive = byOption
	opts.Clock = newFakeClock()
	mine, theirs := net.Pipe()
	c, err := NewConn(mine, opts)
	if err != nil {
		t.Fatalf("new conn: %v", err)
	}
	p := newPeer(t, theirs)
	t.Cleanup(func() {
		_ = c.Close()
		p.close()
	})
	if bySetter {
		c.SetPassive()
	}
	waitEvent(t, c.Recv(), link.EventLinkUp)

	done := make(chan error, 1)
	go func() { done <- c.Start(t.Context()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("start: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return without a STARTDT confirmation")
	}

	p.send(UFrame(StartDTAct))
	if f := p.next(); f.U != StartDTCon {
		t.Fatalf("first frame %v, want STARTDT con", f)
	}
	waitEvent(t, c.Recv(), link.EventTransferStarted)
	if err := c.Send(t.Context(), interrogationASDU, link.SendOptions{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if f := p.next(); f.Format != FormatI {
		t.Fatalf("want I frame, got %v", f)
	}
	finish(t, c, p, before)
}

func TestTestFrameActIsConfirmed(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _, p := newPipeSession(t, testOptions())
	waitEvent(t, c.Recv(), link.EventLinkUp)

	p.send(UFrame(TestFRAct))
	if f := p.next(); f.U != TestFRCon {
		t.Fatalf("want TESTFR con, got %v", f)
	}
	finish(t, c, p, before)
}

func TestResyncCountedInStats(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _, p := newPipeSession(t, testOptions())
	startTransfer(t, c, p)

	p.sendRaw([]byte{0x01, 0x02, 0x03})
	p.send(IFrame(0, 0, interrogationASDU))
	waitEvent(t, c.Recv(), link.EventData)
	if got := c.Stats().Resync.Load(); got != 3 {
		t.Fatalf("resync %d, want 3", got)
	}
	if got := c.Stats().RecvFrames.Load(); got == 0 {
		t.Fatal("received frames not counted")
	}
	finish(t, c, p, before)
}

func TestIllegalLengthClosesLink(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _, p := newPipeSession(t, testOptions())
	waitEvent(t, c.Recv(), link.EventLinkUp)

	p.sendRaw([]byte{0x68, 0x02, 0x00, 0x00})
	ev := waitEvent(t, c.Recv(), link.EventLinkDown)
	if !errors.Is(ev.Err, ErrBadLength) {
		t.Fatalf("want ErrBadLength, got %v", ev.Err)
	}
	p.close()
	_ = c.Close()
	checkGoroutines(t, before)
}

func TestStartTimesOut(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	c, clk, p := newPipeSession(t, opts)

	done := make(chan error, 1)
	go func() { done <- c.Start(t.Context()) }()
	if f := p.next(); f.U != StartDTAct {
		t.Fatalf("want STARTDT act, got %v", f)
	}
	clk.waitFor(t, "t1 armed for the STARTDT request", func() bool { return clk.pending() >= 2 })
	clk.Advance(opts.T1) // t1 also covers an unanswered STARTDT

	select {
	case err := <-done:
		if !errors.Is(err, link.ErrTimeout) {
			t.Fatalf("want link.ErrTimeout, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("start never returned")
	}
	waitEvent(t, c.Recv(), link.EventLinkDown)
	finish(t, c, p, before)
}

func TestTransportFailureReportsLinkDown(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _, p := newPipeSession(t, testOptions())
	startTransfer(t, c, p)

	p.close() // the far end disappears
	ev := waitEvent(t, c.Recv(), link.EventLinkDown)
	if ev.Err == nil {
		t.Fatal("link down without a cause")
	}
	if got := c.State(); got != link.StateDown {
		t.Fatalf("state %v, want down", got)
	}
	_ = c.Close()
	checkGoroutines(t, before)
}

func TestCloseIsIdempotent(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _, p := newPipeSession(t, testOptions())
	startTransfer(t, c, p)

	if err := c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	sawDown := false
	for ev := range c.Recv() {
		if ev.Kind == link.EventLinkDown {
			sawDown = true
			if ev.Err != nil {
				t.Fatalf("caller close reported %v", ev.Err)
			}
		}
	}
	if !sawDown {
		t.Fatal("no link down event on close")
	}
	if got := c.State(); got != link.StateDown {
		t.Fatalf("state %v, want down", got)
	}
	if err := c.Send(t.Context(), interrogationASDU, link.SendOptions{}); err == nil {
		t.Fatal("send after close returned nil")
	}
	if err := c.Start(t.Context()); err == nil {
		t.Fatal("start after close returned nil")
	}
	p.close()
	checkGoroutines(t, before)
}

func TestOptionsValidation(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Options)
		field  string
	}{
		{"negative K", func(o *Options) { o.K = -1 }, "K"},
		{"negative W", func(o *Options) { o.W = -1 }, "W"},
		{"W above K", func(o *Options) { o.K = 4; o.W = 5 }, "W"},
		{"T2 not below T1", func(o *Options) { o.T1 = 10 * time.Second; o.T2 = 10 * time.Second }, "T2"},
		{"T3 not above T1", func(o *Options) { o.T1 = 30 * time.Second; o.T3 = 20 * time.Second }, "T3"},
		{"negative timer", func(o *Options) { o.T1 = -time.Second }, "T1/T2/T3"},
	}
	for _, tc := range cases {
		opts := testOptions()
		tc.mutate(&opts)
		if _, err := opts.normalize(); !errors.Is(err, ErrConfig) {
			t.Fatalf("%s: got %v, want ErrConfig", tc.name, err)
		} else {
			ce, ok := errors.AsType[*ConfigError](err)
			if !ok || ce.Field != tc.field {
				t.Fatalf("%s: reported %v, want field %s", tc.name, err, tc.field)
			}
		}
	}

	if _, err := NewConn(nil, testOptions()); !errors.Is(err, ErrConfig) {
		t.Fatalf("nil transport: %v", err)
	}
	// Defaults fill every zero field; TestNormalizeMatchesProfile checks the
	// protocol values against the profile field by field.
	got, err := Options{}.normalize()
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if got.Clock == nil {
		t.Fatalf("defaults not applied: %+v", got)
	}
}

func TestQueuedSendIsRejectedOnClose(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	opts.K = 1
	opts.W = 1
	c, _, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	if err := c.Send(t.Context(), interrogationASDU, link.SendOptions{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	p.next()

	held := make(chan error, 1)
	go func() { held <- c.Send(t.Context(), interrogationASDU, link.SendOptions{}) }()
	select {
	case err := <-held:
		t.Fatalf("send returned with a full window: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	_ = c.Close()
	select {
	case err := <-held:
		if !errors.Is(err, link.ErrClosed) {
			t.Fatalf("want link.ErrClosed, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queued send was not released by close")
	}
	p.close()
	checkGoroutines(t, before)
}

func TestEmptyASDUIsNotDelivered(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _, p := newPipeSession(t, testOptions())
	startTransfer(t, c, p)

	p.send(IFrame(0, 0, nil)) // legal frame, no payload
	p.send(IFrame(1, 0, interrogationASDU))
	ev := waitEvent(t, c.Recv(), link.EventData)
	if !bytes.Equal(ev.PDU, interrogationASDU) {
		t.Fatalf("first data event carried % x", ev.PDU)
	}
	finish(t, c, p, before)
}

func TestSendRejectsOversizedPDU(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _, p := newPipeSession(t, testOptions())
	err := c.Send(t.Context(), make([]byte, MaxASDU+1), link.SendOptions{})
	if !errors.Is(err, ErrBadLength) {
		t.Fatalf("want ErrBadLength, got %v", err)
	}
	finish(t, c, p, before)
}

func TestSendCancelledBeforeStart(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _, p := newPipeSession(t, testOptions())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.Send(ctx, interrogationASDU, link.SendOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	finish(t, c, p, before)
}

func TestT2MeasuresFromFirstReception(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	opts.K = 4
	opts.W = 4
	c, clk, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	p.send(IFrame(0, 0, interrogationASDU))
	waitEvent(t, c.Recv(), link.EventData)
	clk.Advance(opts.T2 / 2)

	// The second frame must not restart t2: the acknowledgement is still due at
	// the deadline of the first unconfirmed frame.
	p.send(IFrame(1, 0, interrogationASDU))
	waitEvent(t, c.Recv(), link.EventData)
	clk.Advance(opts.T2 / 2)

	if f := p.next(); f.Format != FormatS || f.Recv != 2 {
		t.Fatalf("want S(nr=2), got %v", f)
	}
	finish(t, c, p, before)
}
