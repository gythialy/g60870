package capture

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gythialy/go60870/iec"
)

// singlePointASDU is three spontaneous single points at IOA 5, 6 and 7.
func singlePointASDU() *iec.ASDU {
	return &iec.ASDU{
		Type:  iec.MSPNA1,
		Cause: iec.Cause{Reason: iec.COTSpontaneous},
		CA:    10,
		Objects: []iec.Object{
			&iec.SinglePoint{IOA: 5, Val: true},
			&iec.SinglePoint{IOA: 6},
			&iec.SinglePoint{IOA: 7},
		},
	}
}

// apdu104 wraps an ASDU in an IEC 104 I-format APDU with the given sent
// sequence number.
func apdu104(t *testing.T, a *iec.ASDU, ns uint16) []byte {
	t.Helper()
	raw, err := a.Encode(iec.IEC104Fields())
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	pdu := []byte{0x68, byte(4 + len(raw)), byte(ns << 1), byte(ns >> 7), 0x00, 0x00}
	return append(pdu, raw...)
}

// frame101 wraps an ASDU in an FT1.2 variable frame with a one-octet link
// address, as the CSG 101 profile uses.
func frame101(t *testing.T, a *iec.ASDU) []byte {
	t.Helper()
	raw, err := a.Encode(iec.DL5101Fields())
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	length := byte(2 + len(raw)) // control + address + ASDU
	pdu := []byte{0x68, length, length, 0x68, 0x08, 0x01}
	pdu = append(pdu, raw...)
	return append(pdu, 0x00, 0x16) // checksum, end
}

// renderTrace runs one record through a Trace and returns the line.
func renderTrace(t *testing.T, md Metadata, e Entry) string {
	t.Helper()
	var buf bytes.Buffer
	tr := NewTrace(&buf, TraceOptions{})
	if err := tr.Start(md); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := tr.Write(e); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := tr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return buf.String()
}

func TestTraceDecodedASDU(t *testing.T) {
	pdu := apdu104(t, singlePointASDU(), 1)
	line := renderTrace(t, testMetadata(), Entry{
		Seq: 42, Time: testBase, Dir: DirIn, LinkAddr: 1, PDU: pdu,
	})

	for _, want := range []string{
		"2024-05-01T12:00:00.000000Z",      // timestamp, UTC
		"in ",                              //
		"#42",                              //
		"link=1",                           //
		"I(ns=1,nr=0)",                     // APCI header
		"M_SP_NA_1",                        // type id name
		"cot=COT(3)",                       // cause of transmission
		"ca=10",                            //
		"ioa=[5 6 7]",                      // information object addresses
		string(appendHex(nil, pdu[:4], 0)), // raw hex of the APCI header
		string(appendHex(nil, pdu[6:], 0)), // raw hex of the ASDU
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("trace line %q does not contain %q", line, want)
		}
	}
	if strings.Contains(line, "undecodable") {
		t.Fatalf("trace line %q reports a decodable ASDU as undecodable", line)
	}
}

func TestTraceUndecodablePDU(t *testing.T) {
	// Type 45 is a command type, which may carry exactly one object; declaring
	// three makes the ASDU invalid, and the raw octets are all a reader gets.
	pdu := []byte{0x2d, 0x03, 0xff}
	line := renderTrace(t, testMetadata(), Entry{
		Seq: 7, Time: testBase, Dir: DirOut, LinkAddr: 4, PDU: pdu,
	})
	if !strings.Contains(line, "out") || !strings.Contains(line, "#7") {
		t.Fatalf("trace line %q lost the direction or the sequence", line)
	}
	if !strings.Contains(line, "undecodable(3 octets)") {
		t.Fatalf("trace line %q does not report the frame as undecodable", line)
	}
	if !strings.Contains(line, "2d 03 ff") {
		t.Fatalf("trace line %q does not print the raw octets", line)
	}
}

func TestTraceAPCIControlFrames(t *testing.T) {
	md := testMetadata()
	for _, tc := range []struct {
		name string
		pdu  []byte
		want string
	}{
		{"startdt act", []byte{0x68, 0x04, 0x07, 0x00, 0x00, 0x00}, "STARTDT act"},
		{"startdt con", []byte{0x68, 0x04, 0x0b, 0x00, 0x00, 0x00}, "STARTDT con"},
		{"testfr act", []byte{0x68, 0x04, 0x43, 0x00, 0x00, 0x00}, "TESTFR act"},
		{"s-format", []byte{0x68, 0x04, 0x01, 0x00, 0x04, 0x00}, "S(nr=2)"},
		{"unknown u", []byte{0x68, 0x04, 0xff, 0x00, 0x00, 0x00}, "U(0xff)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line := renderTrace(t, md, Entry{Seq: 1, Time: testBase, Dir: DirIn, PDU: tc.pdu})
			if !strings.Contains(line, tc.want) {
				t.Fatalf("trace line %q does not contain %q", line, tc.want)
			}
		})
	}
}

// TestTraceFT12Frame covers the IEC 101 framing path, where the ASDU sits after
// the control field and the link address.
func TestTraceFT12Frame(t *testing.T) {
	md := testMetadata()
	md.Proto = "iec101"
	md.Fields = iec.DL5101Fields()
	md.LinkAddrLen = 1

	line := renderTrace(t, md, Entry{Seq: 3, Time: testBase, Dir: DirIn, PDU: frame101(t, singlePointASDU())})
	for _, want := range []string{"M_SP_NA_1", "ioa=[5 6 7]", "ca=10"} {
		if !strings.Contains(line, want) {
			t.Fatalf("trace line %q does not contain %q", line, want)
		}
	}
}

// TestTraceWithoutMetadata covers standalone use: no recorder, so the field
// widths come from the options or the 104 default.
func TestTraceWithoutMetadata(t *testing.T) {
	pdu := apdu104(t, singlePointASDU(), 1)
	for _, tc := range []struct {
		name string
		opts TraceOptions
	}{
		{"default fields", TraceOptions{}},
		{"configured fields", TraceOptions{Fields: iec.IEC104Fields()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			tr := NewTrace(&buf, tc.opts)
			if err := tr.Write(Entry{Seq: 1, Time: testBase, Dir: DirIn, PDU: pdu}); err != nil {
				t.Fatalf("Write: %v", err)
			}
			if !strings.Contains(buf.String(), "ioa=[5 6 7]") {
				t.Fatalf("trace line %q did not decode the ASDU", buf.String())
			}
		})
	}
}

func TestTraceFlagsAndHexLimit(t *testing.T) {
	var buf bytes.Buffer
	tr := NewTrace(&buf, TraceOptions{HexLimit: 4})
	if err := tr.Start(testMetadata()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := tr.Write(Entry{
		Seq: 1, Time: testBase, Dir: DirIn, Flags: FlagTruncated,
		PDU: []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06},
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	line := buf.String()
	if !strings.Contains(line, "!truncated") {
		t.Fatalf("trace line %q does not flag the truncation", line)
	}
	if !strings.Contains(line, "01 02 03 04 ..") {
		t.Fatalf("trace line %q does not honour the hex limit", line)
	}
}

// TestTraceSlowWriterOnlyDrops is the F11.1 acceptance case: a writer that
// blocks costs dropped lines, never producer latency.
func TestTraceSlowWriterOnlyDrops(t *testing.T) {
	const capacity, total = 16, 5000
	w := &blockingWriter{release: make(chan struct{})}
	var released sync.Once
	unblock := func() { released.Do(func() { close(w.release) }) }
	defer unblock()

	rec, err := NewRecorder(Options{Capacity: capacity, Metadata: testMetadata()}, NewTrace(w, TraceOptions{}))
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}

	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for range total {
			rec.Record(DirIn, apdu104(t, singlePointASDU(), 1))
		}
	}()
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("a blocked trace writer stalled the producer")
	}

	if got := rec.Dropped(); got != total-capacity {
		t.Fatalf("dropped = %d, want %d", got, total-capacity)
	}
	if got := rec.Failed(); got != 0 {
		t.Fatalf("failed = %d, want 0: a slow writer drops, it does not fail", got)
	}

	unblock()
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if w.lines() == 0 {
		t.Fatal("the writer was released but printed nothing")
	}
}

// blockingWriter stalls on its first write until it is released.
type blockingWriter struct {
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	buf     bytes.Buffer
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { <-w.release })
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *blockingWriter) lines() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return bytes.Count(w.buf.Bytes(), []byte("\n"))
}
