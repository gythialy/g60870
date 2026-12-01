package apci

import (
	"context"
	"net"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/gythialy/go60870/link"
)

// testOptions returns options with short, fake-clock-friendly timers.
func testOptions() Options {
	return Options{
		K:      2,
		W:      2,
		T1:     15 * time.Second,
		T2:     10 * time.Second,
		T3:     20 * time.Second,
		Strict: true,
	}
}

// newPipeSession wires a Conn to a scripted peer over net.Pipe and a fake clock.
func newPipeSession(t *testing.T, opts Options) (*Conn, *fakeClock, *peer) {
	t.Helper()
	clk := newFakeClock()
	opts.Clock = clk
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
	return c, clk, p
}

// startTransfer runs Start and answers STARTDT act from the peer.
func startTransfer(t *testing.T, c *Conn, p *peer) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- c.Start(context.Background()) }()
	f := p.next()
	if f.Format != FormatU || f.U != StartDTAct {
		t.Fatalf("want STARTDT act, got %v", f)
	}
	p.send(UFrame(StartDTCon))
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("start: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return after STARTDT con")
	}
}

// waitEvent reads events until one of kind arrives, skipping the rest.
func waitEvent(t *testing.T, ch <-chan link.Event, kind link.EventKind) link.Event {
	t.Helper()
	guard := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("event channel closed while waiting for kind %d", kind)
			}
			if ev.Kind == kind {
				return ev
			}
		case <-guard:
			t.Fatalf("timed out waiting for event kind %d", kind)
		}
	}
}

// checkGoroutines asserts that the package left no goroutine behind. A short
// retry loop absorbs the scheduling delay between Close and the goroutines
// leaving; it never makes a failing assertion pass.
func checkGoroutines(t *testing.T, before int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		n := runtime.NumGoroutine()
		if n <= before {
			return
		}
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<16)
			t.Fatalf("goroutines leaked: %d, started with %d\n%s", n, before, buf[:runtime.Stack(buf, true)])
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// peer is a scripted far end: it records every frame the session writes and
// sends whatever the test asks for.
type peer struct {
	t      *testing.T
	c      net.Conn
	frames chan Frame
	errs   chan error
	closed chan struct{}
	once   sync.Once
}

// newPeer starts reading frames from c.
func newPeer(t *testing.T, c net.Conn) *peer {
	p := &peer{
		t:      t,
		c:      c,
		frames: make(chan Frame, 16),
		errs:   make(chan error, 1),
		closed: make(chan struct{}),
	}
	go p.read()
	return p
}

// read decodes frames until the transport fails.
func (p *peer) read() {
	r := NewReader(p.c)
	for {
		f, err := r.Read()
		if err != nil {
			select {
			case p.errs <- err:
			default:
			}
			return
		}
		f.ASDU = append([]byte(nil), f.ASDU...)
		select {
		case p.frames <- f:
		case <-p.closed:
			return
		}
	}
}

// send writes one frame, failing the test on a transport error.
func (p *peer) send(f Frame) {
	p.t.Helper()
	b, err := f.Encode()
	if err != nil {
		p.t.Fatalf("encode %v: %v", f, err)
	}
	_ = p.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := p.c.Write(b); err != nil {
		p.t.Fatalf("peer write %v: %v", f, err)
	}
}

// sendRaw writes arbitrary bytes, which the session must resynchronise over.
func (p *peer) sendRaw(b []byte) {
	p.t.Helper()
	_ = p.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := p.c.Write(b); err != nil {
		p.t.Fatalf("peer raw write: %v", err)
	}
}

// next waits for the next frame the session wrote.
func (p *peer) next() Frame {
	p.t.Helper()
	select {
	case f := <-p.frames:
		return f
	case err := <-p.errs:
		p.t.Fatalf("peer read failed: %v", err)
	case <-time.After(5 * time.Second):
		p.t.Fatal("timed out waiting for a frame")
	}
	return Frame{}
}

// silent asserts that the session wrote nothing within a short guard interval.
// It is only used for negative assertions, which have no other observable.
func (p *peer) silent() {
	p.t.Helper()
	select {
	case f := <-p.frames:
		p.t.Fatalf("unexpected frame %v", f)
	case err := <-p.errs:
		p.t.Fatalf("peer read failed: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
}

// close shuts the far end down.
func (p *peer) close() {
	p.once.Do(func() {
		close(p.closed)
		_ = p.c.Close()
	})
}
