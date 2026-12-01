package ft12

import (
	"bytes"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/gythialy/g60870/capture"
	"github.com/gythialy/g60870/transport/serial"
)

// lineTap is a capture.Sink that keeps every record. The name avoids the test
// recorder that taps the line itself, and the payload is copied because a sink's
// Entry aliases ring storage that is reused once Write returns.
type lineTap struct {
	mu      sync.Mutex
	entries []capture.Entry
}

func (c *lineTap) Write(e capture.Entry) error {
	e.PDU = append([]byte(nil), e.PDU...)
	c.mu.Lock()
	c.entries = append(c.entries, e)
	c.mu.Unlock()
	return nil
}

func (c *lineTap) Close() error { return nil }

// all returns the records in seq order.
func (c *lineTap) all() []capture.Entry {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]capture.Entry(nil), c.entries...)
}

// TestBusRecordsBothDirectionsWithLinkAddr proves the bus taps the wire: an
// outbound frame is recorded before it is written, an inbound one after it was
// read, both with the octets that crossed the line, and the link address of each
// frame is populated so one bus recording can be split per station.
func TestBusRecordsBothDirectionsWithLinkAddr(t *testing.T) {
	pair := serial.SimPipe()
	defer func() { _ = pair.Close() }()

	sink := &lineTap{}
	rec, err := capture.NewRecorder(capture.Options{
		Metadata: capture.Metadata{Proto: "iec101", Profile: "DL/T 634.5101 (CSG)", LinkAddrLen: 1},
	}, sink)
	if err != nil {
		t.Fatalf("recorder: %v", err)
	}

	opt := testOptions()
	opt.Recorder = rec
	bus := NewBus(pair.A, opt)
	defer func() { _ = bus.Close() }()

	out := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, true, true), Addr: 7, ASDU: []byte{0x64, 0x01}}
	in := Frame{Kind: KindVariable, Ctrl: SecondaryCtrl(FuncData, false, false), Addr: 7, ASDU: []byte{0x01, 0x00}}

	// net.Pipe is unbuffered, so the far end drains the outbound frame and
	// answers it.
	peer := make(chan struct{})
	go func() {
		defer close(peer)
		if _, err := ReadFrame(pair.B); err != nil {
			return
		}
		if raw, err := in.Encode(); err == nil {
			_, _ = pair.B.Write(raw)
		}
	}()

	if err := bus.WriteFrame(out); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case got := <-bus.Recv():
		if got.Kind != in.Kind || got.Addr != in.Addr || !bytes.Equal(got.ASDU, in.ASDU) {
			t.Fatalf("received %+v, want %+v", got, in)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the answer never arrived")
	}
	<-peer

	// Close drains the ring, so every published record has reached the sink.
	if err := rec.Close(); err != nil {
		t.Fatalf("recorder close: %v", err)
	}

	wantOut, err := out.Encode()
	if err != nil {
		t.Fatalf("encode outbound: %v", err)
	}
	wantIn, err := in.Encode()
	if err != nil {
		t.Fatalf("encode inbound: %v", err)
	}
	got := map[capture.Direction][]capture.Entry{}
	for _, e := range sink.all() {
		got[e.Dir] = append(got[e.Dir], e)
	}
	for _, c := range []struct {
		dir  capture.Direction
		want []byte
	}{{capture.DirOut, wantOut}, {capture.DirIn, wantIn}} {
		es := got[c.dir]
		if len(es) != 1 {
			t.Fatalf("%s records = %d, want exactly the one frame the test moved", c.dir, len(es))
		}
		if !bytes.Equal(es[0].PDU, c.want) {
			t.Errorf("%s record = % x, want % x", c.dir, es[0].PDU, c.want)
		}
		if es[0].LinkAddr != 7 {
			t.Errorf("%s record carries link address %d, want 7", c.dir, es[0].LinkAddr)
		}
	}
	if d, f := rec.Dropped(), rec.Failed(); d != 0 || f != 0 {
		t.Fatalf("recorder dropped %d and failed %d frames, want none", d, f)
	}
}

// discardRW accepts everything written and reports an empty line on read.
type discardRW struct{}

func (discardRW) Write(p []byte) (int, error) { return len(p), nil }
func (discardRW) Read([]byte) (int, error)    { return 0, io.EOF }

// TestBusRecordsRawWrites covers the responding-station path: a secondary
// repeats pre-encoded octets through WriteRaw, and those must be recorded with
// the address read out of the fixed frame.
func TestBusRecordsRawWrites(t *testing.T) {
	sink := &lineTap{}
	rec, err := capture.NewRecorder(capture.Options{}, sink)
	if err != nil {
		t.Fatalf("recorder: %v", err)
	}
	opt := testOptions()
	opt.Recorder = rec
	bus := NewBus(discardRW{}, opt)
	defer func() { _ = bus.Close() }()

	raw, err := Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncAck, false, false), Addr: 5}.Encode()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if err := bus.WriteRaw(raw); err != nil {
		t.Fatalf("WriteRaw: %v", err)
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("recorder close: %v", err)
	}

	entries := sink.all()
	if len(entries) != 1 {
		t.Fatalf("records = %d, want the one frame the test wrote", len(entries))
	}
	if entries[0].Dir != capture.DirOut || !bytes.Equal(entries[0].PDU, raw) {
		t.Errorf("record = %s % x, want out % x", entries[0].Dir, entries[0].PDU, raw)
	}
	if entries[0].LinkAddr != 5 {
		t.Errorf("record carries link address %d, want 5", entries[0].LinkAddr)
	}
}

// TestRecordAddrReadsTheFrameLayout pins the address helper the recorder uses to
// the three frame formats, including the addressless single octet.
func TestRecordAddrReadsTheFrameLayout(t *testing.T) {
	cases := []struct {
		name string
		f    Frame
		want uint16
	}{
		{"single", Frame{Kind: KindSingle}, 0},
		{"fixed", Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncResetLink, false, false), Addr: 3}, 3},
		{"variable", Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendNoReply, false, false), Addr: 9, ASDU: []byte{0xAA}}, 9},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw, err := c.f.Encode()
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			if got := recordAddr(raw, 1); got != c.want {
				t.Fatalf("recordAddr(% x) = %d, want %d", raw, got, c.want)
			}
		})
	}
}
