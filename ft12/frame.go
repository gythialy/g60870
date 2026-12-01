package ft12

import (
	"errors"
	"fmt"
	"io"
	"sync/atomic"

	"github.com/gythialy/g60870/link"
)

// FT1.2 frame delimiters (IEC 60870-5-2 §5).
const (
	// StartOctet starts a fixed-length frame.
	StartOctet byte = 0x10
	// StartVarOctet starts a variable-length frame; it appears twice.
	StartVarOctet byte = 0x68
	// EndOctet terminates every fixed and variable frame.
	EndOctet byte = 0x16
	// SingleOctet is the whole single-character acknowledgement frame.
	SingleOctet byte = 0xE5
)

// AddrBroadcast is the broadcast link address: a frame sent to it is accepted
// by every station and is never acknowledged.
const AddrBroadcast uint16 = 255

// Frame level errors. They are wrapped with the offending octet where useful.
var (
	// ErrBadStart reports an unknown start octet.
	ErrBadStart = errors.New("ft12: bad start octet")
	// ErrBadEnd reports a missing 16H end octet.
	ErrBadEnd = errors.New("ft12: bad end octet")
	// ErrChecksum reports a checksum mismatch.
	ErrChecksum = errors.New("ft12: checksum mismatch")
	// ErrBadLength reports inconsistent or impossible length octets.
	ErrBadLength = errors.New("ft12: bad length octet")
	// ErrFrameTooLong reports a frame longer than the baud rate allows.
	ErrFrameTooLong = errors.New("ft12: frame exceeds the maximum length")
	// ErrEmptyVariableFrame reports a variable frame without user data.
	ErrEmptyVariableFrame = errors.New("ft12: variable frame without ASDU")
	// ErrAddrOutOfRange reports a link address that does not fit the configured
	// address width.
	ErrAddrOutOfRange = errors.New("ft12: link address out of range")
	// ErrAddrWidth reports a link address width other than one or two octets.
	ErrAddrWidth = errors.New("ft12: link address must be one or two octets")
	// ErrBalancedNeedsPeer reports a bus-level Addr call in balanced mode,
	// where every station also needs the address of its peer.
	ErrBalancedNeedsPeer = errors.New("ft12: balanced mode needs an explicit peer address")
)

// Kind identifies one of the three FT1.2 frame formats.
type Kind uint8

// Frame formats.
const (
	// KindSingle is the single-character acknowledgement E5H.
	KindSingle Kind = iota
	// KindFixed is the fixed-length link control frame 10H C A CS 16H.
	KindFixed
	// KindVariable is the variable-length frame
	// 68H L L 68H C A <ASDU> CS 16H.
	KindVariable
)

// String implements fmt.Stringer.
func (k Kind) String() string {
	switch k {
	case KindSingle:
		return "single"
	case KindFixed:
		return "fixed"
	case KindVariable:
		return "variable"
	default:
		return fmt.Sprintf("kind(%d)", uint8(k))
	}
}

// Func is the FT1.2 link function code carried in control field bits 4..1.
// Calling and responding stations share the numeric space.
type Func uint8

// Link function codes. The first group is named for the initiating (calling)
// purpose, the second group for the responding purpose of the same numbers.
const (
	FuncResetLink        Func = 0  // reset the remote link
	FuncResetUserProcess Func = 1  // reset the remote user process
	FuncSendConfirm      Func = 3  // send user data, confirmation expected
	FuncSendNoReply      Func = 4  // send user data, no confirmation
	FuncAccessDemand     Func = 8  // access demand
	FuncRequestStatus    Func = 9  // request link status
	FuncRequestClass1    Func = 10 // request class 1 data
	FuncRequestClass2    Func = 11 // request class 2 data

	// Responding purpose of the same function codes.
	FuncAck    Func = 0  // positive acknowledgement
	FuncNack   Func = 1  // negative acknowledgement
	FuncData   Func = 8  // user data
	FuncNoData Func = 9  // no data available
	FuncStatus Func = 11 // link status confirmation
)

// String implements fmt.Stringer.
func (f Func) String() string {
	switch f {
	case 0:
		return "reset/ack"
	case 1:
		return "reset-user/nack"
	case 3:
		return "send-confirm"
	case 4:
		return "send-no-reply"
	case 8:
		return "data"
	case 9:
		return "no-data/request-status"
	case 10:
		return "request-class-1"
	case 11:
		return "request-class-2/status"
	default:
		return fmt.Sprintf("fc(%d)", uint8(f))
	}
}

// Control field bit masks, written with bit 8 as the most significant bit so
// that the mask literals line up with the guideline table in
// docs/design/architecture.md §8.2.
const (
	ctrlReserved Ctrl = 0x80 // bit 8: RES, always 0
	ctrlPrimary  Ctrl = 0x40 // bit 7: 1 = initiating, 0 = responding
	ctrlBit6     Ctrl = 0x20 // bit 6: FCB (initiating) / ACD (responding)
	ctrlBit5     Ctrl = 0x10 // bit 5: FCV (initiating) / DFC (responding)
	ctrlFuncMask Ctrl = 0x0F // bits 4..1: function code
)

// Ctrl is the FT1.2 control field, one octet.
//
// Bit layout, bit 8 (0x80) down to bit 1 (0x01):
//
//	bit 8  RES  reserved, always 0
//	bit 7  PRM  1 = initiating frame, 0 = responding frame
//	bit 6  FCB (initiating) / ACD (responding)
//	bit 5  FCV (initiating) / DFC (responding)
//	bits 4..1   function code
//
// NOTE: this mapping is the guideline table (Q/CSG110007-2012 表 3, link
// control field format, which reproduces IEC 60870-5-2 §6.1.2). A transposed
// control field is the classic 101 interoperability bug, so every bit
// combination is frozen as a literal octet by control_test.go.
type Ctrl byte

// PrimaryCtrl builds an initiating (primary) control field with the reserved
// bit cleared.
func PrimaryCtrl(fn Func, fcb, fcv bool) Ctrl {
	c := Ctrl(0).WithPrimary(true).WithFunc(fn)
	if fcb {
		c |= ctrlBit6
	}
	if fcv {
		c |= ctrlBit5
	}
	return c
}

// SecondaryCtrl builds a responding (secondary) control field with the
// reserved bit cleared.
func SecondaryCtrl(fn Func, acd, dfc bool) Ctrl {
	c := Ctrl(0).WithPrimary(false).WithFunc(fn)
	if acd {
		c |= ctrlBit6
	}
	if dfc {
		c |= ctrlBit5
	}
	return c
}

// Primary reports bit 7: true for an initiating frame.
func (c Ctrl) Primary() bool { return c&ctrlPrimary != 0 }

// WithPrimary sets or clears bit 7.
func (c Ctrl) WithPrimary(v bool) Ctrl {
	if v {
		return c | ctrlPrimary
	}
	return c &^ ctrlPrimary
}

// FCB reports bit 6 of an initiating frame: the frame count bit.
func (c Ctrl) FCB() bool { return c&ctrlBit6 != 0 }

// FCV reports bit 5 of an initiating frame: the frame count valid bit.
func (c Ctrl) FCV() bool { return c&ctrlBit5 != 0 }

// ACD reports bit 6 of a responding frame: class 1 data is pending.
func (c Ctrl) ACD() bool { return c&ctrlBit6 != 0 }

// DFC reports bit 5 of a responding frame: the receive buffer is full.
func (c Ctrl) DFC() bool { return c&ctrlBit5 != 0 }

// WithFCB sets or clears bit 6 (initiating direction).
func (c Ctrl) WithFCB(v bool) Ctrl { return c.withBit(ctrlBit6, v) }

// WithFCV sets or clears bit 5 (initiating direction).
func (c Ctrl) WithFCV(v bool) Ctrl { return c.withBit(ctrlBit5, v) }

// WithACD sets or clears bit 6 (responding direction).
func (c Ctrl) WithACD(v bool) Ctrl { return c.withBit(ctrlBit6, v) }

// WithDFC sets or clears bit 5 (responding direction).
func (c Ctrl) WithDFC(v bool) Ctrl { return c.withBit(ctrlBit5, v) }

func (c Ctrl) withBit(mask Ctrl, v bool) Ctrl {
	if v {
		return c | mask
	}
	return c &^ mask
}

// Func returns the function code in bits 4..1.
func (c Ctrl) Func() Func { return Func(c & ctrlFuncMask) }

// WithFunc sets the function code in bits 4..1.
func (c Ctrl) WithFunc(fn Func) Ctrl { return c&^ctrlFuncMask | Ctrl(fn)&ctrlFuncMask }

// Reserved reports bit 8, which must always be 0.
func (c Ctrl) Reserved() bool { return c&ctrlReserved != 0 }

// String implements fmt.Stringer, e.g. "PRM FCB FCV fc=11".
func (c Ctrl) String() string {
	dir, b6, b5 := "SEC", "ACD", "DFC"
	if c.Primary() {
		dir, b6, b5 = "PRM", "FCB", "FCV"
	}
	s := dir
	if c&ctrlBit6 != 0 {
		s += " " + b6
	}
	if c&ctrlBit5 != 0 {
		s += " " + b5
	}
	return fmt.Sprintf("%s %s", s, c.Func())
}

// Frame is one FT1.2 frame. ASDU holds the user data of a variable frame and
// is empty for the other formats. AddrLen is the link address width in octets;
// zero means one, which is the width this layer used before two-octet addresses
// were expressible.
type Frame struct {
	Kind    Kind
	Ctrl    Ctrl
	Addr    uint16
	AddrLen int
	ASDU    []byte
}

// addrLen returns the width the frame is encoded with, rejecting a width the
// format does not have.
func (f Frame) addrLen() (int, error) {
	switch f.AddrLen {
	case 0, 1:
		return 1, nil
	case 2:
		return 2, nil
	}
	return 0, fmt.Errorf("%w: %d", ErrAddrWidth, f.AddrLen)
}

// addrOctets returns the link address field and rejects an address the width
// cannot carry, which is the guard the encoder would otherwise apply silently.
func (f Frame) addrOctets(n int) ([]byte, error) {
	if n == 1 {
		if f.Addr > 0xFF {
			return nil, fmt.Errorf("%w: %d does not fit one octet", ErrAddrOutOfRange, f.Addr)
		}
		return []byte{byte(f.Addr)}, nil
	}
	return []byte{byte(f.Addr >> 8), byte(f.Addr)}, nil
}

// BroadcastAddr returns the broadcast link address at the given width.
func BroadcastAddr(addrLen int) uint16 {
	if addrLen == 2 {
		return 0xFFFF
	}
	return AddrBroadcast
}

// Checksum returns the FT1.2 checksum: the sum of the control, address and
// ASDU octets modulo 256. Rating: (C + A + ASDU) mod 256 for variable frames,
// (C + A) mod 256 for fixed frames, i.e. asdu is nil there. addrLen is the width
// of the address field, one octet by default.
func Checksum(ctrl byte, addr uint16, addrLen int, asdu []byte) byte {
	if addrLen == 2 {
		return checksum(ctrl, []byte{byte(addr >> 8), byte(addr)}, asdu)
	}
	return checksum(ctrl, []byte{byte(addr)}, asdu)
}

// checksum sums the octets the frame puts on the wire.
func checksum(ctrl byte, addr []byte, asdu []byte) byte {
	sum := ctrl
	for _, b := range addr {
		sum += b // byte arithmetic wraps modulo 256
	}
	for _, b := range asdu {
		sum += b
	}
	return sum
}

// Encode returns the wire representation of the frame.
//
// The variable frame length octet counts the control octet, the address octets
// and the checksum octet, so L = len(ASDU) + 2 + AddrLen.
func (f Frame) Encode() ([]byte, error) {
	n, err := f.addrLen()
	if err != nil {
		return nil, err
	}
	addr, err := f.addrOctets(n)
	if err != nil {
		return nil, err
	}
	switch f.Kind {
	case KindSingle:
		return []byte{SingleOctet}, nil
	case KindFixed:
		buf := []byte{StartOctet, byte(f.Ctrl)}
		buf = append(buf, addr...)
		return append(buf, checksum(byte(f.Ctrl), addr, nil), EndOctet), nil
	case KindVariable:
		l := len(f.ASDU) + 2 + n
		if len(f.ASDU) == 0 {
			return nil, ErrEmptyVariableFrame
		}
		if l > 255 {
			return nil, fmt.Errorf("%w: %d octets of ASDU", ErrFrameTooLong, len(f.ASDU))
		}
		buf := make([]byte, 0, l+5)
		buf = append(buf, StartVarOctet, byte(l), byte(l), StartVarOctet, byte(f.Ctrl))
		buf = append(buf, addr...)
		buf = append(buf, f.ASDU...)
		return append(buf, checksum(byte(f.Ctrl), addr, f.ASDU), EndOctet), nil
	default:
		return nil, fmt.Errorf("ft12: unknown frame kind %d", uint8(f.Kind))
	}
}

// ReadFrame reads exactly one FT1.2 frame with a one-octet link address. A clean
// end of stream between frames yields io.EOF; a truncated frame yields
// io.ErrUnexpectedEOF.
func ReadFrame(r io.Reader) (Frame, error) { return ReadFrameWidth(r, 1) }

// ReadFrameWidth reads exactly one FT1.2 frame whose link address is addrLen
// octets wide. A frame is not self-describing in that field — a variable frame's
// length cannot tell the address octets from the ASDU — so the width is line
// configuration, which is what the profile carries.
func ReadFrameWidth(r io.Reader, addrLen int) (Frame, error) {
	if addrLen == 0 {
		addrLen = 1
	}
	if addrLen != 1 && addrLen != 2 {
		return Frame{}, fmt.Errorf("%w: %d", ErrAddrWidth, addrLen)
	}
	var head [1]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return Frame{}, err
	}
	switch head[0] {
	case SingleOctet:
		return Frame{Kind: KindSingle}, nil
	case StartOctet:
		return readFixed(r, addrLen)
	case StartVarOctet:
		return readVariable(r, addrLen)
	default:
		return Frame{}, fmt.Errorf("%w: %#02x", ErrBadStart, head[0])
	}
}

// readFull fills buf and reports a cut-off frame as io.ErrUnexpectedEOF, so a
// caller can tell "the line went quiet between frames" from "the line went
// quiet inside a frame".
func readFull(r io.Reader, buf []byte) error {
	if _, err := io.ReadFull(r, buf); err != nil {
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	return nil
}

func readFixed(r io.Reader, addrLen int) (Frame, error) {
	b := make([]byte, 2+addrLen+1) // C A... CS 16H
	if err := readFull(r, b); err != nil {
		return Frame{}, err
	}
	end := b[len(b)-1]
	if end != EndOctet {
		return Frame{}, fmt.Errorf("%w: %#02x", ErrBadEnd, end)
	}
	addr := decodeAddr(b[1:1+addrLen], addrLen)
	if want := checksum(b[0], b[1:1+addrLen], nil); b[len(b)-2] != want {
		return Frame{}, fmt.Errorf("%w: got %#02x want %#02x", ErrChecksum, b[len(b)-2], want)
	}
	return Frame{Kind: KindFixed, Ctrl: Ctrl(b[0]), Addr: addr, AddrLen: addrLen}, nil
}

func readVariable(r io.Reader, addrLen int) (Frame, error) {
	var l [2]byte // the length octet appears twice
	if err := readFull(r, l[:]); err != nil {
		return Frame{}, err
	}
	if l[0] != l[1] {
		return Frame{}, fmt.Errorf("%w: %d != %d", ErrBadLength, l[0], l[1])
	}
	// L counts the control, the address and the checksum octet. Anything shorter
	// cannot be a variable frame at this address width, which is the one place a
	// wrong width shows up as a named error rather than a checksum mismatch.
	if shortest := 2 + addrLen + 1; int(l[0]) < shortest {
		return Frame{}, fmt.Errorf("%w: L=%d for a %d-octet address", ErrBadLength, l[0], addrLen)
	}
	var start [1]byte
	if err := readFull(r, start[:]); err != nil {
		return Frame{}, err
	}
	if start[0] != StartVarOctet {
		return Frame{}, fmt.Errorf("%w: %#02x", ErrBadStart, start[0])
	}
	body := make([]byte, int(l[0])+1) // C A... ASDU CS 16H
	if err := readFull(r, body); err != nil {
		return Frame{}, err
	}
	end := body[len(body)-1]
	if end != EndOctet {
		return Frame{}, fmt.Errorf("%w: %#02x", ErrBadEnd, end)
	}
	asdu := body[1+addrLen : len(body)-2]
	if want := checksum(body[0], body[1:1+addrLen], asdu); body[len(body)-2] != want {
		return Frame{}, fmt.Errorf("%w: got %#02x want %#02x", ErrChecksum, body[len(body)-2], want)
	}
	return Frame{Kind: KindVariable, Ctrl: Ctrl(body[0]), Addr: decodeAddr(body[1:1+addrLen], addrLen), AddrLen: addrLen, ASDU: asdu}, nil
}

// decodeAddr assembles the link address from its octets, high octet first.
func decodeAddr(b []byte, addrLen int) uint16 {
	if addrLen == 2 {
		return uint16(b[0])<<8 | uint16(b[1])
	}
	return uint16(b[0])
}

// stateOf reads a link state from its atomic slot.
func stateOf(v *atomic.Uint32) link.State {
	switch n := v.Load(); n {
	case uint32(link.StateLinkUp):
		return link.StateLinkUp
	case uint32(link.StateTransfer):
		return link.StateTransfer
	default:
		return link.StateDown
	}
}

// MaxFrameLen returns the longest frame the given baud rate allows: 60 octets
// at 300 bps, 100 at 600 bps, 200 at 1200 bps and 255 above that.
func MaxFrameLen(baud int) int {
	switch {
	case baud <= 0:
		return 255
	case baud <= 300:
		return 60
	case baud <= 600:
		return 100
	case baud <= 1200:
		return 200
	default:
		return 255
	}
}
