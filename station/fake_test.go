package station

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/gythialy/g60870/iec"
	"github.com/gythialy/g60870/link"
)

// testTimeout bounds every wait in the station tests.
const testTimeout = 2 * time.Second

// fakeConn is an in-process link.Conn: it records what the station sends and
// hands out whatever the test pushes into Recv.
type fakeConn struct {
	mu         sync.Mutex
	startErr   error
	closed     bool
	passiveSet bool
	state      link.State
	stats      link.Stats
	sent       [][]byte
	opts       []link.SendOptions
	sentCh     chan []byte
	recv       chan link.Event
}

// SetPassive records that the station declared itself the controlled side.
func (f *fakeConn) SetPassive() {
	f.mu.Lock()
	f.passiveSet = true
	f.mu.Unlock()
}

// passive reports whether SetPassive was called.
func (f *fakeConn) passive() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.passiveSet
}

// passiveConn is a fakeConn whose Start leaves the link up but not
// transferring, the way a passive 104 link does.
type passiveConn struct{ *fakeConn }

func newPassiveConn() *passiveConn {
	f := newFakeConn()
	f.state = link.StateLinkUp
	return &passiveConn{fakeConn: f}
}

func (p *passiveConn) Start(context.Context) error { return nil }

// setState moves the fake link the way a real one does: the state changes
// before the event is published.
func (f *fakeConn) setState(s link.State) {
	f.mu.Lock()
	f.state = s
	f.mu.Unlock()
}

func newFakeConn() *fakeConn {
	return &fakeConn{
		state:  link.StateDown,
		sentCh: make(chan []byte, 1024),
		recv:   make(chan link.Event, 1024),
	}
}

func (f *fakeConn) Start(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return f.startErr
	}
	f.state = link.StateTransfer
	return nil
}

func (f *fakeConn) Send(ctx context.Context, pdu []byte, opts link.SendOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return link.ErrClosed
	}
	f.sent = append(f.sent, append([]byte(nil), pdu...))
	f.opts = append(f.opts, opts)
	f.mu.Unlock()
	select {
	case f.sentCh <- append([]byte(nil), pdu...):
	default:
	}
	return nil
}

func (f *fakeConn) Recv() <-chan link.Event { return f.recv }

func (f *fakeConn) State() link.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *fakeConn) Stats() *link.Stats { return &f.stats }

func (f *fakeConn) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	f.state = link.StateDown
	return nil
}

// push delivers one ASDU to the station under test.
func (f *fakeConn) push(t *testing.T, fl iec.FieldLengths, a *iec.ASDU) {
	t.Helper()
	pdu, err := a.Encode(fl)
	if err != nil {
		t.Fatalf("encode inbound: %v", err)
	}
	f.recv <- link.Event{Kind: link.EventData, PDU: pdu}
}

// next waits for the next sent frame and decodes it.
func (f *fakeConn) next(t *testing.T, fl iec.FieldLengths) *iec.ASDU {
	t.Helper()
	select {
	case pdu := <-f.sentCh:
		a, err := iec.Decode(pdu, fl)
		if err != nil {
			t.Fatalf("decode sent frame: %v", err)
		}
		return a
	case <-time.After(testTimeout):
		t.Fatal("timed out waiting for a sent frame")
		return nil
	}
}

// expectQuiet asserts that nothing is sent within a short window.
func (f *fakeConn) expectQuiet(t *testing.T) {
	t.Helper()
	select {
	case pdu := <-f.sentCh:
		t.Fatalf("unexpected frame sent: % x", pdu)
	case <-time.After(100 * time.Millisecond):
	}
}

// sentCount reports how many frames were written.
func (f *fakeConn) sentCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

// waitSent blocks until at least n frames have been written. It is the safe way
// to wait when a responder goroutine is consuming sentCh.
func (f *fakeConn) waitSent(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for time.Now().Before(deadline) {
		if f.sentCount() >= n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("only %d of %d frames were written", f.sentCount(), n)
}

// isClosed reports whether the station closed the link.
func (f *fakeConn) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

// decoded returns every recorded frame in send order.
func (f *fakeConn) decoded(t *testing.T, fl iec.FieldLengths) []*iec.ASDU {
	t.Helper()
	f.mu.Lock()
	pdus := make([][]byte, len(f.sent))
	copy(pdus, f.sent)
	f.mu.Unlock()
	out := make([]*iec.ASDU, 0, len(pdus))
	for _, pdu := range pdus {
		a, err := iec.Decode(pdu, fl)
		if err != nil {
			t.Fatalf("decode recorded frame: %v", err)
		}
		out = append(out, a)
	}
	return out
}

// sentClass reports the 101 class of the i-th sent frame.
func (f *fakeConn) sentClass(i int) link.Class {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.opts) {
		return 0
	}
	return f.opts[i].Class
}

// responder answers every frame the station sends, in its own goroutine, until
// stop is closed.
func (f *fakeConn) responder(t *testing.T, fl iec.FieldLengths, stop <-chan struct{},
	reply func(*iec.ASDU) []*iec.ASDU) {

	t.Helper()
	go func() {
		for {
			select {
			case <-stop:
				return
			case pdu := <-f.sentCh:
				a, err := iec.Decode(pdu, fl)
				if err != nil {
					continue
				}
				for _, out := range reply(a) {
					b, err := out.Encode(fl)
					if err != nil {
						continue
					}
					select {
					case f.recv <- link.Event{Kind: link.EventData, PDU: b}:
					case <-stop:
						return
					}
				}
			}
		}
	}()
}

// fields is the 104 header width used by the tests.
func fields() iec.FieldLengths { return iec.IEC104Fields() }

// mustEncode encodes an ASDU or fails the test.
func mustEncode(t *testing.T, fl iec.FieldLengths, a *iec.ASDU) []byte {
	t.Helper()
	b, err := a.Encode(fl)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return b
}

// roundTrip encodes and decodes an ASDU so a test asserts the wire form.
func roundTrip(t *testing.T, fl iec.FieldLengths, a *iec.ASDU) *iec.ASDU {
	t.Helper()
	got, err := iec.Decode(mustEncode(t, fl, a), fl)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return got
}

// interrogation builds a C_IC_NA_1 activation request.
func interrogation(ca uint16, qoi uint8) *iec.ASDU {
	return &iec.ASDU{
		Type:    iec.CICNA1,
		Cause:   iec.Cause{Reason: iec.COTActivation},
		CA:      ca,
		Objects: []iec.Object{&iec.Interrogation{IOA: 0, QOI: qoi}},
	}
}

// singleCommand builds a C_SC_NA_1 request with the wanted select qualifier.
func singleCommand(ca uint16, ioa uint32, on, sel bool) *iec.ASDU {
	return &iec.ASDU{
		Type:    iec.CSCNA1,
		Cause:   iec.Cause{Reason: iec.COTActivation},
		CA:      ca,
		Objects: []iec.Object{&iec.SingleCommand{IOA: ioa, On: on, Qual: iec.CommandQualifier{Select: sel}}},
	}
}

// pushAfterRequest delivers frames only after the station has sent a request, so
// a scripted responder cannot outrun the waiter that request registers. Pushing
// first is how a test loses a frame on a slower machine: the master's dispatcher
// offers it to a waiter list that is still empty.
func pushAfterRequest(conn *fakeConn, fl iec.FieldLengths, frames ...*iec.ASDU) {
	waitSent(conn)
	for _, a := range frames {
		pushNoT(conn, fl, a)
	}
}
