package apci

import (
	"bytes"
	"runtime"
	"sync"
	"testing"

	"github.com/gythialy/go60870/capture"
	"github.com/gythialy/go60870/link"
)

// tap is a capture.Sink that keeps every record. The payload is copied because
// a sink's Entry aliases ring storage that is reused once Write returns.
type tap struct {
	mu      sync.Mutex
	entries []capture.Entry
}

func (c *tap) Write(e capture.Entry) error {
	e.PDU = append([]byte(nil), e.PDU...)
	c.mu.Lock()
	c.entries = append(c.entries, e)
	c.mu.Unlock()
	return nil
}

func (c *tap) Close() error { return nil }

// all returns the records in seq order.
func (c *tap) all() []capture.Entry {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]capture.Entry(nil), c.entries...)
}

// pdus returns the payloads recorded in one direction, in publish order.
func (c *tap) pdus(dir capture.Direction) [][]byte {
	var out [][]byte
	for _, e := range c.all() {
		if e.Dir == dir {
			out = append(out, e.PDU)
		}
	}
	return out
}

// TestRecorderTapsBothDirections proves the session records the wire octets of
// every frame it writes and reads, in order per direction, so a capture of a
// live link is evidence of exactly what crossed the transport.
func TestRecorderTapsBothDirections(t *testing.T) {
	before := runtime.NumGoroutine()
	sink := &tap{}
	rec, err := capture.NewRecorder(capture.Options{
		Metadata: capture.Metadata{Proto: "iec104", Profile: "IEC 60870-5-104", LinkAddr: 7},
	}, sink)
	if err != nil {
		t.Fatalf("recorder: %v", err)
	}

	opts := testOptions()
	opts.Recorder = rec
	c, _, p := newPipeSession(t, opts)
	startTransfer(t, c, p)

	if err := c.Send(t.Context(), interrogationASDU, link.SendOptions{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	p.next()
	p.send(IFrame(0, 0, interrogationASDU))
	if ev := waitEvent(t, c.Recv(), link.EventData); !bytes.Equal(ev.PDU, interrogationASDU) {
		t.Fatalf("delivered % x", ev.PDU)
	}

	_ = c.Close()
	p.close()
	// Close drains the ring, so every published record has reached the sink.
	if err := rec.Close(); err != nil {
		t.Fatalf("recorder close: %v", err)
	}
	checkGoroutines(t, before)

	// STARTDT act opens the session and one I frame carries the ASDU; the same
	// two frames come back the other way.
	iFrame := append([]byte{StartOctet, byte(CtrlLen + len(interrogationASDU)), 0x00, 0x00, 0x00, 0x00}, interrogationASDU...)
	wantOut := [][]byte{
		{StartOctet, CtrlLen, byte(StartDTAct), 0x00, 0x00, 0x00},
		iFrame,
	}
	wantIn := [][]byte{
		{StartOctet, CtrlLen, byte(StartDTCon), 0x00, 0x00, 0x00},
		iFrame,
	}
	if got := sink.pdus(capture.DirOut); !equalPDUs(got, wantOut) {
		t.Errorf("outbound records = % x, want % x", got, wantOut)
	}
	if got := sink.pdus(capture.DirIn); !equalPDUs(got, wantIn) {
		t.Errorf("inbound records = % x, want % x", got, wantIn)
	}
	for _, e := range sink.all() {
		if e.LinkAddr != 7 {
			t.Fatalf("record %d carries link address %d, want the metadata address 7", e.Seq, e.LinkAddr)
		}
	}
	if d, f := rec.Dropped(), rec.Failed(); d != 0 || f != 0 {
		t.Fatalf("recorder dropped %d and failed %d frames, want none", d, f)
	}
}

// TestNilRecorderIsInert checks that a session without a recorder is a working
// session: the tap is a nil check, never a call through a nil recorder.
func TestNilRecorderIsInert(t *testing.T) {
	before := runtime.NumGoroutine()
	opts := testOptions()
	if opts.Recorder != nil {
		t.Fatal("test options must not carry a recorder")
	}
	c, _, p := newPipeSession(t, opts)
	startTransfer(t, c, p)
	if err := c.Send(t.Context(), interrogationASDU, link.SendOptions{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	p.next()
	finish(t, c, p, before)
}

// equalPDUs compares two frame lists octet by octet.
func equalPDUs(got, want [][]byte) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if !bytes.Equal(got[i], want[i]) {
			return false
		}
	}
	return true
}
