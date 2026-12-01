package ft12

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gythialy/go60870/link"
	"github.com/gythialy/go60870/profile"
	"github.com/gythialy/go60870/transport/serial"
)

// primaryFixture wires a primary to a scripted peer over a simulated line.
type primaryFixture struct {
	pair *serial.Pair
	bus  *Bus
	prim *Primary
	peer *rawPeer
}

func newPrimaryFixture(t *testing.T, opt Options, addr uint16) *primaryFixture {
	t.Helper()
	pair := serial.SimPipe()
	bus := NewBus(pair.A, opt)
	prim, err := NewPrimary(bus, addr)
	if err != nil {
		t.Fatalf("NewPrimary: %v", err)
	}
	f := &primaryFixture{pair: pair, bus: bus, prim: prim, peer: newRawPeer(pair.B)}
	t.Cleanup(func() {
		_ = prim.Close()
		_ = pair.Close()
	})
	return f
}

// respondAcks keeps the link alive: it acknowledges resets and answers class
// polls with "no data", but never answers user data, which is what the tests
// below want to observe failing.
func (f *primaryFixture) respondAcks() {
	go func() {
		for fr := range f.peer.in {
			switch {
			case fr.Kind == KindFixed && fr.Ctrl.Func() == FuncResetLink:
				_ = f.peer.reply(Frame{Kind: KindSingle})
			case fr.Kind == KindFixed && fr.Ctrl.Func() == FuncRequestClass2:
				_ = f.peer.reply(Frame{Kind: KindSingle})
			case fr.Kind == KindFixed && fr.Ctrl.Func() == FuncRequestClass1:
				_ = f.peer.reply(Frame{Kind: KindSingle})
			}
		}
	}()
}

func testPrimaryOptions() Options {
	opt := testOptions()
	opt.Timeout = 15 * time.Millisecond
	return opt
}

// TestPrimarySixFailuresDegradeToStatus proves the retry rule: the same frame is
// sent six times with an unchanged FCB, then the station falls back to
// link-status requests instead of blocking the bus.
func TestPrimarySixFailuresDegradeToStatus(t *testing.T) {
	f := newPrimaryFixture(t, testPrimaryOptions(), 1)
	f.respondAcks()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := f.prim.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if ev := recvEvent(t, f.prim.Recv(), 2*time.Second); ev.Kind != link.EventLinkUp {
		t.Fatalf("first event = %v, want link up", ev.Kind)
	}

	pdu := []byte{0x64, 0x01, 0x06, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00}
	if err := f.prim.Send(ctx, pdu, link.SendOptions{Class: link.Class1}); !errors.Is(err, link.ErrTimeout) {
		t.Fatalf("Send error = %v, want link.ErrTimeout", err)
	}

	// The degraded station is probed with a link-status request on the next
	// cycle; wait for it instead of assuming it already happened.
	waitFor(t, 2*time.Second, "a link-status probe after the sixth failure", func() bool {
		for _, fr := range f.peer.frames() {
			if fr.Kind == KindFixed && fr.Ctrl.Func() == FuncRequestStatus {
				return true
			}
		}
		return false
	})

	frames := f.peer.frames()
	first := -1
	for i, fr := range frames {
		if fr.Kind == KindVariable {
			first = i
			break
		}
	}
	if first < 0 {
		t.Fatalf("no user data frame was sent (frames: %v)", funcNames(frames))
	}
	if len(frames) < first+7 {
		t.Fatalf("only %d frames after the data frame, want 6 attempts and a probe", len(frames)-first)
	}

	// Six identical attempts: same function, same FCB, same payload. A retry
	// that toggled the FCB would let the secondary treat it as new data.
	for i := first; i < first+6; i++ {
		fr := frames[i]
		if fr.Kind != KindVariable || fr.Ctrl.Func() != FuncSendConfirm {
			t.Fatalf("attempt %d = %v %v, want send/confirm", i-first+1, fr.Kind, fr.Ctrl.Func())
		}
		if !fr.Ctrl.Primary() || !fr.Ctrl.FCV() {
			t.Fatalf("attempt %d lost PRM/FCV: %v", i-first+1, fr.Ctrl)
		}
		if fr.Ctrl != frames[first].Ctrl {
			t.Fatalf("attempt %d control = %v, want the unchanged %v", i-first+1, fr.Ctrl, frames[first].Ctrl)
		}
		if !bytes.Equal(fr.ASDU, pdu) {
			t.Fatalf("attempt %d ASDU = % X, want % X", i-first+1, fr.ASDU, pdu)
		}
	}

	// The seventh frame is the degradation probe, not more data.
	if probe := frames[first+6]; probe.Kind != KindFixed || probe.Ctrl.Func() != FuncRequestStatus {
		t.Fatalf("frame after six failures = %v %v, want a link-status request", probe.Kind, probe.Ctrl.Func())
	}

	stats := f.prim.Stats()
	if got := stats.Retransmits.Load(); got < 5 {
		t.Fatalf("Retransmits = %d, want at least 5", got)
	}
	if want := uint64(profile.DL5101.MaxRetries); stats.Timeouts.Load() < want {
		t.Fatalf("Timeouts = %d, want at least %d", stats.Timeouts.Load(), want)
	}
	if got := stats.Resync.Load(); got < 1 {
		t.Fatalf("Resync = %d, want the station to be degraded", got)
	}
	if got := f.prim.State(); got != link.StateDown {
		t.Fatalf("state = %v, want down after degradation", got)
	}
}

// TestPrimaryDeadAddressDoesNotBlockOthers proves failure isolation: a station
// that never answers degrades while another address keeps transferring data.
func TestPrimaryDeadAddressDoesNotBlockOthers(t *testing.T) {
	opt := testPrimaryOptions()
	opt.MaxRetries = 2
	f := newPrimaryFixture(t, opt, 1)

	link2, err := f.prim.Link(2)
	if err != nil {
		t.Fatalf("Link(2): %v", err)
	}

	// Station 1 is dead: never answer its frames. Station 2 behaves.
	go func() {
		for fr := range f.peer.in {
			if fr.Addr != 2 {
				continue
			}
			switch {
			case fr.Kind == KindFixed && fr.Ctrl.Func() == FuncResetLink:
				_ = f.peer.reply(Frame{Kind: KindSingle})
			case fr.Kind == KindFixed:
				_ = f.peer.reply(Frame{Kind: KindSingle})
			case fr.Kind == KindVariable:
				_ = f.peer.reply(Frame{Kind: KindSingle}) // ack the user data
			}
		}
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// Address 1 is started too, and will keep failing in the background while
	// address 2 does its work.
	failed := make(chan error, 1)
	go func() { failed <- f.prim.Start(ctx) }()

	if err := link2.Start(ctx); err != nil {
		t.Fatalf("Link(2).Start: %v", err)
	}
	if ev := recvEvent(t, link2.Recv(), 2*time.Second); ev.Kind != link.EventLinkUp {
		t.Fatalf("event = %v, want link up on address 2", ev.Kind)
	}
	if err := link2.Send(ctx, []byte{0x01, 0x02, 0x03}, link.SendOptions{Addr: 2, Class: link.Class1}); err != nil {
		t.Fatalf("Send to address 2: %v", err)
	}

	// Address 1 must have been degraded rather than retried forever.
	waitFor(t, 5*time.Second, "address 1 to be degraded", func() bool {
		return f.prim.Stats().Resync.Load() >= 1
	})
	select {
	case err := <-failed:
		if !errors.Is(err, link.ErrTimeout) {
			t.Fatalf("Start of the dead address = %v, want link.ErrTimeout", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start of the dead address never returned")
	}

	countPolls := func() int {
		n := 0
		for _, fr := range f.peer.frames() {
			if fr.Addr == 2 && fr.Kind == KindFixed && fr.Ctrl.Func() == FuncRequestClass2 {
				n++
			}
		}
		return n
	}
	before := countPolls()
	time.Sleep(100 * time.Millisecond)
	if after := countPolls(); after <= before {
		t.Fatalf("address 2 stopped being polled (%d -> %d) while address 1 was down", before, after)
	}
}

// TestPrimaryDeliversTrafficForAnotherAddress checks that a frame belonging to
// another address is not mistaken for the answer that is being awaited.
func TestPrimaryDeliversTrafficForAnotherAddress(t *testing.T) {
	f := newPrimaryFixture(t, testPrimaryOptions(), 1)
	link2, err := f.prim.Link(2)
	if err != nil {
		t.Fatalf("Link(2): %v", err)
	}

	// Answer the reset of address 1, then answer its first class 2 poll with
	// data for address 2 instead of an answer for address 1.
	payload := []byte{0x2A, 0x01, 0x07, 0x00}
	go func() {
		for fr := range f.peer.in {
			switch {
			case fr.Addr == 1 && fr.Kind == KindFixed && fr.Ctrl.Func() == FuncResetLink:
				_ = f.peer.reply(Frame{Kind: KindSingle})
			case fr.Addr == 1 && fr.Kind == KindFixed && fr.Ctrl.Func() == FuncRequestClass2:
				_ = f.peer.reply(Frame{Kind: KindVariable, Ctrl: SecondaryCtrl(FuncData, false, false), Addr: 2, ASDU: payload})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := f.prim.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// The link-up event belongs to address 1 and arrives first.
	if ev := recvEvent(t, f.prim.Recv(), 2*time.Second); ev.Kind != link.EventLinkUp {
		t.Fatalf("first event = %v, want link up", ev.Kind)
	}

	ev := recvEvent(t, link2.Recv(), 3*time.Second)
	if ev.Kind != link.EventData || !bytes.Equal(ev.PDU, payload) {
		t.Fatalf("address 2 received %v % X, want % X", ev.Kind, ev.PDU, payload)
	}
}

// TestPrimarySendNoReply checks the unconfirmed send path: the frame carries
// FC=4 with FCV clear and Send returns without waiting for an answer.
func TestPrimarySendNoReply(t *testing.T) {
	f := newPrimaryFixture(t, testPrimaryOptions(), 1)
	f.respondAcks()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := f.prim.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if ev := recvEvent(t, f.prim.Recv(), 2*time.Second); ev.Kind != link.EventLinkUp {
		t.Fatalf("first event = %v, want link up", ev.Kind)
	}

	pdu := []byte{0x2D, 0x01, 0x06, 0x00}
	start := time.Now()
	if err := f.prim.Send(ctx, pdu, link.SendOptions{NoReply: true}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Send took %v, a no-reply send must not wait for an answer", d)
	}

	waitFor(t, 2*time.Second, "the broadcast frame to reach the peer", func() bool {
		for _, fr := range f.peer.frames() {
			if fr.Kind == KindVariable && fr.Ctrl.Func() == FuncSendNoReply {
				return true
			}
		}
		return false
	})
	for _, fr := range f.peer.frames() {
		if fr.Kind != KindVariable || fr.Ctrl.Func() != FuncSendNoReply {
			continue
		}
		if fr.Ctrl.FCV() || fr.Ctrl.FCB() {
			t.Fatalf("send/no reply set FCB/FCV: %v", fr.Ctrl)
		}
		if !fr.Ctrl.Primary() {
			t.Fatalf("send/no reply cleared the primary bit: %v", fr.Ctrl)
		}
		if !bytes.Equal(fr.ASDU, pdu) {
			t.Fatalf("ASDU = % X, want % X", fr.ASDU, pdu)
		}
	}
}

// TestPrimaryStartFailsWithoutPeer checks that Start reports a timeout when
// nothing answers, rather than pretending the link came up.
func TestPrimaryStartFailsWithoutPeer(t *testing.T) {
	opt := testPrimaryOptions()
	opt.MaxRetries = 2
	f := newPrimaryFixture(t, opt, 1)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := f.prim.Start(ctx); !errors.Is(err, link.ErrTimeout) {
		t.Fatalf("Start error = %v, want link.ErrTimeout", err)
	}
	if got := f.prim.State(); got != link.StateDown {
		t.Fatalf("state = %v, want down", got)
	}
}

// TestPrimaryRejectsUnknownAddress guards the address plumbing.
func TestPrimaryRejectsUnknownAddress(t *testing.T) {
	opt := testPrimaryOptions()
	f := newPrimaryFixture(t, opt, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	if _, err := f.prim.Link(AddrBroadcast); !errors.Is(err, ErrAddrOutOfRange) {
		t.Fatalf("Link(broadcast) error = %v, want ErrAddrOutOfRange", err)
	}
	// A frame for an address above 255 can never be built.
	if err := f.prim.Send(ctx, []byte{1}, link.SendOptions{Addr: 256}); err == nil {
		t.Fatal("Send to address 256 reported success")
	}
	if err := f.prim.Send(ctx, nil, link.SendOptions{}); !errors.Is(err, ErrEmptyVariableFrame) {
		t.Fatalf("Send of an empty PDU = %v, want ErrEmptyVariableFrame", err)
	}
}
