package ft12

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gythialy/g60870/link"
)

// errBlocked stands in for a transmitter that cannot reach the line.
var errBlocked = errors.New("transmitter disabled")

// ---- scripted line ------------------------------------------------------

// stubLine is a scripted transport for one end of a line: Read serves queued
// octets and blocks while the queue is empty, Write records what the station
// under test sent, and the write side can be made to fail or run short.
type stubLine struct {
	mu       sync.Mutex
	cond     *sync.Cond
	queue    []byte
	writes   [][]byte
	writeErr error
	short    bool
	closed   bool
}

func newStubLine() *stubLine {
	s := &stubLine{}
	s.cond = sync.NewCond(&s.mu)
	return s
}

func (s *stubLine) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.queue) == 0 && !s.closed {
		s.cond.Wait()
	}
	if len(s.queue) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.queue)
	s.queue = s.queue[n:]
	return n, nil
}

func (s *stubLine) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writeErr != nil {
		return 0, s.writeErr
	}
	s.writes = append(s.writes, append([]byte(nil), p...))
	if s.short {
		return len(p) - 1, nil
	}
	return len(p), nil
}

// Close releases a Read blocked on an empty queue.
func (s *stubLine) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cond.Broadcast()
	return nil
}

// setWriteErr makes every following write fail with err, or none when err is nil.
func (s *stubLine) setWriteErr(err error) {
	s.mu.Lock()
	s.writeErr = err
	s.mu.Unlock()
}

// push queues octets for the station under test to read.
func (s *stubLine) push(octets ...byte) {
	s.mu.Lock()
	s.queue = append(s.queue, octets...)
	s.mu.Unlock()
	s.cond.Broadcast()
}

// pushFrame queues one encoded frame.
func (s *stubLine) pushFrame(t *testing.T, f Frame) {
	t.Helper()
	s.push(mustEncode(t, f)...)
}

// frames decodes everything written so far; a partial frame is ignored.
func (s *stubLine) frames() []Frame {
	s.mu.Lock()
	recs := make([]record, 0, len(s.writes))
	for _, w := range s.writes {
		recs = append(recs, record{data: w})
	}
	s.mu.Unlock()
	return decodeAll(recs)
}

// waitFrames waits until at least n frames were written and returns them all.
func (s *stubLine) waitFrames(t *testing.T, n int) []Frame {
	t.Helper()
	waitFor(t, 2*time.Second, "the station to write a frame", func() bool { return len(s.frames()) >= n })
	return s.frames()
}

// mustEncode returns the wire octets of a frame or fails the test.
func mustEncode(t *testing.T, f Frame) []byte {
	t.Helper()
	data, err := f.Encode()
	if err != nil {
		t.Fatalf("Encode(%+v): %v", f, err)
	}
	return data
}

// responder answers the station under test the way a peer would: reply runs
// after a frame was seen on the line, and a nil result means silence.
type responder struct {
	line *stubLine

	mu     sync.Mutex
	reply  func(Frame) []byte
	seen   int
	stop   chan struct{}
	closed chan struct{}
}

func newResponder(line *stubLine, reply func(Frame) []byte) *responder {
	r := &responder{line: line, reply: reply, stop: make(chan struct{}), closed: make(chan struct{})}
	go r.run()
	return r
}

func (r *responder) run() {
	defer close(r.closed)
	for {
		select {
		case <-r.stop:
			return
		default:
		}
		frames := r.line.frames()
		for r.seen < len(frames) {
			f := frames[r.seen]
			r.seen++
			r.mu.Lock()
			reply := r.reply
			r.mu.Unlock()
			if out := reply(f); out != nil {
				r.line.push(out...)
			}
		}
		time.Sleep(time.Millisecond)
	}
}

// setReply swaps the answer strategy of a running responder.
func (r *responder) setReply(reply func(Frame) []byte) {
	r.mu.Lock()
	r.reply = reply
	r.mu.Unlock()
}

func (r *responder) close() {
	select {
	case <-r.closed:
		return
	default:
	}
	close(r.stop)
	<-r.closed
}

// expectNoData fails when a user data event arrives within d. Link state
// events are ignored, so a test can assert on the data channel alone.
func expectNoData(t *testing.T, ch <-chan link.Event, d time.Duration) {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case ev := <-ch:
			if ev.Kind == link.EventData {
				t.Fatalf("unexpected user data % X", ev.PDU)
			}
		case <-deadline:
			return
		}
	}
}

// ---- frame level helpers ------------------------------------------------

func TestKindString(t *testing.T) {
	tests := []struct {
		kind Kind
		want string
	}{
		{KindSingle, "single"},
		{KindFixed, "fixed"},
		{KindVariable, "variable"},
		{Kind(9), "kind(9)"},
	}
	for _, tc := range tests {
		if got := tc.kind.String(); got != tc.want {
			t.Errorf("Kind(%d).String() = %q, want %q", uint8(tc.kind), got, tc.want)
		}
	}
}

func TestCtrlString(t *testing.T) {
	tests := []struct {
		name string
		ctrl Ctrl
		want string
	}{
		{"initiating with both count bits", PrimaryCtrl(FuncRequestClass2, true, true), "PRM FCB FCV request-class-2/status"},
		{"initiating without count bits", PrimaryCtrl(FuncResetLink, false, false), "PRM reset/ack"},
		{"responding without flags", SecondaryCtrl(FuncAck, false, false), "SEC reset/ack"},
		{"responding with ACD", SecondaryCtrl(FuncData, true, false), "SEC ACD data"},
		{"responding with DFC", SecondaryCtrl(FuncNoData, false, true), "SEC DFC no-data/request-status"},
		{"responding with both flags", SecondaryCtrl(FuncStatus, true, true), "SEC ACD DFC request-class-2/status"},
		{"reserved bit only", Ctrl(ctrlReserved), "SEC reset/ack"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.ctrl.String(); got != tc.want {
				t.Fatalf("String() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCtrlBitSetters(t *testing.T) {
	base := PrimaryCtrl(FuncRequestClass2, false, false)
	tests := []struct {
		name string
		set  func(Ctrl, bool) Ctrl
		get  func(Ctrl) bool
	}{
		{"FCB", Ctrl.WithFCB, Ctrl.FCB},
		{"FCV", Ctrl.WithFCV, Ctrl.FCV},
		{"ACD", Ctrl.WithACD, Ctrl.ACD},
		{"DFC", Ctrl.WithDFC, Ctrl.DFC},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			on := tc.set(base, true)
			if !tc.get(on) {
				t.Fatalf("setting %s left the bit clear: %v", tc.name, on)
			}
			off := tc.set(on, false)
			if tc.get(off) {
				t.Fatalf("clearing %s left the bit set: %v", tc.name, off)
			}
			if off != base {
				t.Fatalf("set then clear %s = %v, want the original %v", tc.name, off, base)
			}
			if base.Func() != FuncRequestClass2 {
				t.Fatalf("a bit change moved the function code: %v", base)
			}
		})
	}
}

// TestEncodeRejectsAddressTheWidthCannotCarry asserts the encoder reports an
// address that does not fit instead of narrowing it silently.
func TestEncodeRejectsAddressTheWidthCannotCarry(t *testing.T) {
	tests := []struct {
		name string
		f    Frame
	}{
		{"one-octet address above 255", Frame{Kind: KindFixed, Addr: AddrBroadcast + 1}},
		{"three-octet width", Frame{Kind: KindFixed, Addr: 1, AddrLen: 3}},
		{"variable frame, one-octet address", Frame{Kind: KindVariable, Addr: 4096, ASDU: []byte{1}}},
	}
	for _, tc := range tests {
		if _, err := tc.f.Encode(); err == nil {
			t.Errorf("%s: encoded without an error", tc.name)
		}
	}
}

func TestStateOfReadsEveryLinkState(t *testing.T) {
	var slot atomic.Uint32
	tests := []struct {
		stored uint32
		want   link.State
	}{
		{uint32(link.StateLinkUp), link.StateLinkUp},
		{uint32(link.StateTransfer), link.StateTransfer},
		{uint32(link.StateDown), link.StateDown},
		{99, link.StateDown}, // an unknown slot value reads as down
	}
	for _, tc := range tests {
		slot.Store(tc.stored)
		if got := stateOf(&slot); got != tc.want {
			t.Errorf("stateOf(%d) = %v, want %v", tc.stored, got, tc.want)
		}
	}
}

func TestBusDefaultsAndModeNames(t *testing.T) {
	bus := NewBus(newStubLine(), Options{})
	t.Cleanup(func() { _ = bus.Close() })
	opt := bus.Options()
	if opt.Baud != DefaultBaud || opt.QueueDepth != DefaultQueueDepth || opt.Class1Burst != DefaultClass1Burst {
		t.Fatalf("defaults = %+v, want baud %d, depth %d, burst %d", opt, DefaultBaud, DefaultQueueDepth, DefaultClass1Burst)
	}
	if opt.DegradedBackoff != DefaultDegradedBackoff {
		t.Fatalf("DegradedBackoff = %v, want %v", opt.DegradedBackoff, DefaultDegradedBackoff)
	}

	// A negative poll interval means "poll as fast as possible", not "sleep".
	negative := NewBus(newStubLine(), Options{PollInterval: -time.Second})
	t.Cleanup(func() { _ = negative.Close() })
	if got := negative.Options().PollInterval; got != 0 {
		t.Fatalf("PollInterval = %v, want 0", got)
	}

	tests := []struct {
		mode Mode
		want string
	}{
		{ModeBalanced, "balanced"},
		{ModeUnbalanced, "unbalanced"},
		{Mode(9), "unbalanced"},
	}
	for _, tc := range tests {
		if got := tc.mode.String(); got != tc.want {
			t.Errorf("Mode(%d).String() = %q, want %q", tc.mode, got, tc.want)
		}
	}

	if got, want := BitTime(0), time.Second/DefaultBaud; got != want {
		t.Fatalf("BitTime(0) = %v, want %v", got, want)
	}
}

// ---- bus write and read edge cases --------------------------------------

func TestBusWriteErrorPaths(t *testing.T) {
	t.Run("direction controller refuses", func(t *testing.T) {
		dir := &fakeDirection{err: errBlocked}
		line := newStubLine()
		bus := NewBus(line, Options{Direction: dir})
		t.Cleanup(func() { _ = bus.Close() })

		if err := bus.WriteFrame(Frame{Kind: KindSingle}); !errors.Is(err, errBlocked) {
			t.Fatalf("WriteFrame = %v, want the direction error", err)
		}
		if got := dir.transitions(); len(got) != 1 || !got[0] {
			t.Fatalf("direction transitions = %v, want only the failed transmit switch", got)
		}
		if got := line.frames(); len(got) != 0 {
			t.Fatalf("wrote %v after the direction error", funcNames(got))
		}
	})

	t.Run("short write is reported", func(t *testing.T) {
		line := newStubLine()
		line.short = true
		bus := NewBus(line, Options{})
		t.Cleanup(func() { _ = bus.Close() })

		if err := bus.WriteFrame(Frame{Kind: KindSingle}); !errors.Is(err, io.ErrShortWrite) {
			t.Fatalf("WriteFrame = %v, want io.ErrShortWrite", err)
		}
	})

	t.Run("encode error stops the write", func(t *testing.T) {
		line := newStubLine()
		bus := NewBus(line, Options{})
		t.Cleanup(func() { _ = bus.Close() })

		if err := bus.WriteFrame(Frame{Kind: KindVariable}); !errors.Is(err, ErrEmptyVariableFrame) {
			t.Fatalf("WriteFrame = %v, want ErrEmptyVariableFrame", err)
		}
		if got := line.frames(); len(got) != 0 {
			t.Fatalf("wrote %v for an unencodable frame", funcNames(got))
		}
	})

	t.Run("write on a closed bus", func(t *testing.T) {
		line := newStubLine()
		bus := NewBus(line, Options{})
		if err := bus.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if err := bus.WriteRaw([]byte{SingleOctet}); !errors.Is(err, link.ErrClosed) {
			t.Fatalf("WriteRaw after Close = %v, want link.ErrClosed", err)
		}
	})
}

// TestBusReadLoopStopsWhenClosedWithAFullQueue proves the receive loop gives up
// a blocked hand-off instead of pinning a full buffer forever.
func TestBusReadLoopStopsWhenClosedWithAFullQueue(t *testing.T) {
	line := newStubLine()
	bus := NewBus(line, Options{})
	for range cap(bus.rx) + 4 {
		line.push(SingleOctet)
	}
	ch := bus.Recv()
	waitFor(t, 2*time.Second, "the receive buffer to fill", func() bool { return len(bus.rx) == cap(bus.rx) })

	if err := bus.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return // the buffered frames were drained and the loop stopped
			}
		case <-deadline:
			t.Fatal("the receive channel stayed open after Close")
		}
	}
}

// ---- balanced station ---------------------------------------------------

// balancedOnStub builds a balanced station on a scripted line.
func balancedOnStub(t *testing.T, opt Options) (*Balanced, *stubLine) {
	t.Helper()
	opt.Mode = ModeBalanced
	line := newStubLine()
	bus := NewBus(line, opt)
	b, err := NewBalanced(bus, 1, 2)
	if err != nil {
		t.Fatalf("NewBalanced: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b, line
}

func TestBalancedIdentitiesAndValidation(t *testing.T) {
	opt := testOptions()
	opt.Mode = ModeBalanced
	bus := NewBus(newStubLine(), opt)
	t.Cleanup(func() { _ = bus.Close() })

	if _, err := NewBalanced(bus, AddrBroadcast, 1); !errors.Is(err, ErrAddrOutOfRange) {
		t.Fatalf("NewBalanced with a broadcast address = %v, want ErrAddrOutOfRange", err)
	}
	if _, err := NewBalanced(bus, 1, AddrBroadcast); !errors.Is(err, ErrAddrOutOfRange) {
		t.Fatalf("NewBalanced with a broadcast peer = %v, want ErrAddrOutOfRange", err)
	}

	b, _ := balancedOnStub(t, testOptions())
	if got := b.Addr(); got != 1 {
		t.Fatalf("Addr() = %d, want 1", got)
	}
	if got := b.Peer(); got != 2 {
		t.Fatalf("Peer() = %d, want 2", got)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := b.Send(ctx, nil, link.SendOptions{}); !errors.Is(err, ErrEmptyVariableFrame) {
		t.Fatalf("Send of an empty PDU = %v, want ErrEmptyVariableFrame", err)
	}
	if err := b.Send(ctx, []byte{0x01}, link.SendOptions{Addr: 7}); !errors.Is(err, ErrAddrOutOfRange) {
		t.Fatalf("Send to a third station = %v, want ErrAddrOutOfRange", err)
	}

	cancelled, cancelNow := context.WithCancel(t.Context())
	cancelNow()
	if err := b.Send(cancelled, []byte{0x01}, link.SendOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Send on a cancelled context = %v, want context.Canceled", err)
	}

	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := b.Send(ctx, []byte{0x01}, link.SendOptions{}); !errors.Is(err, link.ErrClosed) {
		t.Fatalf("Send after Close = %v, want link.ErrClosed", err)
	}
	select {
	case _, ok := <-b.Recv():
		if ok {
			t.Fatal("the event channel delivered after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the event channel did not close")
	}
}

// TestBalancedSkipsAnUnencodableAnswer covers the guard that keeps a frame the
// station cannot encode off the line.
func TestBalancedSkipsAnUnencodableAnswer(t *testing.T) {
	b, line := balancedOnStub(t, testOptions())
	b.emit(Frame{Kind: Kind(9)}) // Encode fails: nothing may reach the bus
	time.Sleep(5 * time.Millisecond)
	if got := line.frames(); len(got) != 0 {
		t.Fatalf("wrote %v for an unencodable frame", funcNames(got))
	}
}

// TestBalancedAnswersEveryRequestKind walks the answer table of a balanced
// station: what it acknowledges, what it answers with a control frame, what it
// rejects and what it silently ignores.
func TestBalancedAnswersEveryRequestKind(t *testing.T) {
	payload := []byte{0x01, 0x02}
	tests := []struct {
		name   string
		frame  Frame
		want   Frame // meaningful when reply is set
		reply  bool
		data   []byte
		resets bool
	}{
		{
			name:  "stray single character acknowledgement",
			frame: Frame{Kind: KindSingle},
		},
		{
			name:  "an answer nobody is waiting for",
			frame: Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncAck, false, false), Addr: 1},
		},
		{
			name:  "a request for another station",
			frame: Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncRequestStatus, false, false), Addr: 9},
		},
		{
			name:   "link reset",
			frame:  Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncResetLink, false, false), Addr: 1},
			want:   Frame{Kind: KindSingle},
			reply:  true,
			resets: true,
		},
		{
			name:  "reset user process",
			frame: Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncResetUserProcess, false, false), Addr: 1},
			want:  Frame{Kind: KindSingle},
			reply: true,
		},
		{
			name:  "link status request",
			frame: Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncRequestStatus, false, false), Addr: 1},
			want:  Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncStatus, false, false), Addr: 1},
			reply: true,
		},
		{
			name:  "an unknown function code is rejected",
			frame: Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(Func(2), false, false), Addr: 1},
			want:  Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncNack, false, false), Addr: 1},
			reply: true,
		},
		{
			name:  "send without confirmation is accepted silently",
			frame: Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendNoReply, false, false), Addr: 1, ASDU: payload},
			data:  payload,
		},
		{
			name:  "send with confirmation is acknowledged",
			frame: Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, true, true), Addr: 1, ASDU: payload},
			want:  Frame{Kind: KindSingle},
			reply: true,
			data:  payload,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b, line := balancedOnStub(t, testOptions())
			line.pushFrame(t, tc.frame)

			// User data is published before any answer is written.
			if tc.data != nil {
				if ev := recvEvent(t, b.Recv(), time.Second); !bytes.Equal(ev.PDU, tc.data) {
					t.Fatalf("delivered % X, want % X", ev.PDU, tc.data)
				}
			}
			if tc.reply {
				got := line.waitFrames(t, 1)[0]
				if got.Kind != tc.want.Kind || got.Ctrl != tc.want.Ctrl || got.Addr != tc.want.Addr {
					t.Fatalf("answer = %+v, want %+v", got, tc.want)
				}
				if got.Ctrl.Primary() {
					t.Fatalf("answer is marked as initiating: %v", got.Ctrl)
				}
			} else {
				time.Sleep(5 * time.Millisecond) // no answer is due
				if got := line.frames(); len(got) != 0 {
					t.Fatalf("answered a frame it must ignore: %v", funcNames(got))
				}
			}
			if tc.resets && b.State() != link.StateTransfer {
				t.Fatalf("state after a reset = %v, want transfer", b.State())
			}
		})
	}
}

// TestBalancedRepeatsTheAnswerToADuplicateFrame checks the frame count rule: an
// unchanged FCB with FCV set asks for the previous answer again.
func TestBalancedRepeatsTheAnswerToADuplicateFrame(t *testing.T) {
	b, line := balancedOnStub(t, testOptions())
	payload := []byte{0xAA, 0xBB}
	frame := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, true, true), Addr: 1, ASDU: payload}

	line.pushFrame(t, frame)
	first := mustEncode(t, line.waitFrames(t, 1)[0])
	if ev := recvEvent(t, b.Recv(), time.Second); !bytes.Equal(ev.PDU, payload) {
		t.Fatalf("delivered % X, want % X", ev.PDU, payload)
	}

	line.pushFrame(t, frame) // same control field: a repeat
	second := line.waitFrames(t, 2)[1]
	if got := mustEncode(t, second); !bytes.Equal(got, first) {
		t.Fatalf("repeat answer = % X, want the previous % X", got, first)
	}
	// A repeat is answered, not processed: no second event and no state change.
	expectNoEvent(t, b.Recv(), 20*time.Millisecond)

	// A repeated unconfirmed frame is dropped: it was never answered, so there
	// is nothing to repeat, and it must not be delivered twice either. The
	// first one toggles the count bit, which the confirmation above had left
	// at 1.
	noReply := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendNoReply, false, true), Addr: 1, ASDU: payload}
	line.pushFrame(t, noReply)
	if ev := recvEvent(t, b.Recv(), time.Second); !bytes.Equal(ev.PDU, payload) {
		t.Fatalf("delivered % X, want % X", ev.PDU, payload)
	}
	line.pushFrame(t, noReply)
	waitFor(t, time.Second, "the repeated frame to arrive", func() bool { return b.Stats().RecvFrames.Load() >= 3 })
	expectNoEvent(t, b.Recv(), 20*time.Millisecond)
	if got := line.frames(); len(got) != 2 {
		t.Fatalf("wrote %v, want only the two acknowledgements", funcNames(got))
	}
}

// TestBalancedKeepsServingWhileWritesFail proves the station still decodes and
// delivers traffic when its own transmitter is dead, and that a repeat of an
// answer that never left falls back to a fresh acknowledgement.
func TestBalancedKeepsServingWhileWritesFail(t *testing.T) {
	b, line := balancedOnStub(t, testOptions())
	line.setWriteErr(errBlocked)

	payload := []byte{0x01, 0x03}
	frame := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, true, true), Addr: 1, ASDU: payload}
	line.pushFrame(t, frame)
	if ev := recvEvent(t, b.Recv(), time.Second); !bytes.Equal(ev.PDU, payload) {
		t.Fatalf("delivered % X, want % X", ev.PDU, payload)
	}

	line.pushFrame(t, frame) // repeat: the previous answer is not on file
	waitFor(t, time.Second, "the duplicate to be handled", func() bool { return b.Stats().RecvFrames.Load() >= 2 })
	expectNoEvent(t, b.Recv(), 20*time.Millisecond)
	if got := line.frames(); len(got) != 0 {
		t.Fatalf("wrote %v although the transmitter is down", funcNames(got))
	}
	if got := b.Stats().SentFrames.Load(); got != 0 {
		t.Fatalf("SentFrames = %d, want 0 while writes fail", got)
	}
}

func TestBalancedTransmitFailures(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	t.Run("reset cannot reach the line", func(t *testing.T) {
		b, line := balancedOnStub(t, testOptions())
		line.setWriteErr(errBlocked)
		if err := b.Start(ctx); !errors.Is(err, errBlocked) {
			t.Fatalf("Start = %v, want the write error", err)
		}
		if got := b.State(); got == link.StateTransfer {
			t.Fatalf("state = %v after a failed reset", got)
		}
	})

	t.Run("reset times out", func(t *testing.T) {
		opt := testOptions()
		opt.Timeout = 10 * time.Millisecond
		opt.MaxRetries = 2
		b, line := balancedOnStub(t, opt)
		_ = line
		if err := b.Start(ctx); !errors.Is(err, link.ErrTimeout) {
			t.Fatalf("Start = %v, want link.ErrTimeout", err)
		}
		if got := b.Stats().Retransmits.Load(); got < 1 {
			t.Fatalf("Retransmits = %d, want the reset to be repeated", got)
		}
	})

	t.Run("send cannot reach the line", func(t *testing.T) {
		b, line := balancedOnStub(t, testOptions())
		line.setWriteErr(errBlocked)
		if err := b.Send(ctx, []byte{0x01}, link.SendOptions{}); !errors.Is(err, errBlocked) {
			t.Fatalf("Send = %v, want the write error", err)
		}
		if err := b.Send(ctx, []byte{0x02}, link.SendOptions{NoReply: true}); !errors.Is(err, errBlocked) {
			t.Fatalf("Send/no reply = %v, want the write error", err)
		}
	})

	t.Run("send times out", func(t *testing.T) {
		opt := testOptions()
		opt.Timeout = 10 * time.Millisecond
		opt.MaxRetries = 2
		b, _ := balancedOnStub(t, opt)
		if err := b.Send(ctx, []byte{0x01}, link.SendOptions{}); !errors.Is(err, link.ErrTimeout) {
			t.Fatalf("Send = %v, want link.ErrTimeout", err)
		}
		if got := b.Stats().Timeouts.Load(); got < 2 {
			t.Fatalf("Timeouts = %d, want one per attempt", got)
		}
	})

	t.Run("a nack ends the exchange at once", func(t *testing.T) {
		opt := testOptions()
		opt.Timeout = 500 * time.Millisecond
		opt.MaxRetries = 3
		b, line := balancedOnStub(t, opt)
		nack := mustEncode(t, Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncNack, false, false), Addr: 1})
		r := newResponder(line, func(Frame) []byte { return nack })
		t.Cleanup(r.close)

		if err := b.Send(ctx, []byte{0x01}, link.SendOptions{}); !errors.Is(err, link.ErrBusy) {
			t.Fatalf("Send = %v, want link.ErrBusy", err)
		}
		if got := b.Stats().Retransmits.Load(); got != 0 {
			t.Fatalf("Retransmits = %d, a nack must not be retried", got)
		}
	})

	t.Run("an answer carrying data completes the exchange", func(t *testing.T) {
		opt := testOptions()
		opt.Timeout = 500 * time.Millisecond
		b, line := balancedOnStub(t, opt)
		answer := []byte{0x10, 0x20}
		r := newResponder(line, func(Frame) []byte {
			return mustEncode(t, Frame{Kind: KindVariable, Ctrl: SecondaryCtrl(FuncData, false, false), Addr: 1, ASDU: answer})
		})
		t.Cleanup(r.close)

		if err := b.Send(ctx, []byte{0x01}, link.SendOptions{}); err != nil {
			t.Fatalf("Send: %v", err)
		}
		if ev := recvEvent(t, b.Recv(), time.Second); !bytes.Equal(ev.PDU, answer) {
			t.Fatalf("delivered % X, want the answer % X", ev.PDU, answer)
		}
	})

	t.Run("the line closes while awaiting an answer", func(t *testing.T) {
		opt := testOptions()
		opt.Timeout = 5 * time.Second
		b, line := balancedOnStub(t, opt)
		done := make(chan error, 1)
		go func() { done <- b.Send(ctx, []byte{0x01}, link.SendOptions{}) }()
		line.waitFrames(t, 1)
		if err := b.bus.Close(); err != nil {
			t.Fatalf("bus Close: %v", err)
		}
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("Send reported success although the line died")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Send did not return after the line closed")
		}
	})
}

// ---- primary station ----------------------------------------------------

// stubPrimary wires a primary to a scripted line.
type stubPrimary struct {
	line *stubLine
	bus  *Bus
	prim *Primary
}

func newStubPrimary(t *testing.T, opt Options, addr uint16) *stubPrimary {
	t.Helper()
	line := newStubLine()
	bus := NewBus(line, opt)
	prim, err := NewPrimary(bus, addr)
	if err != nil {
		t.Fatalf("NewPrimary: %v", err)
	}
	t.Cleanup(func() { _ = prim.Close() })
	return &stubPrimary{line: line, bus: bus, prim: prim}
}

// respond starts a peer that answers every frame with reply.
func (p *stubPrimary) respond(t *testing.T, reply func(Frame) []byte) *responder {
	t.Helper()
	r := newResponder(p.line, reply)
	t.Cleanup(r.close)
	return r
}

// stubPrimaryOptions leave room for the responder's one-millisecond poll.
func stubPrimaryOptions() Options {
	opt := testOptions()
	opt.Timeout = 200 * time.Millisecond
	opt.DegradedBackoff = time.Nanosecond
	return opt
}

func TestPrimaryRejectsImpossibleAddresses(t *testing.T) {
	bus := NewBus(newStubLine(), testOptions())
	t.Cleanup(func() { _ = bus.Close() })

	if _, err := NewPrimary(bus, AddrBroadcast); !errors.Is(err, ErrAddrOutOfRange) {
		t.Fatalf("NewPrimary(broadcast) = %v, want ErrAddrOutOfRange", err)
	}
	if _, err := bus.Addr(AddrBroadcast); !errors.Is(err, ErrAddrOutOfRange) {
		t.Fatalf("Bus.Addr(broadcast) = %v, want ErrAddrOutOfRange", err)
	}
	if _, err := NewSecondary(bus, AddrBroadcast); !errors.Is(err, ErrAddrOutOfRange) {
		t.Fatalf("NewSecondary(broadcast) = %v, want ErrAddrOutOfRange", err)
	}
}

func TestPrimaryAddrLinkLifecycle(t *testing.T) {
	p := newStubPrimary(t, stubPrimaryOptions(), 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	first, err := p.prim.Link(2)
	if err != nil {
		t.Fatalf("Link(2): %v", err)
	}
	again, err := p.prim.Link(2)
	if err != nil {
		t.Fatalf("second Link(2): %v", err)
	}
	if again != first {
		t.Fatal("Link returned a second link for one address")
	}
	if got := first.Addr(); got != 2 {
		t.Fatalf("Addr() = %d, want 2", got)
	}

	// A PDU may only be sent to the address of the link it is given to.
	if err := first.Send(ctx, []byte{0x01}, link.SendOptions{Addr: 9}); err == nil {
		t.Fatal("Send with a foreign address reported success")
	}

	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := first.State(); got != link.StateDown {
		t.Fatalf("state after Close = %v, want down", got)
	}
	if err := first.Start(ctx); !errors.Is(err, link.ErrClosed) {
		t.Fatalf("Start after Close = %v, want link.ErrClosed", err)
	}
	if err := first.Send(ctx, []byte{0x01}, link.SendOptions{}); !errors.Is(err, link.ErrClosed) {
		t.Fatalf("Send after Close = %v, want link.ErrClosed", err)
	}
}

// TestPrimarySendToAnotherAddress checks that a send is routed to the link of
// the addressed station instead of the primary's own.
func TestPrimarySendToAnotherAddress(t *testing.T) {
	p := newStubPrimary(t, stubPrimaryOptions(), 1)
	p.respond(t, func(Frame) []byte { return []byte{SingleOctet} })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	other, err := p.prim.Link(2)
	if err != nil {
		t.Fatalf("Link(2): %v", err)
	}
	if err := p.prim.Send(ctx, []byte{0x01}, link.SendOptions{Addr: 2}); err != nil {
		t.Fatalf("Send to address 2: %v", err)
	}
	if got := other.Stats().SentFrames.Load(); got == 0 {
		t.Fatal("address 2 sent nothing")
	}
	if got := p.prim.defaultLink.Stats().SentFrames.Load(); got != 0 {
		t.Fatalf("address 1 sent %d frames, want the PDU to travel on address 2", got)
	}
}

// TestPrimaryWriteFailuresDegradeAndRecover drives the two write-error paths of
// sendData and the recovery that follows a degradation.
func TestPrimaryWriteFailuresDegradeAndRecover(t *testing.T) {
	p := newStubPrimary(t, stubPrimaryOptions(), 1)
	p.respond(t, func(Frame) []byte { return []byte{SingleOctet} })
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	if err := p.prim.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if ev := recvEvent(t, p.prim.Recv(), time.Second); ev.Kind != link.EventLinkUp {
		t.Fatalf("first event = %v, want link up", ev.Kind)
	}

	// An unconfirmed send cannot reach the line: it fails and degrades the
	// station instead of reporting a success that never happened.
	p.line.setWriteErr(errBlocked)
	if err := p.prim.Send(ctx, []byte{0x01, 0x02}, link.SendOptions{NoReply: true}); !errors.Is(err, errBlocked) {
		t.Fatalf("send/no reply = %v, want the write error", err)
	}
	if ev := recvEvent(t, p.prim.Recv(), time.Second); ev.Kind != link.EventLinkDown {
		t.Fatalf("event = %v, want link down after the write error", ev.Kind)
	}
	if got := p.prim.State(); got != link.StateDown {
		t.Fatalf("state = %v, want down", got)
	}

	// The transmitter works again: the status probe followed by a reset brings
	// the address back on its own.
	p.line.setWriteErr(nil)
	waitFor(t, 5*time.Second, "the address to come back", func() bool {
		return p.prim.State() == link.StateTransfer
	})
	if ev := recvEvent(t, p.prim.Recv(), time.Second); ev.Kind != link.EventLinkUp {
		t.Fatalf("event = %v, want link up after recovery", ev.Kind)
	}
	probed := false
	for _, f := range p.line.frames() {
		if f.Kind == KindFixed && f.Ctrl.Func() == FuncRequestStatus {
			probed = true
		}
	}
	if !probed {
		t.Fatalf("recovery never probed the link status (frames: %v)", funcNames(p.line.frames()))
	}

	// A confirmed send fails on the wire too, and is reported to the caller.
	p.line.setWriteErr(errBlocked)
	if err := p.prim.Send(ctx, []byte{0x03}, link.SendOptions{}); !errors.Is(err, errBlocked) {
		t.Fatalf("confirmed send = %v, want the write error", err)
	}
}

// TestPrimaryStartFailsWhenTheLineIsDead checks that a reset which cannot be
// transmitted is reported instead of leaving the address half-established.
func TestPrimaryStartFailsWhenTheLineIsDead(t *testing.T) {
	p := newStubPrimary(t, stubPrimaryOptions(), 1)
	p.line.setWriteErr(errBlocked)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	if err := p.prim.Start(ctx); !errors.Is(err, errBlocked) {
		t.Fatalf("Start = %v, want the write error", err)
	}
	if got := p.prim.State(); got != link.StateDown {
		t.Fatalf("state = %v, want down", got)
	}
	if got := p.prim.Stats().Resync.Load(); got != 1 {
		t.Fatalf("Resync = %d, want the failed reset to degrade the address", got)
	}
}

// TestPrimaryFollowsUpAFailedClass1Request covers the second half of a poll: the
// access-demand bit is followed by a class 1 request which may also fail.
func TestPrimaryFollowsUpAFailedClass1Request(t *testing.T) {
	opt := stubPrimaryOptions()
	opt.Timeout = 15 * time.Millisecond
	opt.MaxRetries = 2
	p := newStubPrimary(t, opt, 1)
	demanding := mustEncode(t, Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncNoData, true, false), Addr: 1})
	p.respond(t, func(f Frame) []byte {
		if f.Kind == KindFixed && f.Ctrl.Func() == FuncRequestClass2 {
			return demanding // class 1 data is announced
		}
		if f.Kind == KindFixed && f.Ctrl.Func() == FuncResetLink {
			return []byte{SingleOctet}
		}
		return nil // the class 1 request is never answered
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	if err := p.prim.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if ev := recvEvent(t, p.prim.Recv(), time.Second); ev.Kind != link.EventLinkUp {
		t.Fatalf("first event = %v, want link up", ev.Kind)
	}
	waitFor(t, 5*time.Second, "the class 1 follow-up to time out", func() bool {
		return p.prim.Stats().Timeouts.Load() >= 1
	})
	asked := false
	for _, f := range p.line.frames() {
		if f.Kind == KindFixed && f.Ctrl.Func() == FuncRequestClass1 {
			asked = true
		}
	}
	if !asked {
		t.Fatalf("the access-demand bit was not followed (frames: %v)", funcNames(p.line.frames()))
	}
	// The failed follow-up does not take the address out of service: the poll
	// that produced it succeeded, so the cycle simply carries on and fails the
	// same way again.
	waitFor(t, 5*time.Second, "the follow-up to fail again", func() bool {
		return p.prim.Stats().Timeouts.Load() >= 2
	})
	if got := p.prim.State(); got != link.StateTransfer {
		t.Fatalf("state = %v, want transfer", got)
	}
}

// TestPrimaryDrainsAFullSecondaryBuffer checks that a full receive buffer on the
// responding side keeps the poll running and holds user data back until the
// buffer has drained.
func TestPrimaryDrainsAFullSecondaryBuffer(t *testing.T) {
	opt := stubPrimaryOptions()
	opt.Timeout = 200 * time.Millisecond
	p := newStubPrimary(t, opt, 1)
	full := mustEncode(t, Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncNoData, false, true), Addr: 1})
	r := p.respond(t, func(f Frame) []byte {
		if f.Kind == KindFixed && f.Ctrl.Func() == FuncResetLink {
			return []byte{SingleOctet}
		}
		return full // every answer reports a full buffer
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	if err := p.prim.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if ev := recvEvent(t, p.prim.Recv(), time.Second); ev.Kind != link.EventLinkUp {
		t.Fatalf("first event = %v, want link up", ev.Kind)
	}
	countPolls := func() int {
		n := 0
		for _, f := range p.line.frames() {
			if f.Kind == KindFixed && f.Ctrl.Func() == FuncRequestClass2 {
				n++
			}
		}
		return n
	}
	before := countPolls()
	waitFor(t, 5*time.Second, "the poll cycle to continue while the buffer is full", func() bool {
		return countPolls() > before
	})

	// User data waits: it cannot be confirmed while the station only drains.
	noReply := link.SendOptions{NoReply: true}
	sent := make(chan error, 1)
	go func() { sent <- p.prim.Send(ctx, []byte{0x01, 0x02}, noReply) }()
	select {
	case err := <-sent:
		t.Fatalf("Send returned %v although the buffer is full", err)
	case <-time.After(20 * time.Millisecond):
	}
	for _, f := range p.line.frames() {
		if f.Kind == KindVariable {
			t.Fatalf("user data was sent to a station reporting a full buffer")
		}
	}

	// The buffer drains: the queued PDU leaves and the send completes.
	r.setReply(func(f Frame) []byte {
		if f.Kind == KindVariable {
			return nil
		}
		return []byte{SingleOctet}
	})
	select {
	case err := <-sent:
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the queued PDU was never sent after the buffer drained")
	}
}

// TestPrimaryNackFailsTheExchange checks that a negative acknowledgement is not
// worth retrying, on a poll and on a confirmed send.
func TestPrimaryNackFailsTheExchange(t *testing.T) {
	opt := stubPrimaryOptions()
	opt.MaxRetries = 3
	p := newStubPrimary(t, opt, 1)
	nack := mustEncode(t, Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncNack, false, false), Addr: 1})
	p.respond(t, func(f Frame) []byte {
		if f.Kind == KindFixed && f.Ctrl.Func() == FuncResetLink {
			return []byte{SingleOctet}
		}
		return nack
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	if err := p.prim.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if ev := recvEvent(t, p.prim.Recv(), time.Second); ev.Kind != link.EventLinkUp {
		t.Fatalf("first event = %v, want link up", ev.Kind)
	}

	if err := p.prim.Send(ctx, []byte{0x01}, link.SendOptions{}); !errors.Is(err, link.ErrBusy) {
		t.Fatalf("Send answered with a nack = %v, want link.ErrBusy", err)
	}
	if got := p.prim.Stats().Retransmits.Load(); got != 0 {
		t.Fatalf("Retransmits = %d, a nack must not be retried", got)
	}
}

// TestPrimaryAcceptsEveryAnswerKind covers the answering function codes a poll
// may return.
func TestPrimaryAcceptsEveryAnswerKind(t *testing.T) {
	tests := []struct {
		name  string
		reply Frame
	}{
		{"acknowledgement", Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncAck, false, false), Addr: 1}},
		{"no data", Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncNoData, false, false), Addr: 1}},
		{"link status", Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncStatus, false, false), Addr: 1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := newStubPrimary(t, stubPrimaryOptions(), 1)
			answer := mustEncode(t, tc.reply)
			p.respond(t, func(f Frame) []byte {
				if f.Kind == KindFixed && f.Ctrl.Func() == FuncResetLink {
					return []byte{SingleOctet}
				}
				return answer
			})
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			if err := p.prim.Start(ctx); err != nil {
				t.Fatalf("Start: %v", err)
			}
			if ev := recvEvent(t, p.prim.Recv(), time.Second); ev.Kind != link.EventLinkUp {
				t.Fatalf("first event = %v, want link up", ev.Kind)
			}
			// The poll cycle that follows must accept the answer and keep the
			// address in the transfer state.
			waitFor(t, 5*time.Second, "a poll to be answered", func() bool {
				return p.prim.Stats().RecvFrames.Load() >= 2
			})
			if got := p.prim.State(); got != link.StateTransfer {
				t.Fatalf("state = %v, want transfer", got)
			}
			if got := p.prim.Stats().Resync.Load(); got != 0 {
				t.Fatalf("Resync = %d, a valid answer must not degrade the address", got)
			}
		})
	}
}

// TestPrimaryRejectsAnInitiatingAnswer checks that a responding station which
// leaves the primary bit set is not believed.
func TestPrimaryRejectsAnInitiatingAnswer(t *testing.T) {
	p := newStubPrimary(t, stubPrimaryOptions(), 1)
	answer := mustEncode(t, Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncRequestClass2, false, false), Addr: 1})
	p.respond(t, func(f Frame) []byte {
		if f.Kind == KindFixed && f.Ctrl.Func() == FuncResetLink {
			return []byte{SingleOctet}
		}
		return answer
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	if err := p.prim.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if ev := recvEvent(t, p.prim.Recv(), time.Second); ev.Kind != link.EventLinkUp {
		t.Fatalf("first event = %v, want link up", ev.Kind)
	}
	// The answer is received but not believed: the address stays in transfer
	// and is not degraded on the strength of a frame nobody could have sent.
	waitFor(t, 5*time.Second, "the stray answer to be received", func() bool {
		return p.prim.Stats().RecvFrames.Load() >= 2
	})
	expectNoData(t, p.prim.Recv(), 30*time.Millisecond)
	if got := p.prim.Stats().Resync.Load(); got != 0 {
		t.Fatalf("Resync = %d, a rejected answer must not degrade the address", got)
	}
	if got := p.prim.State(); got != link.StateTransfer {
		t.Fatalf("state = %v, want transfer", got)
	}
}

// TestPrimaryElidesTrafficForOtherAddresses covers the two elide outcomes: a
// control frame for another station is ignored, and user data nobody owns is
// dropped.
func TestPrimaryElidesTrafficForOtherAddresses(t *testing.T) {
	tests := []struct {
		name  string
		reply Frame
	}{
		{
			name:  "a control frame for another address",
			reply: Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncAck, false, false), Addr: 9},
		},
		{
			name:  "user data for an address this bus does not know",
			reply: Frame{Kind: KindVariable, Ctrl: SecondaryCtrl(FuncData, false, false), Addr: 9, ASDU: []byte{0x01, 0x02}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opt := stubPrimaryOptions()
			opt.Timeout = 15 * time.Millisecond
			opt.MaxRetries = 2
			p := newStubPrimary(t, opt, 1)
			answer := mustEncode(t, tc.reply)
			p.respond(t, func(f Frame) []byte {
				if f.Kind == KindFixed && f.Ctrl.Func() == FuncResetLink {
					return []byte{SingleOctet}
				}
				return answer
			})
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			if err := p.prim.Start(ctx); err != nil {
				t.Fatalf("Start: %v", err)
			}
			if ev := recvEvent(t, p.prim.Recv(), time.Second); ev.Kind != link.EventLinkUp {
				t.Fatalf("first event = %v, want link up", ev.Kind)
			}
			// The foreign frame is not the awaited answer, so the poll times out.
			waitFor(t, 5*time.Second, "the poll to time out", func() bool {
				return p.prim.Stats().Timeouts.Load() >= 1
			})
			// Nothing about it is passed on as user data.
			expectNoData(t, p.prim.Recv(), 30*time.Millisecond)
		})
	}
}

// TestPrimaryStopsAwaitingWhenTheLineDies checks that a dead read loop ends the
// wait immediately instead of holding the scheduler for a full timeout.
func TestPrimaryStopsAwaitingWhenTheLineDies(t *testing.T) {
	opt := stubPrimaryOptions()
	opt.Timeout = 5 * time.Second // a timeout would dominate the test
	opt.MaxRetries = 2
	opt.DegradedBackoff = 50 * time.Millisecond
	p := newStubPrimary(t, opt, 1)
	p.respond(t, func(f Frame) []byte {
		if f.Kind == KindFixed && f.Ctrl.Func() == FuncResetLink {
			return []byte{SingleOctet}
		}
		return []byte{0x42} // not a frame: the read loop gives up on it
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	if err := p.prim.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if ev := recvEvent(t, p.prim.Recv(), time.Second); ev.Kind != link.EventLinkUp {
		t.Fatalf("first event = %v, want link up", ev.Kind)
	}
	waitFor(t, 5*time.Second, "the read loop to stop", func() bool { return p.bus.Err() != nil })
	if err := p.bus.Err(); !errors.Is(err, ErrBadStart) {
		t.Fatalf("bus error = %v, want ErrBadStart", err)
	}
	// No answer can arrive any more, so the poll fails without waiting.
	waitFor(t, 5*time.Second, "the address to be degraded", func() bool {
		return p.prim.Stats().Resync.Load() >= 1
	})
}

// TestPrimaryBacksOffADegradedStation checks that a degraded address is probed
// on the backoff cadence instead of on every poll cycle.
func TestPrimaryBacksOffADegradedStation(t *testing.T) {
	opt := stubPrimaryOptions()
	opt.Timeout = 15 * time.Millisecond
	opt.MaxRetries = 1
	opt.DegradedBackoff = time.Second
	p := newStubPrimary(t, opt, 1) // nothing answers at all
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	if err := p.prim.Start(ctx); !errors.Is(err, link.ErrTimeout) {
		t.Fatalf("Start = %v, want link.ErrTimeout", err)
	}
	if got := p.prim.State(); got != link.StateDown {
		t.Fatalf("state = %v, want down", got)
	}

	before := len(p.line.frames())
	time.Sleep(20 * time.Millisecond)
	if after := len(p.line.frames()); after != before {
		t.Fatalf("the station wrote %d frames while backing off, want silence", after-before)
	}
}

// TestPrimaryBackoffIsCapped checks the ceiling of the exponential probe delay.
func TestPrimaryBackoffIsCapped(t *testing.T) {
	opt := stubPrimaryOptions()
	opt.DegradedBackoff = 40 * time.Second
	p := newStubPrimary(t, opt, 1)

	// degrade is owned by the scheduler goroutine, so it is called through it.
	if err := p.prim.call(t.Context(), func() error {
		p.prim.degrade(p.prim.defaultLink)
		p.prim.degrade(p.prim.defaultLink)
		return nil
	}); err != nil {
		t.Fatalf("call: %v", err)
	}
	if got := p.prim.defaultLink.backoff; got != maxBackoff {
		t.Fatalf("backoff = %v, want it capped at %v", got, maxBackoff)
	}
}

// TestPrimaryDropsAClosedLink checks that the poll cycle releases an address
// whose link was closed, and hands out a fresh link for that address later.
func TestPrimaryDropsAClosedLink(t *testing.T) {
	p := newStubPrimary(t, stubPrimaryOptions(), 1)
	stale, err := p.prim.Link(2)
	if err != nil {
		t.Fatalf("Link(2): %v", err)
	}
	if err := stale.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	released := make(chan struct{})
	go func() {
		for range stale.Recv() {
		}
		close(released)
	}()
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("the poll cycle never released the closed address")
	}

	fresh, err := p.prim.Link(2)
	if err != nil {
		t.Fatalf("Link(2) after release: %v", err)
	}
	if fresh == stale {
		t.Fatal("a closed address was handed out again")
	}
}

// TestPrimaryDeliversNothingWithoutUserData covers the empty-ASDU case: a frame
// with no user data is not an event.
func TestPrimaryDeliversNothingWithoutUserData(t *testing.T) {
	p := newStubPrimary(t, stubPrimaryOptions(), 1)
	if err := p.prim.call(t.Context(), func() error {
		p.prim.deliver(p.prim.defaultLink, Frame{Kind: KindVariable})
		return nil
	}); err != nil {
		t.Fatalf("call: %v", err)
	}
	expectNoEvent(t, p.prim.Recv(), 20*time.Millisecond)
}

// ---- secondary station --------------------------------------------------

func newStubSecondary(t *testing.T, opt Options, addr uint16) (*Secondary, *stubLine) {
	t.Helper()
	line := newStubLine()
	bus := NewBus(line, opt)
	s, err := NewSecondary(bus, addr)
	if err != nil {
		t.Fatalf("NewSecondary: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, line
}

// TestSecondaryIgnoresFramesItCannotServe covers the frames a responding
// station must not answer, and the end of its receive loop.
func TestSecondaryIgnoresFramesItCannotServe(t *testing.T) {
	s, line := newStubSecondary(t, testOptions(), 1)
	line.pushFrame(t, Frame{Kind: KindSingle})                                                     // the primary never acknowledges
	line.pushFrame(t, Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncAck, false, false), Addr: 1}) // an answer, not a request
	line.pushFrame(t, Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncRequestClass2, false, false), Addr: 9})

	time.Sleep(5 * time.Millisecond) // no answer is due
	if got := line.frames(); len(got) != 0 {
		t.Fatalf("answered frames it must ignore: %v", funcNames(got))
	}
	if got := s.Stats().RecvFrames.Load(); got != 0 {
		t.Fatalf("RecvFrames = %d, want none of those frames counted", got)
	}

	// Garbage ends the read loop, which is what closes the event channel.
	line.push(0x42)
	waitFor(t, 2*time.Second, "the event channel to close", func() bool {
		select {
		case _, ok := <-s.Recv():
			return !ok
		default:
			return false
		}
	})
}

// TestSecondaryAnswersResetUserProcess covers the remaining request the station
// serves without touching its queues.
func TestSecondaryAnswersResetUserProcess(t *testing.T) {
	s, line := newStubSecondary(t, testOptions(), 1)
	line.pushFrame(t, Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncResetUserProcess, false, false), Addr: 1})

	got := line.waitFrames(t, 1)[0]
	if got.Kind != KindSingle {
		t.Fatalf("answer = %+v, want the E5H acknowledgement", got)
	}
	if got := s.Stats().SentFrames.Load(); got != 1 {
		t.Fatalf("SentFrames = %d, want 1", got)
	}
}

// TestSecondaryReportsDFCWhenTheQueueIsFull covers the buffer-full answer for a
// poll that found nothing to send.
func TestSecondaryReportsDFCWhenTheQueueIsFull(t *testing.T) {
	opt := testOptions()
	opt.QueueDepth = 1
	s, line := newStubSecondary(t, opt, 1)
	if err := s.Send(t.Context(), []byte{0x02}, link.SendOptions{Class: link.Class2}); err != nil {
		t.Fatalf("queue: %v", err)
	}

	// A class 1 poll finds nothing in class 1 but a full buffer overall.
	line.pushFrame(t, Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncRequestClass1, false, false), Addr: 1})
	got := line.waitFrames(t, 1)[0]
	if got.Kind != KindFixed || got.Ctrl.Func() != FuncNoData {
		t.Fatalf("answer = %+v, want a link control frame with no data", got)
	}
	if !got.Ctrl.DFC() {
		t.Fatalf("DFC clear with a full queue: %v", got.Ctrl)
	}
	if got.Ctrl.ACD() {
		t.Fatalf("ACD set with an empty class 1 queue: %v", got.Ctrl)
	}
}

// TestSecondaryKeepsServingWhileWritesFail proves the station still processes
// frames when its transmitter is dead, and falls back to a fresh answer for a
// duplicate when no previous response was recorded.
func TestSecondaryKeepsServingWhileWritesFail(t *testing.T) {
	s, line := newStubSecondary(t, testOptions(), 1)
	line.setWriteErr(errBlocked)

	payload := []byte{0x01, 0x02}
	frame := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, true, true), Addr: 1, ASDU: payload}
	line.pushFrame(t, frame)
	if ev := recvEvent(t, s.Recv(), time.Second); !bytes.Equal(ev.PDU, payload) {
		t.Fatalf("delivered % X, want % X", ev.PDU, payload)
	}

	line.pushFrame(t, frame) // repeat: no answer is on file to repeat
	waitFor(t, time.Second, "the duplicate to be handled", func() bool { return s.Stats().RecvFrames.Load() >= 2 })
	expectNoEvent(t, s.Recv(), 20*time.Millisecond)
	if got := line.frames(); len(got) != 0 {
		t.Fatalf("wrote %v although the transmitter is down", funcNames(got))
	}
	if got := s.Stats().SentFrames.Load(); got != 0 {
		t.Fatalf("SentFrames = %d, want 0 while writes fail", got)
	}
}

func TestSecondarySendValidation(t *testing.T) {
	s, _ := newStubSecondary(t, testOptions(), 1)

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Send(cancelled, []byte{0x01}, link.SendOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Send on a cancelled context = %v, want context.Canceled", err)
	}
	if err := s.Send(t.Context(), nil, link.SendOptions{}); !errors.Is(err, ErrEmptyVariableFrame) {
		t.Fatalf("Send of an empty PDU = %v, want ErrEmptyVariableFrame", err)
	}
	if err := s.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if s.Stats() == nil {
		t.Fatal("Stats() = nil")
	}
	if got := s.State(); got != link.StateDown {
		t.Fatalf("state before a reset = %v, want down", got)
	}
}

// TestSecondarySkipsAnUnencodableAnswer covers the guard that keeps a frame the
// station cannot encode off the line.
func TestSecondarySkipsAnUnencodableAnswer(t *testing.T) {
	s, line := newStubSecondary(t, testOptions(), 1)
	s.emit(Frame{Kind: Kind(9)}) // Encode fails: nothing may reach the bus
	time.Sleep(5 * time.Millisecond)
	if got := line.frames(); len(got) != 0 {
		t.Fatalf("wrote %v for an unencodable frame", funcNames(got))
	}
	if got := s.Stats().SentFrames.Load(); got != 0 {
		t.Fatalf("SentFrames = %d, want 0", got)
	}
}
