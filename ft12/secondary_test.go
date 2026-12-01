package ft12

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gythialy/go60870/link"
	"github.com/gythialy/go60870/transport/serial"
)

// secondaryFixture wires a secondary to a scripted peer (a stand-in primary).
type secondaryFixture struct {
	pair *serial.Pair
	bus  *Bus
	sec  *Secondary
	peer *rawPeer
}

func newSecondaryFixture(t *testing.T, opt Options, addr uint16) *secondaryFixture {
	t.Helper()
	pair := serial.SimPipe()
	bus := NewBus(pair.A, opt)
	sec, err := NewSecondary(bus, addr)
	if err != nil {
		t.Fatalf("NewSecondary: %v", err)
	}
	f := &secondaryFixture{pair: pair, bus: bus, sec: sec, peer: newRawPeer(pair.B)}
	t.Cleanup(func() {
		_ = sec.Close()
		_ = pair.Close()
	})
	return f
}

func (f *secondaryFixture) poll(t *testing.T, fn Func) Frame {
	t.Helper()
	f.peer.send(t, Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(fn, false, false), Addr: frameAddr(f.sec.Addr())})
	return f.peer.recv(t, 2*time.Second)
}

// TestSecondaryAnswersPolls checks the two queues and the "nothing to say"
// answer.
func TestSecondaryAnswersPolls(t *testing.T) {
	f := newSecondaryFixture(t, testOptions(), 1)
	ctx := context.Background()

	class2 := []byte{0x2A, 0x01, 0x07, 0x00}
	if err := f.sec.Send(ctx, class2, link.SendOptions{Class: link.Class2}); err != nil {
		t.Fatalf("queue class 2: %v", err)
	}

	got := f.poll(t, FuncRequestClass2)
	if got.Kind != KindVariable || got.Ctrl.Func() != FuncData {
		t.Fatalf("answer = %v %v, want a variable data frame", got.Kind, got.Ctrl.Func())
	}
	if got.Ctrl.Primary() {
		t.Fatalf("answer marked as initiating: %v", got.Ctrl)
	}
	if got.Ctrl.ACD() {
		t.Fatalf("ACD set with an empty class 1 queue: %v", got.Ctrl)
	}
	if !bytes.Equal(got.ASDU, class2) {
		t.Fatalf("ASDU = % X, want % X", got.ASDU, class2)
	}

	// Nothing left: the shortest legal answer is the single character E5H.
	if got := f.poll(t, FuncRequestClass2); got.Kind != KindSingle {
		t.Fatalf("empty poll answer = %v, want E5H", got.Kind)
	}
}

// TestSecondaryACDFollowUp checks that class 1 data is announced and handed
// over on request.
func TestSecondaryACDFollowUp(t *testing.T) {
	f := newSecondaryFixture(t, testOptions(), 1)
	ctx := context.Background()

	first := []byte{0x01, 0x02}
	second := []byte{0x03, 0x04}
	for _, pdu := range [][]byte{first, second} {
		if err := f.sec.Send(ctx, pdu, link.SendOptions{Class: link.Class1}); err != nil {
			t.Fatalf("queue class 1: %v", err)
		}
	}

	// A class 2 poll finds class 1 data waiting and sets ACD, because one
	// item is still queued.
	got := f.poll(t, FuncRequestClass2)
	if !bytes.Equal(got.ASDU, first) {
		t.Fatalf("class 2 poll answer = % X, want the class 1 item % X", got.ASDU, first)
	}
	if !got.Ctrl.ACD() {
		t.Fatalf("ACD clear while class 1 still holds data: %v", got.Ctrl)
	}

	got = f.poll(t, FuncRequestClass1)
	if !bytes.Equal(got.ASDU, second) {
		t.Fatalf("class 1 answer = % X, want % X", got.ASDU, second)
	}
	if got.Ctrl.ACD() {
		t.Fatalf("ACD still set with an empty class 1 queue: %v", got.Ctrl)
	}

	if got := f.poll(t, FuncRequestClass1); got.Kind != KindSingle {
		t.Fatalf("answer with nothing queued = %v, want E5H", got.Kind)
	}
}

// TestSecondaryClass1Wins checks the priority rule when both queues hold data.
func TestSecondaryClass1Wins(t *testing.T) {
	f := newSecondaryFixture(t, testOptions(), 1)
	ctx := context.Background()

	event := []byte{0x01, 0x01}
	secondEvent := []byte{0x01, 0x02}
	background := []byte{0x02}
	if err := f.sec.Send(ctx, background, link.SendOptions{Class: link.Class2}); err != nil {
		t.Fatal(err)
	}
	for _, pdu := range [][]byte{event, secondEvent} {
		if err := f.sec.Send(ctx, pdu, link.SendOptions{Class: link.Class1}); err != nil {
			t.Fatal(err)
		}
	}

	got := f.poll(t, FuncRequestClass2)
	if !bytes.Equal(got.ASDU, event) {
		t.Fatalf("class 2 poll returned % X, want the class 1 item % X", got.ASDU, event)
	}
	if !got.Ctrl.ACD() {
		t.Fatalf("class 1 still queued but ACD clear: %v", got.Ctrl)
	}
	if got := f.poll(t, FuncRequestClass1); !bytes.Equal(got.ASDU, secondEvent) {
		t.Fatalf("class 1 answer = % X, want % X", got.ASDU, secondEvent)
	}
	// Only now does the background queue get its turn.
	if got := f.poll(t, FuncRequestClass2); !bytes.Equal(got.ASDU, background) {
		t.Fatalf("class 2 answer = % X, want the background item % X", got.ASDU, background)
	}
}

// TestSecondaryDFC checks the buffer-full signal and the back-pressure on Send.
func TestSecondaryDFC(t *testing.T) {
	opt := testOptions()
	opt.QueueDepth = 2
	f := newSecondaryFixture(t, opt, 1)
	ctx := context.Background()

	if err := f.sec.Send(ctx, []byte{0x01}, link.SendOptions{Class: link.Class1}); err != nil {
		t.Fatal(err)
	}
	if err := f.sec.Send(ctx, []byte{0x02}, link.SendOptions{Class: link.Class2}); err != nil {
		t.Fatal(err)
	}
	if err := f.sec.Send(ctx, []byte{0x03}, link.SendOptions{Class: link.Class2}); !errors.Is(err, link.ErrBusy) {
		t.Fatalf("Send to a full queue = %v, want link.ErrBusy", err)
	}

	got := f.poll(t, FuncRequestClass2)
	if !got.Ctrl.DFC() {
		t.Fatalf("DFC clear with a full queue: %v", got.Ctrl)
	}
	if got.Kind != KindVariable || !bytes.Equal(got.ASDU, []byte{0x01}) {
		t.Fatalf("answer = %v % X, want the class 1 item", got.Kind, got.ASDU)
	}
}

// TestSecondaryDuplicateFrameRepeatsResponse checks the FCB duplicate rule: an
// unchanged frame count bit means the primary missed the answer, so the same
// answer goes out again and nothing is processed twice.
func TestSecondaryDuplicateFrameRepeatsResponse(t *testing.T) {
	f := newSecondaryFixture(t, testOptions(), 1)
	ctx := context.Background()

	queued := []byte{0x09, 0x08}
	if err := f.sec.Send(ctx, queued, link.SendOptions{Class: link.Class1}); err != nil {
		t.Fatal(err)
	}

	payload := []byte{0xAA, 0xBB}
	frame := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, true, true), Addr: 1, ASDU: payload}
	f.peer.send(t, frame)
	first := f.peer.recv(t, 2*time.Second)
	if !first.Ctrl.ACD() {
		t.Fatalf("first acknowledgement = %v, want ACD set (class 1 queued)", first.Ctrl)
	}
	if ev := recvEvent(t, f.sec.Recv(), 2*time.Second); !bytes.Equal(ev.PDU, payload) {
		t.Fatalf("delivered % X, want % X", ev.PDU, payload)
	}

	// Same frame again: identical control field, so it is a repeat.
	f.peer.send(t, frame)
	second := f.peer.recv(t, 2*time.Second)

	firstBytes, err := first.Encode()
	if err != nil {
		t.Fatal(err)
	}
	secondBytes, err := second.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstBytes, secondBytes) {
		t.Fatalf("repeat answer = % X, want the previous % X", secondBytes, firstBytes)
	}
	expectNoEvent(t, f.sec.Recv(), 100*time.Millisecond)

	// The queued item is untouched, which proves the duplicate was not
	// processed as new data.
	if got := f.poll(t, FuncRequestClass1); !bytes.Equal(got.ASDU, queued) {
		t.Fatalf("class 1 answer = % X, want the queued % X", got.ASDU, queued)
	}
}

// TestSecondaryTogglesOnChangedFCB checks that a new FCB is treated as new data.
func TestSecondaryTogglesOnChangedFCB(t *testing.T) {
	f := newSecondaryFixture(t, testOptions(), 1)

	first := []byte{0x01}
	second := []byte{0x02}
	f.peer.send(t, Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, true, true), Addr: 1, ASDU: first})
	f.peer.recv(t, 2*time.Second)
	f.peer.send(t, Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, false, true), Addr: 1, ASDU: second})
	f.peer.recv(t, 2*time.Second)

	for _, want := range [][]byte{first, second} {
		ev := recvEvent(t, f.sec.Recv(), 2*time.Second)
		if !bytes.Equal(ev.PDU, want) {
			t.Fatalf("delivered % X, want % X", ev.PDU, want)
		}
	}
}

// TestSecondaryResetClearsQueues checks the reset handshake.
func TestSecondaryResetClearsQueues(t *testing.T) {
	f := newSecondaryFixture(t, testOptions(), 1)
	ctx := context.Background()

	if err := f.sec.Send(ctx, []byte{0x01}, link.SendOptions{Class: link.Class1}); err != nil {
		t.Fatal(err)
	}
	f.peer.send(t, Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncResetLink, false, false), Addr: 1})
	if got := f.peer.recv(t, 2*time.Second); got.Kind != KindSingle {
		t.Fatalf("reset answer = %+v, want E5H", got)
	}
	if ev := recvEvent(t, f.sec.Recv(), 2*time.Second); ev.Kind != link.EventLinkUp {
		t.Fatalf("event = %v, want link up", ev.Kind)
	}
	if got := f.sec.State(); got != link.StateTransfer {
		t.Fatalf("state = %v, want transfer", got)
	}
	if got := f.poll(t, FuncRequestClass1); got.Kind != KindSingle {
		t.Fatalf("queued data survived the reset: %+v", got)
	}
}

// TestSecondaryStatusAndNack checks the two remaining answer kinds.
func TestSecondaryStatusAndNack(t *testing.T) {
	f := newSecondaryFixture(t, testOptions(), 1)

	got := f.poll(t, FuncRequestStatus)
	if got.Kind != KindFixed || got.Ctrl.Func() != FuncStatus || got.Ctrl.Primary() {
		t.Fatalf("status answer = %+v, want a responding link-status frame", got)
	}

	f.peer.send(t, Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(Func(2), false, false), Addr: 1})
	got = f.peer.recv(t, 2*time.Second)
	if got.Ctrl.Func() != FuncNack || got.Ctrl.Primary() {
		t.Fatalf("answer to an unknown function = %+v, want a nack", got)
	}
}

// TestSecondaryIgnoresForeignTraffic checks addressing: frames for another
// station are ignored, broadcast data is accepted without an answer.
func TestSecondaryIgnoresForeignTraffic(t *testing.T) {
	f := newSecondaryFixture(t, testOptions(), 1)

	foreign := Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncRequestClass2, false, false), Addr: 7}
	f.peer.send(t, foreign)
	if got, ok := f.peer.next(150 * time.Millisecond); ok {
		t.Fatalf("answered a frame for another address: %+v", got)
	}

	payload := []byte{0x2D, 0x01, 0x06, 0x00}
	broadcast := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendNoReply, false, false), Addr: byte(AddrBroadcast), ASDU: payload}
	f.peer.send(t, broadcast)
	if ev := recvEvent(t, f.sec.Recv(), 2*time.Second); !bytes.Equal(ev.PDU, payload) {
		t.Fatalf("broadcast delivered % X, want % X", ev.PDU, payload)
	}
	if got, ok := f.peer.next(150 * time.Millisecond); ok {
		t.Fatalf("answered a broadcast frame: %+v", got)
	}
}

// TestSecondaryNeverInitiates proves the station stays silent unless it is
// asked something.
func TestSecondaryNeverInitiates(t *testing.T) {
	f := newSecondaryFixture(t, testOptions(), 1)

	if err := f.sec.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := f.peer.frames(); len(got) != 0 {
		t.Fatalf("Start sent %v, the responding side must not initiate", funcNames(got))
	}
	f.poll(t, FuncRequestClass2)
	time.Sleep(100 * time.Millisecond)
	if got := f.peer.frames(); len(got) != 1 {
		t.Fatalf("wrote %d frames, want exactly the one answer", len(got))
	}
}
