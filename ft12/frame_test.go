package ft12

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// TestEncodeVectors freezes the three FT1.2 formats as byte vectors. A
// transposed control field or an off-by-one length would change these octets.
func TestEncodeVectors(t *testing.T) {
	tests := []struct {
		name  string
		frame Frame
		want  []byte
	}{
		{
			name:  "single character acknowledgement",
			frame: Frame{Kind: KindSingle},
			want:  []byte{0xE5},
		},
		{
			name:  "fixed link reset to address 1",
			frame: Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncResetLink, false, false), Addr: 0x01},
			// CS = 0x40 + 0x01
			want: []byte{0x10, 0x40, 0x01, 0x41, 0x16},
		},
		{
			name:  "fixed secondary acknowledgement with ACD and DFC",
			frame: Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncAck, true, true), Addr: 0x0B},
			// CS = (0x20 + 0x10 + 0x00) + 0x0B
			want: []byte{0x10, 0x30, 0x0B, 0x3B, 0x16},
		},
		{
			name: "variable send/confirm FCB=1 FCV=1",
			frame: Frame{
				Kind: KindVariable,
				Ctrl: PrimaryCtrl(FuncSendConfirm, true, true),
				Addr: 0x01,
				ASDU: []byte{0x01, 0x02, 0x03},
			},
			// L = 3 + 3, CS = 0x73 + 0x01 + 0x01 + 0x02 + 0x03
			want: []byte{0x68, 0x06, 0x06, 0x68, 0x73, 0x01, 0x01, 0x02, 0x03, 0x7A, 0x16},
		},
		{
			name: "variable interrogation command",
			frame: Frame{
				Kind: KindVariable,
				Ctrl: PrimaryCtrl(FuncSendConfirm, false, true),
				Addr: 0x01,
				ASDU: []byte{0x64, 0x01, 0x06, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00},
			},
			// L = 3 + 9 = 12; CS = 0x53 + 0x01 + 0x6C
			want: []byte{
				0x68, 0x0C, 0x0C, 0x68, 0x53, 0x01,
				0x64, 0x01, 0x06, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00,
				0xC0, 0x16,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.frame.Encode()
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("Encode = % X, want % X", got, tc.want)
			}
		})
	}
}

// TestRoundTrip checks that every vector decodes back to the encoded frame.
func TestRoundTrip(t *testing.T) {
	frames := []Frame{
		{Kind: KindSingle},
		{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncRequestClass2, false, false), Addr: 0xFE},
		{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncNoData, true, true), Addr: 0x00},
		{Kind: KindVariable, Ctrl: SecondaryCtrl(FuncData, false, false), Addr: 0x22, ASDU: []byte{0x2A, 0x01, 0x07, 0x00}},
	}
	for _, want := range frames {
		data, err := want.Encode()
		if err != nil {
			t.Fatalf("Encode(%v): %v", want.Kind, err)
		}
		got, err := ReadFrame(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("ReadFrame(% X): %v", data, err)
		}
		if got.Kind != want.Kind || got.Ctrl != want.Ctrl || got.Addr != want.Addr {
			t.Fatalf("ReadFrame = %+v, want %+v", got, want)
		}
		if !bytes.Equal(got.ASDU, want.ASDU) {
			t.Fatalf("ASDU = % X, want % X", got.ASDU, want.ASDU)
		}
	}
}

// TestStreamOfFrames verifies that ReadFrame consumes exactly one frame, which
// is what the bus reader relies on.
func TestStreamOfFrames(t *testing.T) {
	var buf bytes.Buffer
	want := []Frame{
		{Kind: KindSingle},
		{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncRequestClass1, false, false), Addr: 3},
		{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, true, true), Addr: 3, ASDU: []byte{0xAA}},
	}
	for _, f := range want {
		data, err := f.Encode()
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		buf.Write(data)
	}
	r := bytes.NewReader(buf.Bytes())
	for i, w := range want {
		got, err := ReadFrame(r)
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		if got.Kind != w.Kind || got.Ctrl != w.Ctrl || got.Addr != w.Addr || !bytes.Equal(got.ASDU, w.ASDU) {
			t.Fatalf("frame %d = %+v, want %+v", i, got, w)
		}
	}
	if _, err := ReadFrame(r); !errors.Is(err, io.EOF) {
		t.Fatalf("after the last frame got %v, want io.EOF", err)
	}
}

func TestChecksum(t *testing.T) {
	tests := []struct {
		name string
		ctrl byte
		addr byte
		asdu []byte
		want byte
	}{
		{name: "fixed frame", ctrl: 0x40, addr: 0x01, want: 0x41},
		{name: "wraps modulo 256", ctrl: 0xF0, addr: 0x20, asdu: []byte{0x10}, want: 0x20},
		{name: "variable frame", ctrl: 0x73, addr: 0x01, asdu: []byte{0x01, 0x02, 0x03}, want: 0x7A},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Checksum(tc.ctrl, tc.addr, tc.asdu); got != tc.want {
				t.Fatalf("Checksum = %#02x, want %#02x", got, tc.want)
			}
		})
	}
}

func TestChecksumError(t *testing.T) {
	fixed, err := Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncResetLink, false, false), Addr: 1}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	fixed[3] ^= 0xFF
	if _, err := ReadFrame(bytes.NewReader(fixed)); !errors.Is(err, ErrChecksum) {
		t.Fatalf("fixed frame: got %v, want ErrChecksum", err)
	}

	variable, err := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, false, true), Addr: 1, ASDU: []byte{1, 2, 3}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	variable[len(variable)-2]++ // corrupt the checksum octet
	if _, err := ReadFrame(bytes.NewReader(variable)); !errors.Is(err, ErrChecksum) {
		t.Fatalf("variable frame: got %v, want ErrChecksum", err)
	}
}

func TestDecodeErrors(t *testing.T) {
	variable, err := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, false, true), Addr: 1, ASDU: []byte{1, 2, 3}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		in    []byte
		asErr error
	}{
		{name: "unknown start octet", in: []byte{0x42}, asErr: ErrBadStart},
		{name: "bad end octet", in: []byte{0x10, 0x40, 0x01, 0x41, 0x17}, asErr: ErrBadEnd},
		{name: "length octets differ", in: []byte{0x68, 0x06, 0x07, 0x68}, asErr: ErrBadLength},
		{name: "length below minimum", in: []byte{0x68, 0x02, 0x02, 0x68}, asErr: ErrBadLength},
		{name: "second start octet wrong", in: []byte{0x68, 0x06, 0x06, 0x10}, asErr: ErrBadStart},
		{name: "variable end octet wrong", in: append(append([]byte{}, variable[:len(variable)-1]...), 0x17), asErr: ErrBadEnd},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ReadFrame(bytes.NewReader(tc.in)); !errors.Is(err, tc.asErr) {
				t.Fatalf("got %v, want %v", err, tc.asErr)
			}
		})
	}
}

func TestTruncatedFrame(t *testing.T) {
	full, err := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, false, true), Addr: 1, ASDU: []byte{1, 2, 3}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n < len(full); n++ {
		if _, err := ReadFrame(bytes.NewReader(full[:n])); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("prefix of %d octets: got %v, want io.ErrUnexpectedEOF", n, err)
		}
	}
}

func TestEncodeRejectsBadFrames(t *testing.T) {
	if _, err := (Frame{Kind: KindVariable, Addr: 1}).Encode(); !errors.Is(err, ErrEmptyVariableFrame) {
		t.Fatalf("empty ASDU: got %v, want ErrEmptyVariableFrame", err)
	}
	big := Frame{Kind: KindVariable, Addr: 1, ASDU: make([]byte, 253)}
	if _, err := big.Encode(); !errors.Is(err, ErrFrameTooLong) {
		t.Fatalf("oversized ASDU: got %v, want ErrFrameTooLong", err)
	}
	if _, err := (Frame{Kind: Kind(9)}).Encode(); err == nil {
		t.Fatal("unknown frame kind encoded without error")
	}
}

func TestMaxFrameLen(t *testing.T) {
	tests := []struct{ baud, want int }{
		{300, 60},
		{600, 100},
		{1200, 200},
		{2400, 255},
		{9600, 255},
		{115200, 255},
		{0, 255}, // unknown speed: no artificial limit
	}
	for _, tc := range tests {
		if got := MaxFrameLen(tc.baud); got != tc.want {
			t.Errorf("MaxFrameLen(%d) = %d, want %d", tc.baud, got, tc.want)
		}
	}
}

// TestCtrlBits freezes the control field mapping. The expected values follow
// the guideline table in docs/design/architecture.md §8.2 (bit 8 down to bit 1:
// RES, PRM, FCB/ACD, FCV/DFC, function code) and must be re-checked against
// IEC 60870-5-2 §6.1.2 if they ever change.
func TestCtrlBits(t *testing.T) {
	tests := []struct {
		name string
		ctrl Ctrl
		want byte
	}{
		{"primary reset", PrimaryCtrl(FuncResetLink, false, false), 0x40},
		{"primary send/confirm fcb0 fcv1", PrimaryCtrl(FuncSendConfirm, false, true), 0x53},
		{"primary send/confirm fcb1 fcv1", PrimaryCtrl(FuncSendConfirm, true, true), 0x73},
		{"primary send/no reply", PrimaryCtrl(FuncSendNoReply, false, false), 0x44},
		{"primary request class 1", PrimaryCtrl(FuncRequestClass1, false, false), 0x4A},
		{"primary request class 2", PrimaryCtrl(FuncRequestClass2, false, false), 0x4B},
		{"primary request status", PrimaryCtrl(FuncRequestStatus, false, false), 0x49},
		{"secondary ack", SecondaryCtrl(FuncAck, false, false), 0x00},
		{"secondary ack acd", SecondaryCtrl(FuncAck, true, false), 0x20},
		{"secondary ack dfc", SecondaryCtrl(FuncAck, false, true), 0x10},
		{"secondary no data", SecondaryCtrl(FuncNoData, false, false), 0x09},
		{"secondary data acd", SecondaryCtrl(FuncData, true, false), 0x28},
		{"secondary status", SecondaryCtrl(FuncStatus, false, false), 0x0B},
		{"secondary nack", SecondaryCtrl(FuncNack, false, false), 0x01},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if byte(tc.ctrl) != tc.want {
				t.Fatalf("%v = %#02x, want %#02x", tc.ctrl, byte(tc.ctrl), tc.want)
			}
		})
	}
}

func TestCtrlAccessors(t *testing.T) {
	c := PrimaryCtrl(FuncRequestClass2, true, true)
	if !c.Primary() || !c.FCB() || !c.FCV() {
		t.Fatalf("%v: primary/fcb/fcv flags not all set", c)
	}
	if c.Func() != FuncRequestClass2 {
		t.Fatalf("Func = %v, want %v", c.Func(), FuncRequestClass2)
	}
	if c.Reserved() {
		t.Fatalf("%v: reserved bit set by a constructor", c)
	}

	s := SecondaryCtrl(FuncData, true, true)
	if s.Primary() {
		t.Fatalf("%v: responding frame marked as initiating", s)
	}
	if !s.ACD() || !s.DFC() {
		t.Fatalf("%v: acd/dfc not both set", s)
	}
	if s.Func() != FuncData {
		t.Fatalf("Func = %v, want data", s.Func())
	}

	// The same two bits carry FCB/FCV when initiating and ACD/DFC when
	// responding, so the accessors must agree on the mask.
	if !Ctrl(0x20).FCB() || !Ctrl(0x20).ACD() {
		t.Fatal("bit 6 accessors disagree")
	}
	if !Ctrl(0x10).FCV() || !Ctrl(0x10).DFC() {
		t.Fatal("bit 5 accessors disagree")
	}
}

// TestCtrlBitProperties walks every possible control octet, so no bit can move
// without failing a test.
func TestCtrlBitProperties(t *testing.T) {
	for i := 0; i < 256; i++ {
		c := Ctrl(i)
		if c.Primary() != (i&0x40 != 0) {
			t.Fatalf("%#02x: primary bit", i)
		}
		if c.Reserved() != (i&0x80 != 0) {
			t.Fatalf("%#02x: reserved bit", i)
		}
		if c.FCB() != (i&0x20 != 0) || c.ACD() != (i&0x20 != 0) {
			t.Fatalf("%#02x: bit 6", i)
		}
		if c.FCV() != (i&0x10 != 0) || c.DFC() != (i&0x10 != 0) {
			t.Fatalf("%#02x: bit 5", i)
		}
		if byte(c.Func()) != byte(i&0x0F) {
			t.Fatalf("%#02x: function code", i)
		}
		if byte(c.WithFunc(Func(0x0F)).Func()) != 0x0F {
			t.Fatalf("%#02x: WithFunc", i)
		}
		if c.WithPrimary(true).Primary() == false {
			t.Fatalf("%#02x: WithPrimary", i)
		}
	}
}

func TestFuncString(t *testing.T) {
	tests := []struct {
		fn   Func
		want string
	}{
		{FuncResetLink, "reset/ack"},
		{FuncResetUserProcess, "reset-user/nack"},
		{FuncSendConfirm, "send-confirm"},
		{FuncSendNoReply, "send-no-reply"},
		{FuncAccessDemand, "data"},
		{FuncRequestStatus, "no-data/request-status"},
		{FuncRequestClass1, "request-class-1"},
		{FuncRequestClass2, "request-class-2/status"},
		{Func(7), "fc(7)"},
	}
	for _, tc := range tests {
		if got := tc.fn.String(); got != tc.want {
			t.Errorf("Func(%d).String() = %q, want %q", uint8(tc.fn), got, tc.want)
		}
	}
}

// TestFunctionCodeValues freezes the numeric function codes required by the
// specification.
func TestFunctionCodeValues(t *testing.T) {
	tests := []struct {
		fn   Func
		want uint8
	}{
		{FuncResetLink, 0},
		{FuncResetUserProcess, 1},
		{FuncSendConfirm, 3},
		{FuncSendNoReply, 4},
		{FuncAccessDemand, 8},
		{FuncRequestStatus, 9},
		{FuncRequestClass1, 10},
		{FuncRequestClass2, 11},
		{FuncAck, 0},
		{FuncNack, 1},
		{FuncData, 8},
		{FuncNoData, 9},
		{FuncStatus, 11},
	}
	for _, tc := range tests {
		if uint8(tc.fn) != tc.want {
			t.Errorf("%v = %d, want %d", tc.fn, uint8(tc.fn), tc.want)
		}
	}
}
