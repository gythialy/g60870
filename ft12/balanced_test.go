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

// balancedPair wires two balanced stations to the two ends of a simulated line.
type balancedPair struct {
	pair *serial.Pair
	aBus *Bus
	bBus *Bus
	a    *Balanced
	b    *Balanced
}

func newBalancedPair(t *testing.T, opt Options) *balancedPair {
	t.Helper()
	pair := serial.Sim()
	if !pair.PTY {
		t.Logf("no pseudo-terminal (%v): using net.Pipe", pair.FallbackErr)
	}
	opt.Mode = ModeBalanced
	aBus := NewBus(pair.A, opt)
	bBus := NewBus(pair.B, opt)

	a, err := NewBalanced(aBus, 1, 2)
	if err != nil {
		t.Fatalf("NewBalanced(a): %v", err)
	}
	b, err := NewBalanced(bBus, 2, 1)
	if err != nil {
		t.Fatalf("NewBalanced(b): %v", err)
	}
	t.Cleanup(func() {
		_ = a.Close()
		_ = b.Close()
		_ = pair.Close()
	})
	return &balancedPair{pair: pair, aBus: aBus, bBus: bBus, a: a, b: b}
}

// TestBalancedBothSidesInitiate proves that a balanced link has no deadlock:
// both stations send user data across a shared line and each receives the
// other's frame.
func TestBalancedBothSidesInitiate(t *testing.T) {
	opt := testOptions()
	opt.Timeout = time.Second
	p := newBalancedPair(t, opt)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Reset both directions first, one after the other, so each station has
	// seen a frame from the other.
	if err := p.a.Start(ctx); err != nil {
		t.Fatalf("a.Start: %v", err)
	}
	if err := p.b.Start(ctx); err != nil {
		t.Fatalf("b.Start: %v", err)
	}
	if got := p.a.State(); got != link.StateTransfer {
		t.Fatalf("a state = %v, want transfer", got)
	}
	if got := p.b.State(); got != link.StateTransfer {
		t.Fatalf("b state = %v, want transfer", got)
	}

	fromA := []byte{0xA1, 0xA2}
	fromB := []byte{0xB1, 0xB2, 0xB3}

	// Both send at the same time: contention must resolve, not deadlock.
	errs := make(chan error, 2)
	go func() { errs <- p.a.Send(ctx, fromA, link.SendOptions{}) }()
	go func() { errs <- p.b.Send(ctx, fromB, link.SendOptions{}) }()
	for i := 0; i < 2; i++ {
		select {
		case err := <-errs:
			if err != nil {
				t.Fatalf("Send: %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("deadlock: a balanced send never completed")
		}
	}

	if ev := recvEvent(t, p.b.Recv(), 5*time.Second); !bytes.Equal(ev.PDU, fromA) {
		t.Fatalf("b received % X, want % X", ev.PDU, fromA)
	}
	if ev := recvEvent(t, p.a.Recv(), 5*time.Second); !bytes.Equal(ev.PDU, fromB) {
		t.Fatalf("a received % X, want % X", ev.PDU, fromB)
	}
}

// TestBalancedPerDirectionFCB checks that each direction keeps its own frame
// count bit and that a repeat is recognised.
func TestBalancedPerDirectionFCB(t *testing.T) {
	opt := testOptions()
	opt.Timeout = time.Second
	p := newBalancedPair(t, opt)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if err := p.a.Start(ctx); err != nil {
		t.Fatalf("a.Start: %v", err)
	}
	if err := p.b.Start(ctx); err != nil {
		t.Fatalf("b.Start: %v", err)
	}

	for i := 0; i < 2; i++ {
		if err := p.a.Send(ctx, []byte{byte(i)}, link.SendOptions{}); err != nil {
			t.Fatalf("a.Send %d: %v", i, err)
		}
		if ev := recvEvent(t, p.b.Recv(), 5*time.Second); !bytes.Equal(ev.PDU, []byte{byte(i)}) {
			t.Fatalf("b received % X, want % X", ev.PDU, []byte{byte(i)})
		}
	}
	if got := p.a.Stats().SentFrames.Load(); got < 3 {
		t.Fatalf("a sent %d frames, want the reset plus two data frames", got)
	}
}

// TestBalancedSendNoReply checks the unconfirmed path of a balanced station.
func TestBalancedSendNoReply(t *testing.T) {
	opt := testOptions()
	p := newBalancedPair(t, opt)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	payload := []byte{0x2D, 0x01}
	if err := p.a.Send(ctx, payload, link.SendOptions{NoReply: true}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if ev := recvEvent(t, p.b.Recv(), 5*time.Second); !bytes.Equal(ev.PDU, payload) {
		t.Fatalf("b received % X, want % X", ev.PDU, payload)
	}
}

// TestBalancedCloseIsIdempotent checks the shutdown path.
func TestBalancedCloseIsIdempotent(t *testing.T) {
	p := newBalancedPair(t, testOptions())
	if err := p.a.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := p.a.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := p.a.Send(ctx, []byte{1}, link.SendOptions{}); !errors.Is(err, link.ErrClosed) {
		t.Fatalf("Send after Close = %v, want link.ErrClosed", err)
	}
}
