package apci

import (
	"bufio"
	"fmt"
	"io"
)

// APCI frame constants (IEC 60870-5-104 §5.1).
const (
	// StartOctet begins every APCI frame.
	StartOctet byte = 0x68
	// MinLen is the smallest value of the APCI length field: four control
	// octets and no ASDU.
	MinLen = 4
	// MaxLen is the largest value of the APCI length field.
	MaxLen = 253
	// CtrlLen is the number of control octets that follow the length field.
	CtrlLen = 4
	// MaxFrame is the largest complete frame including start and length octets.
	MaxFrame = 2 + MaxLen
	// MaxASDU is the largest ASDU an I frame can carry.
	MaxASDU = MaxLen - CtrlLen
	// SeqModulo is the sequence number modulus: 15 bits.
	SeqModulo = 32768
	// cotUnknownType is the cause of transmission "unknown type identification".
	cotUnknownType uint8 = 44
)

// Format is the APCI frame format, selected by the low bits of the first
// control octet.
type Format uint8

// Frame formats.
const (
	// FormatI carries sequence numbers and an ASDU.
	FormatI Format = iota
	// FormatS acknowledges received I frames and carries nothing else.
	FormatS
	// FormatU carries an unnumbered control function.
	FormatU
)

// String implements fmt.Stringer.
func (f Format) String() string {
	switch f {
	case FormatI:
		return "I"
	case FormatS:
		return "S"
	case FormatU:
		return "U"
	}
	return fmt.Sprintf("Format(%d)", uint8(f))
}

// UFunc is an unnumbered control function (STARTDT, STOPDT, TESTFR).
type UFunc uint8

// The six U functions of IEC 60870-5-104: activation and confirmation for each
// of STARTDT, STOPDT and TESTFR.
const (
	StartDTAct UFunc = 0x07
	StartDTCon UFunc = 0x0B
	StopDTAct  UFunc = 0x13
	StopDTCon  UFunc = 0x23
	TestFRAct  UFunc = 0x43
	TestFRCon  UFunc = 0x83
)

// Valid reports whether f is one of the six standard U functions.
func (f UFunc) Valid() bool {
	switch f {
	case StartDTAct, StartDTCon, StopDTAct, StopDTCon, TestFRAct, TestFRCon:
		return true
	}
	return false
}

// String implements fmt.Stringer.
func (f UFunc) String() string {
	switch f {
	case StartDTAct:
		return "STARTDT act"
	case StartDTCon:
		return "STARTDT con"
	case StopDTAct:
		return "STOPDT act"
	case StopDTCon:
		return "STOPDT con"
	case TestFRAct:
		return "TESTFR act"
	case TestFRCon:
		return "TESTFR con"
	}
	return fmt.Sprintf("U(0x%02x)", uint8(f))
}

// Frame is one APCI frame. Format selects which fields carry information: an I
// frame uses Send, Recv and ASDU, an S frame uses Recv, a U frame uses U.
type Frame struct {
	Format Format
	Send   uint16 // N(S), I frames only
	Recv   uint16 // N(R), I and S frames
	U      UFunc  // U frames only
	ASDU   []byte // I frames only, not copied
}

// IFrame builds an I frame.
func IFrame(ns, nr uint16, asdu []byte) Frame {
	return Frame{Format: FormatI, Send: ns, Recv: nr, ASDU: asdu}
}

// SFrame builds an acknowledgement for everything up to nr.
func SFrame(nr uint16) Frame {
	return Frame{Format: FormatS, Recv: nr}
}

// UFrame builds an unnumbered control frame.
func UFrame(f UFunc) Frame {
	return Frame{Format: FormatU, U: f}
}

// Len reports the value of the APCI length field.
func (f Frame) Len() int {
	if f.Format == FormatI {
		return CtrlLen + len(f.ASDU)
	}
	return CtrlLen
}

// String implements fmt.Stringer.
func (f Frame) String() string {
	switch f.Format {
	case FormatI:
		return fmt.Sprintf("I(ns=%d nr=%d asdu=%d B)", f.Send, f.Recv, len(f.ASDU))
	case FormatS:
		return fmt.Sprintf("S(nr=%d)", f.Recv)
	default:
		return f.U.String()
	}
}

// Encode returns the wire encoding of f.
func (f Frame) Encode() ([]byte, error) {
	return f.AppendTo(make([]byte, 0, 2+MaxLen))
}

// AppendTo appends the wire encoding of f to dst.
func (f Frame) AppendTo(dst []byte) ([]byte, error) {
	switch f.Format {
	case FormatI:
		if f.Send >= SeqModulo || f.Recv >= SeqModulo {
			return nil, &ProtocolError{Fault: faultSequence,
				Detail: fmt.Sprintf("ns=%d nr=%d", f.Send, f.Recv)}
		}
		if len(f.ASDU) > MaxASDU {
			return nil, &ProtocolError{Fault: faultBadLength,
				Detail: fmt.Sprintf("asdu of %d bytes", len(f.ASDU))}
		}
		dst = append(dst, StartOctet, byte(CtrlLen+len(f.ASDU)))
		dst = append(dst, byte(f.Send<<1), byte(f.Send>>7), byte(f.Recv<<1), byte(f.Recv>>7))
		return append(dst, f.ASDU...), nil
	case FormatS:
		if f.Recv >= SeqModulo {
			return nil, &ProtocolError{Fault: faultSequence, Detail: fmt.Sprintf("nr=%d", f.Recv)}
		}
		dst = append(dst, StartOctet, CtrlLen, 0x01, 0x00, byte(f.Recv<<1), byte(f.Recv>>7))
		return dst, nil
	case FormatU:
		if !f.U.Valid() {
			return nil, &ProtocolError{Fault: faultFormat, Detail: fmt.Sprintf("U function 0x%02x", uint8(f.U))}
		}
		dst = append(dst, StartOctet, CtrlLen, byte(f.U), 0x00, 0x00, 0x00)
		return dst, nil
	}
	return nil, &ProtocolError{Fault: faultFormat, Detail: fmt.Sprintf("format %d", uint8(f.Format))}
}

// Parse decodes one frame from the head of b and reports how many bytes it
// consumed. Trailing bytes are ignored and the ASDU of an I frame aliases b.
func Parse(b []byte) (Frame, int, error) {
	if len(b) < 2 {
		return Frame{}, 0, &ProtocolError{Fault: faultShortFrame, Detail: fmt.Sprintf("%d bytes", len(b))}
	}
	if b[0] != StartOctet {
		return Frame{}, 0, &ProtocolError{Fault: faultFormat, Detail: fmt.Sprintf("start octet 0x%02x", b[0])}
	}
	l := int(b[1])
	if l < MinLen || l > MaxLen {
		return Frame{}, 0, &ProtocolError{Fault: faultBadLength, Detail: fmt.Sprintf("length %d", l)}
	}
	n := 2 + l
	if len(b) < n {
		return Frame{}, 0, &ProtocolError{Fault: faultShortFrame, Detail: fmt.Sprintf("%d of %d bytes", len(b), n)}
	}
	c1, c2, c3, c4 := b[2], b[3], b[4], b[5]
	if c3&0x01 != 0 {
		// Bit 1 of the third control octet is reserved: N(R) starts at bit 2.
		return Frame{}, 0, &ProtocolError{Fault: faultFormat, Detail: fmt.Sprintf("reserved bit in %02x", c3)}
	}
	switch {
	case c1&0x01 == 0: // I: bit 1 of the first control octet is 0
		return Frame{
			Format: FormatI,
			Send:   uint16(c1>>1) | uint16(c2)<<7,
			Recv:   uint16(c3>>1) | uint16(c4)<<7,
			ASDU:   b[6:n],
		}, n, nil
	case c1&0x03 == 0x01: // S: bits 1-2 are 01
		if c1 != 0x01 || c2 != 0x00 {
			return Frame{}, 0, &ProtocolError{Fault: faultFormat,
				Detail: fmt.Sprintf("S control %02x %02x", c1, c2)}
		}
		if l != CtrlLen {
			return Frame{}, 0, &ProtocolError{Fault: faultBadLength, Detail: fmt.Sprintf("S frame length %d", l)}
		}
		return Frame{Format: FormatS, Recv: uint16(c3>>1) | uint16(c4)<<7}, n, nil
	default: // U: bits 1-2 are 11
		if c2 != 0x00 || c3 != 0x00 || c4 != 0x00 {
			return Frame{}, 0, &ProtocolError{Fault: faultFormat,
				Detail: fmt.Sprintf("U control %02x %02x %02x", c2, c3, c4)}
		}
		if l != CtrlLen {
			return Frame{}, 0, &ProtocolError{Fault: faultBadLength, Detail: fmt.Sprintf("U frame length %d", l)}
		}
		u := UFunc(c1)
		if !u.Valid() {
			return Frame{}, 0, &ProtocolError{Fault: faultFormat, Detail: fmt.Sprintf("U function 0x%02x", c1)}
		}
		return Frame{Format: FormatU, U: u}, n, nil
	}
}

// Reader decodes APCI frames from a byte stream. Bytes ahead of a start octet
// are skipped and counted, which resynchronises a stream after corruption.
type Reader struct {
	br    *bufio.Reader
	buf   [MaxFrame]byte
	n     int // octets of the last frame held in buf
	skips uint64
}

// NewReader wraps r. Reads are buffered; the size is one maximum frame.
func NewReader(r io.Reader) *Reader {
	return &Reader{br: bufio.NewReaderSize(r, MaxFrame)}
}

// Read returns the next frame. The ASDU of an I frame aliases an internal buffer
// and is valid only until the next call.
func (r *Reader) Read() (Frame, error) {
	r.n = 0
	for {
		b, err := r.br.ReadByte()
		if err != nil {
			return Frame{}, err
		}
		if b == StartOctet {
			break
		}
		r.skips++
	}
	l, err := r.br.ReadByte()
	if err != nil {
		return Frame{}, truncated(err)
	}
	if int(l) < MinLen || int(l) > MaxLen {
		return Frame{}, &ProtocolError{Fault: faultBadLength, Detail: fmt.Sprintf("length %d", l)}
	}
	n := 2 + int(l)
	r.buf[0], r.buf[1] = StartOctet, l
	if _, err := io.ReadFull(r.br, r.buf[2:n]); err != nil {
		return Frame{}, truncated(err)
	}
	r.n = n
	f, _, err := Parse(r.buf[:n])
	return f, err
}

// Raw returns the wire octets of the frame the last Read consumed, including a
// frame that was read whole but rejected by Parse. It is empty when the stream
// ended or broke inside a frame, and it aliases the reader buffer, so it is
// valid only until the next Read.
func (r *Reader) Raw() []byte { return r.buf[:r.n] }

// Skips reports how many bytes were discarded while resynchronising. The reader
// goroutine of a session owns the counter and folds it into link.Stats.Resync.
func (r *Reader) Skips() uint64 { return r.skips }

// truncated turns a clean EOF inside a frame into io.ErrUnexpectedEOF.
func truncated(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// seqNext advances a sequence number modulo SeqModulo.
func seqNext(n uint16) uint16 { return (n + 1) % SeqModulo }

// seqDiff returns a-b modulo SeqModulo as a signed distance in [-16384, 16384],
// so window arithmetic does not need special cases around the wrap.
func seqDiff(a, b uint16) int {
	d := (int(a) - int(b)) % SeqModulo
	switch {
	case d > SeqModulo/2:
		d -= SeqModulo
	case d < -SeqModulo/2:
		d += SeqModulo
	}
	return d
}

// standardTypeRanges lists the type identifiers defined by IEC 60870-5-101/-104
// as inclusive [low, high] pairs.
var standardTypeRanges = [...][2]uint8{
	{1, 21}, {30, 40}, {45, 51}, {58, 64}, {70, 70}, {100, 107}, {110, 113}, {120, 127},
}

// KnownType reports whether id is a type identifier defined by the standard.
// Private and extension ranges report false: the link layer carries opaque
// bytes and cannot know what a peer registered above this layer.
func KnownType(id uint8) bool {
	for _, r := range standardTypeRanges {
		if id >= r[0] && id <= r[1] {
			return true
		}
	}
	return false
}
