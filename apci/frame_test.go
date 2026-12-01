package apci

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestUFrameVectors(t *testing.T) {
	cases := []struct {
		u    UFunc
		want []byte
	}{
		{StartDTAct, []byte{0x68, 0x04, 0x07, 0x00, 0x00, 0x00}},
		{StartDTCon, []byte{0x68, 0x04, 0x0B, 0x00, 0x00, 0x00}},
		{StopDTAct, []byte{0x68, 0x04, 0x13, 0x00, 0x00, 0x00}},
		{StopDTCon, []byte{0x68, 0x04, 0x23, 0x00, 0x00, 0x00}},
		{TestFRAct, []byte{0x68, 0x04, 0x43, 0x00, 0x00, 0x00}},
		{TestFRCon, []byte{0x68, 0x04, 0x83, 0x00, 0x00, 0x00}},
	}
	for _, tc := range cases {
		got, err := UFrame(tc.u).Encode()
		if err != nil {
			t.Fatalf("%v: encode: %v", tc.u, err)
		}
		if !bytes.Equal(got, tc.want) {
			t.Fatalf("%v: got % x, want % x", tc.u, got, tc.want)
		}
		f, n, err := Parse(tc.want)
		if err != nil {
			t.Fatalf("%v: parse: %v", tc.u, err)
		}
		if n != len(tc.want) {
			t.Fatalf("%v: consumed %d, want %d", tc.u, n, len(tc.want))
		}
		if f.Format != FormatU || f.U != tc.u {
			t.Fatalf("%v: parsed %v", tc.u, f)
		}
	}
}

func TestSFrameVector(t *testing.T) {
	cases := []struct {
		nr   uint16
		want []byte
	}{
		{0, []byte{0x68, 0x04, 0x01, 0x00, 0x00, 0x00}},
		{5, []byte{0x68, 0x04, 0x01, 0x00, 0x0A, 0x00}},
		{32767, []byte{0x68, 0x04, 0x01, 0x00, 0xFE, 0xFF}},
	}
	for _, tc := range cases {
		got, err := SFrame(tc.nr).Encode()
		if err != nil {
			t.Fatalf("nr=%d: encode: %v", tc.nr, err)
		}
		if !bytes.Equal(got, tc.want) {
			t.Fatalf("nr=%d: got % x, want % x", tc.nr, got, tc.want)
		}
		f, _, err := Parse(tc.want)
		if err != nil {
			t.Fatalf("nr=%d: parse: %v", tc.nr, err)
		}
		if f.Format != FormatS || f.Recv != tc.nr {
			t.Fatalf("nr=%d: parsed %v", tc.nr, f)
		}
	}
}

func TestIFrameVector(t *testing.T) {
	asdu := []byte{0x64, 0x01, 0x06, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x14}
	got, err := IFrame(1, 2, asdu).Encode()
	if err != nil {
		t.Fatal(err)
	}
	want := append([]byte{0x68, 0x0E, 0x02, 0x00, 0x04, 0x00}, asdu...)
	if !bytes.Equal(got, want) {
		t.Fatalf("got % x, want % x", got, want)
	}

	f, n, err := Parse(want)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(want) || f.Format != FormatI || f.Send != 1 || f.Recv != 2 {
		t.Fatalf("parsed %v after %d bytes", f, n)
	}
	if !bytes.Equal(f.ASDU, asdu) {
		t.Fatalf("asdu % x, want % x", f.ASDU, asdu)
	}
}

func TestIFrameSequenceRoundTrip(t *testing.T) {
	for _, ns := range []uint16{0, 1, 255, 256, 32766, 32767} {
		for _, nr := range []uint16{0, 1, 255, 256, 32766, 32767} {
			b, err := IFrame(ns, nr, nil).Encode()
			if err != nil {
				t.Fatalf("ns=%d nr=%d: %v", ns, nr, err)
			}
			f, _, err := Parse(b)
			if err != nil {
				t.Fatalf("ns=%d nr=%d: %v", ns, nr, err)
			}
			if f.Send != ns || f.Recv != nr {
				t.Fatalf("ns=%d nr=%d: parsed ns=%d nr=%d", ns, nr, f.Send, f.Recv)
			}
		}
	}
	if _, err := IFrame(32768, 0, nil).Encode(); !errors.Is(err, ErrSequence) {
		t.Fatalf("N(S) out of range: got %v", err)
	}
	if _, err := SFrame(32768).Encode(); !errors.Is(err, ErrSequence) {
		t.Fatalf("N(R) out of range: got %v", err)
	}
}

func TestFrameLengthBoundaries(t *testing.T) {
	// L = 4: an I frame without ASDU is legal on the wire.
	b, err := IFrame(0, 0, nil).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 6 || b[1] != MinLen {
		t.Fatalf("empty I frame is % x", b)
	}

	// L = 253: the largest frame.
	asdu := bytes.Repeat([]byte{0xAA}, MaxASDU)
	b, err = IFrame(0, 0, asdu).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != MaxFrame || b[1] != MaxLen {
		t.Fatalf("max frame is %d bytes, length field %d", len(b), b[1])
	}
	if f, n, err := Parse(b); err != nil || n != MaxFrame || len(f.ASDU) != MaxASDU {
		t.Fatalf("max frame parse: %v, %d", err, n)
	}

	// L = 254: one object too many.
	if _, err := IFrame(0, 0, append(asdu, 0xAA)).Encode(); !errors.Is(err, ErrBadLength) {
		t.Fatalf("oversized ASDU: got %v", err)
	}

	// L = 3 and L = 254 are rejected on the wire.
	for _, l := range []byte{0x00, 0x03, 0xFE, 0xFF} {
		if _, _, err := Parse([]byte{StartOctet, l, 0x01, 0x00, 0x00, 0x00}); !errors.Is(err, ErrBadLength) {
			t.Fatalf("length %d: got %v", l, err)
		}
	}

	// Declared longer than delivered.
	if _, _, err := Parse([]byte{StartOctet, 0x04, 0x01}); !errors.Is(err, ErrShortFrame) {
		t.Fatalf("truncated frame: got %v", err)
	}
	if _, _, err := Parse([]byte{StartOctet}); !errors.Is(err, ErrShortFrame) {
		t.Fatalf("one byte frame: got %v", err)
	}
}

func TestParseRejectsMalformedControlFields(t *testing.T) {
	cases := []struct {
		name string
		b    []byte
		want error
	}{
		{"start octet", []byte{0x69, 0x04, 0x01, 0x00, 0x00, 0x00}, ErrFormat},
		{"S length", []byte{0x68, 0x05, 0x01, 0x00, 0x00, 0x00, 0x00}, ErrBadLength},
		{"S reserved octet", []byte{0x68, 0x04, 0x01, 0x01, 0x00, 0x00}, ErrFormat},
		{"U length", []byte{0x68, 0x05, 0x07, 0x00, 0x00, 0x00, 0x00}, ErrBadLength},
		{"U trailing octet", []byte{0x68, 0x04, 0x07, 0x00, 0x00, 0x01}, ErrFormat},
		{"U unknown function", []byte{0x68, 0x04, 0x03, 0x00, 0x00, 0x00}, ErrFormat},
	}
	for _, tc := range cases {
		if _, _, err := Parse(tc.b); !errors.Is(err, tc.want) {
			t.Fatalf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
	if _, err := UFrame(UFunc(0x00)).Encode(); !errors.Is(err, ErrFormat) {
		t.Fatalf("invalid U function encoded: %v", err)
	}
}

func TestParseIgnoresTrailingBytes(t *testing.T) {
	frame := []byte{0x68, 0x04, 0x01, 0x00, 0x06, 0x00}
	buf := append(append([]byte(nil), frame...), 0xDE, 0xAD)
	f, n, err := Parse(buf)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(frame) || f.Recv != 3 {
		t.Fatalf("consumed %d, frame %v", n, f)
	}
}

func TestSeqHelpers(t *testing.T) {
	if got := seqNext(32767); got != 0 {
		t.Fatalf("seqNext(32767) = %d", got)
	}
	if got := seqNext(0); got != 1 {
		t.Fatalf("seqNext(0) = %d", got)
	}
	cases := []struct {
		a, b uint16
		want int
	}{
		{0, 0, 0},
		{5, 3, 2},
		{3, 5, -2},
		{0, 32767, 1},
		{32767, 0, -1},
		{2, 32765, 5},
	}
	for _, tc := range cases {
		if got := seqDiff(tc.a, tc.b); got != tc.want {
			t.Fatalf("seqDiff(%d, %d) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestKnownType(t *testing.T) {
	known := []uint8{1, 21, 30, 40, 45, 51, 58, 64, 70, 100, 107, 110, 113, 120, 127}
	for _, id := range known {
		if !KnownType(id) {
			t.Fatalf("type %d reported unknown", id)
		}
	}
	unknown := []uint8{0, 22, 29, 41, 44, 52, 57, 65, 69, 71, 99, 108, 109, 114, 119, 128, 200, 255}
	for _, id := range unknown {
		if KnownType(id) {
			t.Fatalf("type %d reported known", id)
		}
	}
}

func TestReaderResync(t *testing.T) {
	var buf bytes.Buffer
	buf.Write([]byte{0x00, 0x11, 0x22}) // garbage before the first frame
	sFrame, _ := SFrame(3).Encode()
	buf.Write(sFrame)
	uFrame, _ := UFrame(TestFRAct).Encode()
	buf.Write(uFrame)
	buf.Write([]byte{0xFF}) // trailing garbage; no further frame follows

	r := NewReader(&buf)
	f, err := r.Read()
	if err != nil {
		t.Fatalf("first frame: %v", err)
	}
	if f.Format != FormatS || f.Recv != 3 {
		t.Fatalf("first frame %v", f)
	}
	if got := r.Skips(); got != 3 {
		t.Fatalf("skips = %d, want 3", got)
	}
	f, err = r.Read()
	if err != nil {
		t.Fatalf("second frame: %v", err)
	}
	if f.Format != FormatU || f.U != TestFRAct {
		t.Fatalf("second frame %v", f)
	}
	if got := r.Skips(); got != 3 {
		t.Fatalf("skips = %d, want 3", got)
	}
	if _, err := r.Read(); !errors.Is(err, io.EOF) {
		t.Fatalf("end of stream: %v", err)
	}
}

func TestReaderRejectsIllegalLength(t *testing.T) {
	r := NewReader(bytes.NewReader([]byte{StartOctet, 0x02, 0x00}))
	if _, err := r.Read(); !errors.Is(err, ErrBadLength) {
		t.Fatalf("got %v, want ErrBadLength", err)
	}
}

func TestReaderTruncatedFrame(t *testing.T) {
	r := NewReader(bytes.NewReader([]byte{StartOctet, 0x04, 0x01, 0x00}))
	if _, err := r.Read(); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("got %v, want io.ErrUnexpectedEOF", err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte{0x68, 0x04, 0x07, 0x00, 0x00, 0x00})
	f.Add([]byte{0x68, 0x04, 0x01, 0x00, 0x0A, 0x00})
	f.Add([]byte{0x68, 0x06, 0x02, 0x00, 0x04, 0x00, 0x64, 0x01})
	f.Add([]byte{0x68, 0xFF, 0x00})
	f.Fuzz(func(t *testing.T, b []byte) {
		fr, n, err := Parse(b)
		if err != nil {
			if n != 0 {
				t.Fatalf("consumed %d bytes on error", n)
			}
			return
		}
		if n < 2+MinLen || n > len(b) {
			t.Fatalf("consumed %d of %d bytes", n, len(b))
		}
		// Every accepted frame must re-encode to exactly the bytes it came from.
		enc, err := fr.Encode()
		if err != nil {
			t.Fatalf("re-encode %v: %v", fr, err)
		}
		if !bytes.Equal(enc, b[:n]) {
			t.Fatalf("round trip differs:\n have % x\n want % x", enc, b[:n])
		}
	})
}

func TestFrameStrings(t *testing.T) {
	if got := FormatI.String(); got != "I" {
		t.Fatalf("FormatI = %q", got)
	}
	if got := Format(9).String(); got != "Format(9)" {
		t.Fatalf("Format(9) = %q", got)
	}
	cases := map[UFunc]string{
		StartDTAct: "STARTDT act",
		StartDTCon: "STARTDT con",
		StopDTAct:  "STOPDT act",
		StopDTCon:  "STOPDT con",
		TestFRAct:  "TESTFR act",
		TestFRCon:  "TESTFR con",
		UFunc(0):   "U(0x00)",
	}
	for u, want := range cases {
		if got := u.String(); got != want {
			t.Fatalf("UFunc(%#x) = %q, want %q", uint8(u), got, want)
		}
	}
	frameCases := []struct {
		f    Frame
		want string
	}{
		{IFrame(1, 2, []byte{0x00}), "I(ns=1 nr=2 asdu=1 B)"},
		{SFrame(7), "S(nr=7)"},
		{UFrame(TestFRAct), "TESTFR act"},
	}
	for _, tc := range frameCases {
		if got := tc.f.String(); got != tc.want {
			t.Fatalf("%v = %q, want %q", tc.f, got, tc.want)
		}
	}
}

func TestFrameLen(t *testing.T) {
	if got := IFrame(0, 0, make([]byte, 10)).Len(); got != CtrlLen+10 {
		t.Fatalf("I frame length %d", got)
	}
	if got := IFrame(0, 0, nil).Len(); got != MinLen {
		t.Fatalf("empty I frame length %d", got)
	}
	if got := SFrame(0).Len(); got != CtrlLen {
		t.Fatalf("S frame length %d", got)
	}
	if got := UFrame(StartDTAct).Len(); got != CtrlLen {
		t.Fatalf("U frame length %d", got)
	}
}

func TestErrorTypes(t *testing.T) {
	pe := &ProtocolError{Fault: faultSequence, Detail: "nr=9"}
	if got, want := pe.Error(), "apci: sequence error: nr=9"; got != want {
		t.Fatalf("error %q, want %q", got, want)
	}
	if !errors.Is(pe, ErrSequence) {
		t.Fatal("protocol error does not unwrap to its sentinel")
	}
	other := &ProtocolError{Fault: "custom", Detail: "x"}
	if other.Unwrap() != nil {
		t.Fatal("unknown fault unwrapped to something")
	}
	ce := &ConfigError{Field: "K", Detail: "0"}
	if got, want := ce.Error(), "apci: option K: 0"; got != want {
		t.Fatalf("error %q, want %q", got, want)
	}
	if !errors.Is(ce, ErrConfig) {
		t.Fatal("config error does not unwrap to ErrConfig")
	}
}

func TestParseRejectsReservedNRBit(t *testing.T) {
	// N(R) starts at bit 2 of the third control octet; bit 1 must be zero.
	for _, b := range [][]byte{
		{0x68, 0x04, 0x00, 0x00, 0x01, 0x00}, // I frame
		{0x68, 0x04, 0x01, 0x00, 0x01, 0x00}, // S frame
	} {
		if _, _, err := Parse(b); !errors.Is(err, ErrFormat) {
			t.Fatalf("% x: got %v, want ErrFormat", b, err)
		}
	}
}
