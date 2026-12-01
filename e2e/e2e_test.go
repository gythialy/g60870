// Package e2e drives the whole stack the way an application does: a real
// socket for 104, a simulated serial line for 101, and the station layer on
// both ends. Nothing is mocked below the station API.
package e2e

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gythialy/go60870/apci"
	"github.com/gythialy/go60870/capture"
	"github.com/gythialy/go60870/ft12"
	"github.com/gythialy/go60870/iec"
	"github.com/gythialy/go60870/link"
	"github.com/gythialy/go60870/profile"
	"github.com/gythialy/go60870/station"
	"github.com/gythialy/go60870/transport/serial"
)

// syncBuffer is an io.Writer safe for the trace sink's goroutine.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Len()
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// recordingConn taps outbound protocol data units into a recorder. It is the
// smallest possible integration of the capture package with the link layer.
type recordingConn struct {
	link.Conn
	rec *capture.Recorder
}

func (c recordingConn) Send(ctx context.Context, pdu []byte, o link.SendOptions) error {
	c.rec.Record(capture.DirOut, pdu)
	return c.Conn.Send(ctx, pdu, o)
}

// recorder collects the ASDUs the master decodes, so a test can assert what
// actually crossed the wire.
type recorder struct {
	mu    sync.Mutex
	asdus []*iec.ASDU
}

func (r *recorder) onASDU(a *iec.ASDU) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asdus = append(r.asdus, a)
}

func (r *recorder) sawType(t iec.TypeID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range r.asdus {
		if a.Type == t {
			return true
		}
	}
	return false
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.asdus)
}

func Test104EndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	var trace syncBuffer
	rec, err := capture.NewRecorder(capture.Options{}, capture.NewTrace(&trace, capture.TraceOptions{}))
	if err != nil {
		t.Fatalf("recorder: %v", err)
	}
	defer func() { _ = rec.Close() }()

	ln, err := apci.Listen(ctx, "127.0.0.1:0", apci.Options{}, func(c *apci.Conn) {
		go serve104(ctx, recordingConn{Conn: c, rec: rec})
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	conn, err := apci.Dial(ctx, ln.Addr().String(), apci.Options{})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	in := &recorder{}
	m, err := station.NewMaster(recordingConn{Conn: conn, rec: rec}, station.MasterOptions{
		CA:       1,
		Fields:   profile.DL5104.Fields(),
		Protocol: station.Proto104,
		OnASDU:   in.onASDU,
	})
	if err != nil {
		t.Fatalf("master: %v", err)
	}
	defer func() { _ = m.Close() }()

	if err := m.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := m.Interrogate(ctx, station.QOIStation); err != nil {
		t.Fatalf("interrogation: %v", err)
	}
	if !in.sawType(iec.MSPNA1) {
		t.Fatalf("interrogation returned no single points, saw %d ASDUs", in.count())
	}

	cmd := &iec.SingleCommand{IOA: 6001, On: true}
	if err := m.Select(ctx, cmd); err != nil {
		t.Fatalf("select: %v", err)
	}
	if err := m.Execute(ctx, cmd); err != nil {
		t.Fatalf("execute: %v", err)
	}

	// The trace sink must see real traffic; it runs on its own goroutine, so
	// give it a bounded moment to drain.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && trace.Len() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	text := trace.String()
	if !strings.Contains(text, "C_IC_NA_1") && !strings.Contains(text, "M_SP_NA_1") {
		t.Fatalf("trace did not record the session:\n%s", text)
	}
}

func serve104(ctx context.Context, lc link.Conn) {
	defer func() { _ = lc.Close() }()

	o, err := station.NewOutstation(lc, station.OutstationOptions{
		CA:     1,
		Fields: profile.DL5104.Fields(),
	})
	if err != nil {
		return
	}
	s := o.Store()
	_ = s.Add(station.Point{IOA: 1, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 1, Val: true}, Group: 1})
	_ = s.Add(station.Point{IOA: 4001, Kind: station.KindNormalized, Value: &iec.Normalized{IOA: 4001, Val: 1234}, Group: 9})
	_ = s.Add(station.Point{IOA: 6001, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 6001}, Group: 1})

	if err := o.Start(ctx); err != nil {
		return
	}
	<-ctx.Done()
	_ = o.Close()
}

func Test101EndToEndOverPTY(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	pair := serial.Sim()
	if !pair.PTY {
		t.Skipf("pseudo-terminal unavailable: %v", pair.FallbackErr)
	}
	p := profile.DL5101
	opts := ft12.Options{Baud: 9600, Mode: ft12.ModeUnbalanced}

	primary, err := ft12.NewPrimary(ft12.NewBus(pair.A, opts), 1)
	if err != nil {
		t.Fatalf("primary: %v", err)
	}
	secondary, err := ft12.NewSecondary(ft12.NewBus(pair.B, opts), 1)
	if err != nil {
		t.Fatalf("secondary: %v", err)
	}

	o, err := station.NewOutstation(secondary, station.OutstationOptions{
		CA:       1,
		Fields:   p.Fields(),
		LinkAddr: 1,
	})
	if err != nil {
		t.Fatalf("outstation: %v", err)
	}
	s := o.Store()
	_ = s.Add(station.Point{IOA: 1, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 1, Val: true}, Group: 1})
	_ = s.Add(station.Point{IOA: 300, Kind: station.KindNormalized, Value: &iec.Normalized{IOA: 300, Val: 4321}, Group: 9})
	_ = s.Add(station.Point{IOA: 600, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 600}, Group: 1})
	go func() { _ = o.Start(ctx) }()
	defer func() { _ = o.Close() }()

	in := &recorder{}
	m, err := station.NewMaster(primary, station.MasterOptions{
		CA:       1,
		Fields:   p.Fields(),
		Protocol: station.Proto101,
		OnASDU:   in.onASDU,
	})
	if err != nil {
		t.Fatalf("master: %v", err)
	}
	defer func() { _ = m.Close() }()

	if err := m.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := m.Interrogate(ctx, station.QOIStation); err != nil {
		t.Fatalf("interrogation: %v", err)
	}
	if in.count() == 0 {
		t.Fatal("no ASDU came back over the simulated line")
	}

	cmd := &iec.SingleCommand{IOA: 600, On: true}
	if err := m.Select(ctx, cmd); err != nil {
		t.Fatalf("select: %v", err)
	}
	if err := m.Execute(ctx, cmd); err != nil {
		t.Fatalf("execute: %v", err)
	}

	_ = primary.Close()
	_ = secondary.Close()
}
