package ft12

import (
	"bytes"
	"context"
	"errors"
	"io"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/gythialy/g60870/link"
	"github.com/gythialy/g60870/profile"
	"github.com/gythialy/g60870/transport/serial"
)

// ---- test helpers -------------------------------------------------------

// record is one write or read of a transport, kept with its timestamp so tests
// can assert the timing of the frame gap.
type record struct {
	data []byte
	at   time.Time
}

// recorder wraps one end of a simulated line and remembers every octet that
// crosses it in both directions.
type recorder struct {
	rw  io.ReadWriter
	mu  sync.Mutex
	in  []record
	out []record
}

func (r *recorder) Read(p []byte) (int, error) {
	n, err := r.rw.Read(p)
	if n > 0 {
		r.mu.Lock()
		r.in = append(r.in, record{data: append([]byte(nil), p[:n]...), at: time.Now()})
		r.mu.Unlock()
	}
	return n, err
}

func (r *recorder) Write(p []byte) (int, error) {
	n, err := r.rw.Write(p)
	if n > 0 {
		r.mu.Lock()
		r.out = append(r.out, record{data: append([]byte(nil), p[:n]...), at: time.Now()})
		r.mu.Unlock()
	}
	return n, err
}

func (r *recorder) written() []record {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]record(nil), r.out...)
}

// framesWrote decodes the octets the station wrote; a trailing partial frame is
// ignored.
func (r *recorder) framesWrote() []Frame { return decodeAll(r.written()) }

func decodeAll(recs []record) []Frame {
	var out []Frame
	for _, rec := range recs {
		rd := bytes.NewReader(rec.data)
		for {
			f, err := ReadFrame(rd)
			if err != nil {
				break
			}
			out = append(out, f)
		}
	}
	return out
}

// fakeDirection records the DE/RE transitions an RS-485 driver would see.
type fakeDirection struct {
	mu  sync.Mutex
	log []bool
	err error
}

func (f *fakeDirection) SetDirection(transmit bool) error {
	f.mu.Lock()
	f.log = append(f.log, transmit)
	err := f.err
	f.mu.Unlock()
	return err
}

func (f *fakeDirection) transitions() []bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]bool(nil), f.log...)
}

func recvEvent(t *testing.T, ch <-chan link.Event, d time.Duration) link.Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("event channel closed")
		}
		return ev
	case <-time.After(d):
		t.Fatalf("no event within %v", d)
		return link.Event{}
	}
}

func expectNoEvent(t *testing.T, ch <-chan link.Event, d time.Duration) {
	t.Helper()
	select {
	case ev := <-ch:
		t.Fatalf("unexpected event %+v", ev)
	case <-time.After(d):
	}
}

// waitFor polls cond until it holds or the deadline passes.
func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", d, what)
}

// harness wires a primary and a secondary to the two ends of a simulated line.
type harness struct {
	pair *serial.Pair
	pTap *recorder
	sTap *recorder
	pDir *fakeDirection
	sDir *fakeDirection
	pBus *Bus
	sBus *Bus
	prim *Primary
	sec  *Secondary
}

func newUnbalanced(t *testing.T, opt Options, addr uint16) *harness {
	t.Helper()
	pair := serial.Sim()
	if !pair.PTY {
		t.Logf("no pseudo-terminal (%v): timing assertions fall back to net.Pipe", pair.FallbackErr)
	}
	h := &harness{pair: pair, pDir: &fakeDirection{}, sDir: &fakeDirection{}}
	h.pTap = &recorder{rw: pair.A}
	h.sTap = &recorder{rw: pair.B}

	pOpt, sOpt := opt, opt
	pOpt.Direction, sOpt.Direction = h.pDir, h.sDir
	h.pBus = NewBus(h.pTap, pOpt)
	h.sBus = NewBus(h.sTap, sOpt)

	var err error
	if h.prim, err = NewPrimary(h.pBus, addr); err != nil {
		t.Fatalf("NewPrimary: %v", err)
	}
	if h.sec, err = NewSecondary(h.sBus, addr); err != nil {
		t.Fatalf("NewSecondary: %v", err)
	}
	t.Cleanup(func() {
		_ = h.prim.Close()
		_ = h.sec.Close()
		_ = h.pair.Close()
	})
	return h
}

// testOptions are fast but still exercise the timeouts and the frame gap.
func testOptions() Options {
	return Options{
		Baud:            9600,
		FrameGap:        200 * time.Microsecond,
		Timeout:         200 * time.Millisecond,
		MaxRetries:      profile.DL5101.MaxRetries,
		PollInterval:    time.Millisecond,
		DegradedBackoff: time.Nanosecond,
	}
}

// ---- bus tests ----------------------------------------------------------

// TestBusFrameGap proves the bus pads the line between two frames by the
// configured gap instead of writing back to back.
func TestBusFrameGap(t *testing.T) {
	pair := serial.Sim()
	defer func() { _ = pair.Close() }()
	go func() { _, _ = io.Copy(io.Discard, pair.B) }() // keep the far end drained

	gap := 25 * time.Millisecond
	bus := NewBus(pair.A, Options{Baud: 9600, FrameGap: gap})
	defer func() { _ = bus.Close() }()

	reset := Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncResetLink, false, false), Addr: 1}
	if err := bus.WriteFrame(reset); err != nil {
		t.Fatalf("first write: %v", err)
	}
	start := time.Now()
	if err := bus.WriteFrame(reset); err != nil {
		t.Fatalf("second write: %v", err)
	}
	elapsed := time.Since(start)
	// The gap is measured from the end of the previous write, so the second
	// write may return a hair before a full gap after our own timestamp.
	if elapsed < gap-5*time.Millisecond {
		t.Fatalf("second frame went out after %v, want at least ~%v", elapsed, gap)
	}
	if elapsed > gap+2*time.Second {
		t.Fatalf("second frame waited %v, far longer than the %v gap", elapsed, gap)
	}
}

// TestBusExclusiveDirection checks that concurrent writers never interleave and
// that every frame is bracketed by a transmit/receive direction change.
func TestBusExclusiveDirection(t *testing.T) {
	pair := serial.Sim()
	defer func() { _ = pair.Close() }()
	dir := &fakeDirection{}
	bus := NewBus(pair.A, Options{Baud: 9600, FrameGap: 2 * time.Millisecond, Direction: dir})
	defer func() { _ = bus.Close() }()

	var wg sync.WaitGroup
	for i := range 2 {
		wg.Add(1)
		go func(addr uint16) {
			defer wg.Done()
			f := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, false, true), Addr: addr, ASDU: []byte{byte(addr)}}
			if err := bus.WriteFrame(f); err != nil {
				t.Errorf("WriteFrame: %v", err)
			}
		}(uint16(i + 1))
	}
	wg.Wait()

	got := dir.transitions()
	if len(got) != 4 {
		t.Fatalf("direction transitions = %v, want 4 (tx/rx per frame)", got)
	}
	for i, want := range []bool{true, false, true, false} {
		if got[i] != want {
			t.Fatalf("transitions = %v, want [true false true false]", got)
		}
	}

	// Both frames arrive whole on the far end, in one write each.
	seen := map[uint16]bool{}
	for i := range 2 {
		got, err := ReadFrame(pair.B)
		if err != nil {
			t.Fatalf("read frame %d: %v", i, err)
		}
		if len(got.ASDU) != 1 || got.ASDU[0] != byte(got.Addr) {
			t.Fatalf("frame %+v arrived mangled", got)
		}
		seen[got.Addr] = true
	}
	if !seen[1] || !seen[2] {
		t.Fatalf("addresses seen = %v, want both 1 and 2", seen)
	}
}

// TestBusDeliversWholeFrames checks that the bus splits the octet stream back
// into the frames that were written.
func TestBusDeliversWholeFrames(t *testing.T) {
	pair := serial.Sim()
	defer func() { _ = pair.Close() }()
	bus := NewBus(pair.A, Options{Baud: 9600, FrameGap: time.Millisecond})
	defer func() { _ = bus.Close() }()

	want := []Frame{
		{Kind: KindSingle},
		{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncRequestClass2, false, false), Addr: 7},
		{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, true, true), Addr: 7, ASDU: []byte{0xAA, 0xBB}},
	}
	for _, f := range want {
		if err := bus.WriteFrame(f); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	peer := NewBus(pair.B, Options{Baud: 9600})
	defer func() { _ = peer.Close() }()

	for i, w := range want {
		select {
		case got := <-peer.Recv():
			if got.Kind != w.Kind || got.Ctrl != w.Ctrl || got.Addr != w.Addr || !bytes.Equal(got.ASDU, w.ASDU) {
				t.Fatalf("frame %d = %+v, want %+v", i, got, w)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("frame %d did not arrive", i)
		}
	}
}

// TestBusEnforcesMaxFrameLen checks the baud-dependent frame length limit.
func TestBusEnforcesMaxFrameLen(t *testing.T) {
	pair := serial.Sim()
	defer func() { _ = pair.Close() }()
	go func() { _, _ = io.Copy(io.Discard, pair.B) }()

	bus := NewBus(pair.A, Options{Baud: 300, FrameGap: time.Millisecond})
	defer func() { _ = bus.Close() }()
	if got := bus.MaxFrameLen(); got != 60 {
		t.Fatalf("MaxFrameLen at 300 bps = %d, want 60", got)
	}

	fits := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, false, true), Addr: 1, ASDU: make([]byte, 50)}
	if err := bus.WriteFrame(fits); err != nil {
		t.Fatalf("58-octet frame rejected at 300 bps: %v", err)
	}
	tooLong := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, false, true), Addr: 1, ASDU: make([]byte, 60)}
	if err := bus.WriteFrame(tooLong); !errors.Is(err, ErrFrameTooLong) {
		t.Fatalf("68-octet frame at 300 bps: got %v, want ErrFrameTooLong", err)
	}
}

// TestBusCloseStopsReader checks that Close ends the receive loop.
func TestBusCloseStopsReader(t *testing.T) {
	// A pipe, not a PTY: closing a pseudo-terminal does not reliably interrupt
	// a read that is already blocked inside it (Linux keeps it parked until
	// data arrives), and this test is about Close ending the loop, not about
	// the kernel's fd semantics.
	pair := serial.SimPipe()
	defer func() { _ = pair.Close() }()
	bus := NewBus(pair.B, Options{Baud: 9600})
	ch := bus.Recv() // start the reader before the writer exists
	if err := bus.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case _, ok := <-ch:
		if ok {
			// A frame can only be in flight if something wrote; drain.
			select {
			case _, ok = <-ch:
				if ok {
					t.Fatal("unexpected frame after Close")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("receive channel did not close")
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("receive channel did not close after Close")
	}
	if bus.Err() == nil {
		t.Fatal("Err() = nil after Close, want the read error")
	}
}

// TestBusLinkReset drives a real reset handshake across the simulated line.
func TestBusLinkReset(t *testing.T) {
	h := newUnbalanced(t, testOptions(), 1)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := h.prim.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if got := h.prim.State(); got != link.StateTransfer {
		t.Fatalf("primary state = %v, want transfer", got)
	}
	if got := h.sec.State(); got != link.StateTransfer {
		t.Fatalf("secondary state = %v, want transfer", got)
	}

	pf := h.pTap.framesWrote()
	if len(pf) == 0 {
		t.Fatal("primary wrote nothing")
	}
	if pf[0].Kind != KindFixed || pf[0].Ctrl.Func() != FuncResetLink || !pf[0].Ctrl.Primary() {
		t.Fatalf("first primary frame = %+v, want a fixed link reset", pf[0])
	}
	if pf[0].Ctrl.FCB() || pf[0].Ctrl.FCV() {
		t.Fatalf("link reset carried FCB/FCV: %v", pf[0].Ctrl)
	}

	// The secondary answers on its own goroutine, so wait for the frame instead
	// of snapshotting the tap the instant Start returns: on a slow runner the
	// reply has not landed yet and the test failed a correct exchange.
	waitFor(t, time.Second, "the secondary to answer the reset", func() bool {
		return len(h.sTap.framesWrote()) > 0
	})
	sf := h.sTap.framesWrote()
	if sf[0].Kind != KindSingle {
		t.Fatalf("first secondary frame = %+v, want the E5H acknowledgement", sf[0])
	}
	if ev := recvEvent(t, h.prim.Recv(), time.Second); ev.Kind != link.EventLinkUp {
		t.Fatalf("primary event = %v, want link up", ev.Kind)
	}
}

// TestBusPollingCadence checks the poll cycle keeps running and that every
// frame respects the frame gap.
func TestBusPollingCadence(t *testing.T) {
	opt := testOptions()
	h := newUnbalanced(t, opt, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := h.prim.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	go drain(t, h.prim.Recv())

	time.Sleep(150 * time.Millisecond)

	recs := h.pTap.written()
	if len(recs) < 4 {
		t.Fatalf("primary wrote %d frames in 150ms, want a continuous poll cycle", len(recs))
	}
	polls := 0
	for i, rec := range recs {
		if i > 0 {
			if d := rec.at.Sub(recs[i-1].at); d < opt.FrameGap/2 {
				t.Fatalf("frames %d and %d are %v apart, closer than the %v gap", i-1, i, d, opt.FrameGap)
			}
		}
		for _, f := range decodeAll([]record{rec}) {
			if f.Kind == KindFixed && f.Ctrl.Func() == FuncRequestClass2 {
				polls++
			}
		}
	}
	if polls < 3 {
		t.Fatalf("saw %d class 2 polls, want at least 3", polls)
	}
}

// TestBusACDFollowUp checks that the primary follows the access-demand bit with
// a class 1 poll and delivers the queued event.
func TestBusACDFollowUp(t *testing.T) {
	h := newUnbalanced(t, testOptions(), 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := h.prim.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if ev := recvEvent(t, h.prim.Recv(), time.Second); ev.Kind != link.EventLinkUp {
		t.Fatalf("first event = %v, want link up", ev.Kind)
	}

	first := []byte{0x01, 0x02, 0x03}
	second := []byte{0x04, 0x05}
	if err := h.sec.Send(ctx, first, link.SendOptions{Class: link.Class1}); err != nil {
		t.Fatalf("queue class 1: %v", err)
	}
	if err := h.sec.Send(ctx, second, link.SendOptions{Class: link.Class1}); err != nil {
		t.Fatalf("queue class 1: %v", err)
	}

	ev1 := recvEvent(t, h.prim.Recv(), 2*time.Second)
	ev2 := recvEvent(t, h.prim.Recv(), 2*time.Second)
	if ev1.Kind != link.EventData || ev2.Kind != link.EventData {
		t.Fatalf("events %v and %v, want data", ev1.Kind, ev2.Kind)
	}
	got := [][]byte{ev1.PDU, ev2.PDU}
	if !bytes.Equal(got[0], first) || !bytes.Equal(got[1], second) {
		t.Fatalf("received % X, want % X then % X", got, first, second)
	}

	// The class 2 poll that carried class 1 data must have set ACD, and the
	// primary must have followed it with a class 1 request.
	var pf = h.pTap.framesWrote()
	followUp := -1
	for i, f := range pf {
		if f.Kind == KindFixed && f.Ctrl.Func() == FuncRequestClass1 {
			followUp = i
			break
		}
	}
	if followUp < 1 {
		t.Fatalf("primary never sent a class 1 request (frames: %v)", funcNames(pf))
	}
	if prev := pf[followUp-1]; prev.Ctrl.Func() != FuncRequestClass2 {
		t.Fatalf("class 1 request followed %v, want a class 2 poll", prev.Ctrl.Func())
	}

	sf := h.sTap.framesWrote()
	withACD := 0
	for _, f := range sf {
		if f.Ctrl.ACD() {
			withACD++
		}
	}
	if withACD == 0 {
		t.Fatalf("secondary never set ACD (frames: %v)", funcNames(sf))
	}
}

func funcNames(frames []Frame) []string {
	out := make([]string, len(frames))
	for i, f := range frames {
		out[i] = f.Kind.String() + ":" + f.Ctrl.Func().String()
	}
	return out
}

// drain consumes events so the link does not block on back-pressure.
func drain(t *testing.T, ch <-chan link.Event) {
	for range ch {
		_ = t
	}
}

// rawPeer is a scripted station on the far end of a line. It decodes frames as
// they arrive, keeps them in order for assertions and offers them on a channel
// so a test can answer them one by one.
type rawPeer struct {
	rw io.ReadWriter
	in chan Frame

	mu   sync.Mutex
	seen []Frame
}

func newRawPeer(rw io.ReadWriter) *rawPeer {
	p := &rawPeer{rw: rw, in: make(chan Frame, 64)}
	go func() {
		defer close(p.in)
		for {
			f, err := ReadFrame(rw)
			if err != nil {
				return
			}
			p.mu.Lock()
			p.seen = append(p.seen, f)
			p.mu.Unlock()
			p.in <- f
		}
	}()
	return p
}

// frames returns every frame the peer has read so far, in order.
func (p *rawPeer) frames() []Frame {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Frame(nil), p.seen...)
}

// next waits for the next frame.
func (p *rawPeer) next(d time.Duration) (Frame, bool) {
	select {
	case f, ok := <-p.in:
		return f, ok
	case <-time.After(d):
		return Frame{}, false
	}
}

// recv waits for the next frame and fails the test if none arrives.
func (p *rawPeer) recv(t *testing.T, d time.Duration) Frame {
	t.Helper()
	f, ok := p.next(d)
	if !ok {
		t.Fatalf("no frame within %v", d)
	}
	return f
}

// reply writes a frame without touching *testing.T, so a responder goroutine
// may use it.
func (p *rawPeer) reply(f Frame) error {
	data, err := f.Encode()
	if err != nil {
		return err
	}
	_, err = p.rw.Write(data)
	return err
}

func (p *rawPeer) send(t *testing.T, f Frame) {
	t.Helper()
	if err := p.reply(f); err != nil {
		t.Fatalf("send %+v: %v", f, err)
	}
}

// TestFrameGapDerivedFromBaud checks the default gap: 33 bit times at the
// configured baud rate, overridable per bus.
func TestFrameGapDerivedFromBaud(t *testing.T) {
	pair := serial.SimPipe()
	defer func() { _ = pair.Close() }()

	bus := NewBus(pair.A, Options{Baud: 1200})
	defer func() { _ = bus.Close() }()
	want := time.Duration(DefaultFrameGapBits) * BitTime(1200)
	if got := bus.FrameGap(); got != want {
		t.Fatalf("FrameGap = %v, want %v (33 bit times at 1200 bps)", got, want)
	}
	if got, wantBit := BitTime(9600), time.Second/9600; got != wantBit {
		t.Fatalf("BitTime(9600) = %v, want %v", got, wantBit)
	}

	override := NewBus(pair.B, Options{Baud: 9600, FrameGap: 7 * time.Millisecond})
	defer func() { _ = override.Close() }()
	if got := override.FrameGap(); got != 7*time.Millisecond {
		t.Fatalf("FrameGap = %v, want the 7ms override", got)
	}
	if got := NewBus(pair.B, Options{Baud: 300}).MaxFrameLen(); got != 60 {
		t.Fatalf("MaxFrameLen at 300 bps = %d, want 60", got)
	}
}

// TestNoGoroutineLeakAfterClose asserts the design invariant that a closed link
// leaves no goroutine behind.
func TestNoGoroutineLeakAfterClose(t *testing.T) {
	settle := func(baseline int) bool {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if runtime.NumGoroutine() <= baseline+2 {
				return true
			}
			time.Sleep(5 * time.Millisecond)
		}
		return false
	}
	if !settle(runtime.NumGoroutine()) {
		t.Fatalf("goroutines are already settling: %d running", runtime.NumGoroutine())
	}
	baseline := runtime.NumGoroutine()

	opt := testOptions()
	h := newUnbalanced(t, opt, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := h.prim.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := h.sec.Send(ctx, []byte{0x01}, link.SendOptions{Class: link.Class1}); err != nil {
		t.Fatalf("queue: %v", err)
	}
	recvEvent(t, h.prim.Recv(), 2*time.Second)

	if err := h.prim.Close(); err != nil {
		t.Fatalf("primary Close: %v", err)
	}
	if err := h.sec.Close(); err != nil {
		t.Fatalf("secondary Close: %v", err)
	}
	if err := h.pair.Close(); err != nil {
		t.Fatalf("pair Close: %v", err)
	}
	if !settle(baseline) {
		t.Fatalf("goroutines still running after Close: %d, baseline %d", runtime.NumGoroutine(), baseline)
	}

	// Close is idempotent on both link types.
	if err := h.prim.Close(); err != nil {
		t.Fatalf("second primary Close: %v", err)
	}
	if err := h.sec.Close(); err != nil {
		t.Fatalf("second secondary Close: %v", err)
	}
}

// TestBusAddrMultiplexing checks that one bus fans out into per-address links
// that share a single polling loop.
func TestBusAddrMultiplexing(t *testing.T) {
	opt := testOptions()
	opt.MaxRetries = 2
	pair := serial.SimPipe()
	defer func() { _ = pair.Close() }()
	bus := NewBus(pair.A, opt)
	defer func() { _ = bus.Close() }()
	peer := newRawPeer(pair.B)

	first, err := bus.Addr(1)
	if err != nil {
		t.Fatalf("Addr(1): %v", err)
	}
	second, err := bus.Addr(2)
	if err != nil {
		t.Fatalf("Addr(2): %v", err)
	}

	// Only address 2 is answered; address 1 is never started at all.
	go func() {
		for fr := range peer.in {
			if fr.Addr == 2 {
				_ = peer.reply(Frame{Kind: KindSingle})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := second.Start(ctx); err != nil {
		t.Fatalf("Start of address 2: %v", err)
	}
	if err := second.Send(ctx, []byte{0x01}, link.SendOptions{Addr: 2, Class: link.Class1}); err != nil {
		t.Fatalf("Send to address 2: %v", err)
	}
	if got := second.State(); got != link.StateTransfer {
		t.Fatalf("address 2 state = %v, want transfer", got)
	}
	if got := first.State(); got != link.StateDown {
		t.Fatalf("address 1 state = %v, want down", got)
	}

	// Closing the bus stops the shared scheduler, so later sends fail fast.
	if err := bus.Close(); err != nil {
		t.Fatalf("bus Close: %v", err)
	}
	if err := second.Send(ctx, []byte{0x02}, link.SendOptions{Addr: 2}); !errors.Is(err, link.ErrClosed) {
		t.Fatalf("Send after bus Close = %v, want link.ErrClosed", err)
	}
}

// TestBusAddrRejectsBalancedMode checks that balanced mode asks for an explicit
// peer address instead of guessing one.
func TestBusAddrRejectsBalancedMode(t *testing.T) {
	pair := serial.SimPipe()
	defer func() { _ = pair.Close() }()
	opt := testOptions()
	opt.Mode = ModeBalanced
	bus := NewBus(pair.A, opt)
	defer func() { _ = bus.Close() }()

	if _, err := bus.Addr(1); !errors.Is(err, ErrBalancedNeedsPeer) {
		t.Fatalf("Addr in balanced mode = %v, want ErrBalancedNeedsPeer", err)
	}
}
