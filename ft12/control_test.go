package ft12

// Control field golden vectors.
//
// The layout below is transcribed from the guideline this package follows,
// Q/CSG110007-2012 表 3 (link control field format), which reproduces
// IEC 60870-5-2 §6.1.2. Bit 8 is the most significant bit of the octet and the
// function code occupies bits 4..1.
//
//	bit 8  RES  reserved, always 0      both directions
//	bit 7  PRM  1 = primary            0 = secondary
//	bit 6  FCB  frame count bit        ACD  class-1 data pending
//	bit 5  FCV  frame count valid      DFC  receive buffer full
//	bits 4..1   function code          function code
//
// Read as the guideline's table, one column per direction:
//
//	 field        bit   primary (downstream)   secondary (upstream)
//	 RES          8     0                      0
//	 PRM          7     1                      0
//	 bit 6        6     FCB                    ACD
//	 bit 5        5     FCV                    DFC
//	 function     4..1  function code          function code
//
// Function codes, primary purpose first, then the responding purpose that
// shares the number: 0 reset link / ack, 1 reset user process / nack,
// 3 send-confirm, 4 send-no-reply, 8 access demand / user data, 9 request link
// status / no data, 10 request class 1, 11 request class 2 / link status.
//
// The expected octets are literals. They were computed once from the table
// above and are frozen here: if the implementation and this table ever
// disagree, the implementation is wrong until the citation says otherwise.

import (
	"bytes"
	"testing"
)

// ctrlGolden is one row of the golden table: the expected control octet for a
// function code in one direction, for all four combinations of the two flag
// bits. The field names read as cXY, where X is bit 6 and Y is bit 5.
type ctrlGolden struct {
	fn   Func
	name string
	c00  byte
	c01  byte
	c10  byte
	c11  byte
}

// primaryGolden freezes the initiating (downstream) octets: PRM = 1, so every
// value has bit 7 set and the octet is 0x40 | bit6 | bit5 | function code. All
// sixteen nibbles are covered — the eight codes the guideline defines, then the
// eight it reserves — so no bit of the field can move unnoticed.
var primaryGolden = []ctrlGolden{
	{FuncResetLink, "reset-link", 0x40, 0x50, 0x60, 0x70},
	{FuncResetUserProcess, "reset-user-process", 0x41, 0x51, 0x61, 0x71},
	{FuncSendConfirm, "send-confirm", 0x43, 0x53, 0x63, 0x73},
	{FuncSendNoReply, "send-no-reply", 0x44, 0x54, 0x64, 0x74},
	{FuncAccessDemand, "access-demand", 0x48, 0x58, 0x68, 0x78},
	{FuncRequestStatus, "request-link-status", 0x49, 0x59, 0x69, 0x79},
	{FuncRequestClass1, "request-class-1", 0x4A, 0x5A, 0x6A, 0x7A},
	{FuncRequestClass2, "request-class-2", 0x4B, 0x5B, 0x6B, 0x7B},

	// Reserved codes. The package still encodes and decodes them, so their
	// position in the field is frozen too.
	{Func(2), "reserved-2", 0x42, 0x52, 0x62, 0x72},
	{Func(5), "reserved-5", 0x45, 0x55, 0x65, 0x75},
	{Func(6), "reserved-6", 0x46, 0x56, 0x66, 0x76},
	{Func(7), "reserved-7", 0x47, 0x57, 0x67, 0x77},
	{Func(12), "reserved-12", 0x4C, 0x5C, 0x6C, 0x7C},
	{Func(13), "reserved-13", 0x4D, 0x5D, 0x6D, 0x7D},
	{Func(14), "reserved-14", 0x4E, 0x5E, 0x6E, 0x7E},
	{Func(15), "reserved-15", 0x4F, 0x5F, 0x6F, 0x7F},
}

// secondaryGolden freezes the responding (upstream) octets: PRM = 0, so every
// value has bit 7 clear and the octet is bit6 | bit5 | function code. Codes 3,
// 4 and 10 have no responding purpose and are named for the initiating one they
// share; the reserved nibbles follow, as above.
var secondaryGolden = []ctrlGolden{
	{FuncAck, "ack", 0x00, 0x10, 0x20, 0x30},
	{FuncNack, "nack", 0x01, 0x11, 0x21, 0x31},
	{FuncSendConfirm, "unused-3", 0x03, 0x13, 0x23, 0x33},
	{FuncSendNoReply, "unused-4", 0x04, 0x14, 0x24, 0x34},
	{FuncData, "user-data", 0x08, 0x18, 0x28, 0x38},
	{FuncNoData, "no-data", 0x09, 0x19, 0x29, 0x39},
	{FuncRequestClass1, "unused-10", 0x0A, 0x1A, 0x2A, 0x3A},
	{FuncStatus, "link-status", 0x0B, 0x1B, 0x2B, 0x3B},

	// Reserved codes, frozen for the same reason.
	{Func(2), "reserved-2", 0x02, 0x12, 0x22, 0x32},
	{Func(5), "reserved-5", 0x05, 0x15, 0x25, 0x35},
	{Func(6), "reserved-6", 0x06, 0x16, 0x26, 0x36},
	{Func(7), "reserved-7", 0x07, 0x17, 0x27, 0x37},
	{Func(12), "reserved-12", 0x0C, 0x1C, 0x2C, 0x3C},
	{Func(13), "reserved-13", 0x0D, 0x1D, 0x2D, 0x3D},
	{Func(14), "reserved-14", 0x0E, 0x1E, 0x2E, 0x3E},
	{Func(15), "reserved-15", 0x0F, 0x1F, 0x2F, 0x3F},
}

// ctrlFlags is one flag combination of a golden row.
type ctrlFlags struct {
	name   string
	b6, b5 bool
	want   byte
}

// flags expands a row into the four flag combinations it freezes.
func (g ctrlGolden) flags() []ctrlFlags {
	return []ctrlFlags{
		{"b6-0-b5-0", false, false, g.c00},
		{"b6-0-b5-1", false, true, g.c01},
		{"b6-1-b5-0", true, false, g.c10},
		{"b6-1-b5-1", true, true, g.c11},
	}
}

// TestCtrlGoldenPrimary freezes every initiating control octet.
func TestCtrlGoldenPrimary(t *testing.T) {
	for _, g := range primaryGolden {
		for _, f := range g.flags() {
			t.Run(g.name+"/"+f.name, func(t *testing.T) {
				ctrl := PrimaryCtrl(g.fn, f.b6, f.b5)
				if byte(ctrl) != f.want {
					t.Fatalf("PrimaryCtrl(%s, fcb=%t, fcv=%t) = %#02x, want %#02x",
						g.name, f.b6, f.b5, byte(ctrl), f.want)
				}
				checkDecode(t, ctrl, g.fn, true, f.b6, f.b5)
				checkWire(t, ctrl)
			})
		}
	}
}

// TestCtrlGoldenSecondary freezes every responding control octet.
func TestCtrlGoldenSecondary(t *testing.T) {
	for _, g := range secondaryGolden {
		for _, f := range g.flags() {
			t.Run(g.name+"/"+f.name, func(t *testing.T) {
				ctrl := SecondaryCtrl(g.fn, f.b6, f.b5)
				if byte(ctrl) != f.want {
					t.Fatalf("SecondaryCtrl(%s, acd=%t, dfc=%t) = %#02x, want %#02x",
						g.name, f.b6, f.b5, byte(ctrl), f.want)
				}
				checkDecode(t, ctrl, g.fn, false, f.b6, f.b5)
				checkWire(t, ctrl)
			})
		}
	}
}

// checkDecode asserts that reading the octet back yields the fields it was
// built from, and that rebuilding the octet from the decoded fields reproduces
// it: decode inverts encode.
func checkDecode(t *testing.T, ctrl Ctrl, fn Func, primary, b6, b5 bool) {
	t.Helper()
	if ctrl.Primary() != primary {
		t.Fatalf("%#02x: PRM (bit 7) = %t, want %t", byte(ctrl), ctrl.Primary(), primary)
	}
	if ctrl.Reserved() {
		t.Fatalf("%#02x: RES (bit 8) set", byte(ctrl))
	}
	if ctrl.Func() != fn {
		t.Fatalf("%#02x: function code = %d, want %d", byte(ctrl), uint8(ctrl.Func()), uint8(fn))
	}
	if primary {
		if ctrl.FCB() != b6 {
			t.Fatalf("%#02x: FCB (bit 6) = %t, want %t", byte(ctrl), ctrl.FCB(), b6)
		}
		if ctrl.FCV() != b5 {
			t.Fatalf("%#02x: FCV (bit 5) = %t, want %t", byte(ctrl), ctrl.FCV(), b5)
		}
		if got := PrimaryCtrl(ctrl.Func(), ctrl.FCB(), ctrl.FCV()); got != ctrl {
			t.Fatalf("%#02x: re-encode from decoded fields = %#02x", byte(ctrl), byte(got))
		}
		return
	}
	if ctrl.ACD() != b6 {
		t.Fatalf("%#02x: ACD (bit 6) = %t, want %t", byte(ctrl), ctrl.ACD(), b6)
	}
	if ctrl.DFC() != b5 {
		t.Fatalf("%#02x: DFC (bit 5) = %t, want %t", byte(ctrl), ctrl.DFC(), b5)
	}
	if got := SecondaryCtrl(ctrl.Func(), ctrl.ACD(), ctrl.DFC()); got != ctrl {
		t.Fatalf("%#02x: re-encode from decoded fields = %#02x", byte(ctrl), byte(got))
	}
}

// checkWire asserts that the octet lands in the control field position of both
// frame formats and that reading the frame back returns the same control field.
func checkWire(t *testing.T, ctrl Ctrl) {
	t.Helper()
	tests := []struct {
		kind Kind
		at   int // index of the control octet
		f    Frame
	}{
		{KindFixed, 1, Frame{Kind: KindFixed, Ctrl: ctrl, Addr: 1}},
		{KindVariable, 4, Frame{Kind: KindVariable, Ctrl: ctrl, Addr: 1, ASDU: []byte{0x01}}},
	}
	for _, tc := range tests {
		b, err := tc.f.Encode()
		if err != nil {
			t.Fatalf("%v frame encode: %v", tc.kind, err)
		}
		if b[tc.at] != byte(ctrl) {
			t.Fatalf("%v frame: control octet at %d = %#02x, want %#02x",
				tc.kind, tc.at, b[tc.at], byte(ctrl))
		}
		got, err := ReadFrame(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%v frame read: %v", tc.kind, err)
		}
		if got.Ctrl != ctrl {
			t.Fatalf("%v frame: decoded control field %#02x, want %#02x",
				tc.kind, byte(got.Ctrl), byte(ctrl))
		}
	}
}
