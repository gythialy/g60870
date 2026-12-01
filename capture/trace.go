package capture

import (
	"fmt"
	"io"
	"strconv"

	"github.com/gythialy/go60870/iec"
)

// TraceOptions configures a Trace.
type TraceOptions struct {
	// Layout is the timestamp layout in UTC; empty means
	// "2006-01-02T15:04:05.000000Z".
	Layout string
	// Fields are the ASDU header widths used when the recorder does not supply
	// metadata; zero means the IEC 104 default of 2/2/3.
	Fields iec.FieldLengths
	// HexLimit caps how many payload octets a line prints; zero prints all.
	HexLimit int
}

// Trace is a Sink that renders one text line per record: timestamp, direction,
// sequence, link, decoded type and IOA list when the payload decodes, and the
// raw octets always.
//
// The io.Writer is written from the recorder's sink goroutine, so a slow terminal
// costs dropped lines and never stalls the link.
type Trace struct {
	w    io.Writer
	opts TraceOptions
	md   Metadata
	line []byte
}

// NewTrace returns a text sink writing to w.
func NewTrace(w io.Writer, opts TraceOptions) *Trace {
	if opts.Layout == "" {
		opts.Layout = "2006-01-02T15:04:05.000000Z"
	}
	return &Trace{w: w, opts: opts}
}

// Start records the field widths the recording was made with.
func (t *Trace) Start(md Metadata) error {
	t.md = md
	return nil
}

// Write renders one line. It never closes the writer it was given.
func (t *Trace) Write(e Entry) error {
	b := t.line[:0]
	b = e.Time.UTC().AppendFormat(b, t.opts.Layout)
	b = append(b, ' ')
	b = append(b, dirTag(e.Dir)...)
	b = append(b, " #"...)
	b = strconv.AppendUint(b, e.Seq, 10)
	b = append(b, " link="...)
	b = strconv.AppendUint(b, uint64(e.LinkAddr), 10)
	b = append(b, ' ')
	b = t.describe(b, e.PDU)
	if e.Flags&FlagTruncated != 0 {
		b = append(b, " !truncated"...)
	}
	b = append(b, " | "...)
	b = appendHex(b, e.PDU, t.opts.HexLimit)
	b = append(b, '\n')
	t.line = b
	_, err := t.w.Write(b)
	return err
}

// Close does nothing: the writer belongs to the caller.
func (t *Trace) Close() error { return nil }

// describe renders the protocol summary of one frame.
func (t *Trace) describe(dst, pdu []byte) []byte {
	switch {
	case looksLike104(pdu):
		return t.describe104(dst, pdu)
	case looksLikeFT12(pdu):
		// FT1.2 variable frame: 68 L L 68 C A [ASDU] CS 16, so the ASDU starts
		// after the one-octet control field and the link address.
		start := 5 + t.linkAddrLen()
		if start < len(pdu) {
			return t.describeASDU(dst, pdu[start:])
		}
		return append(dst, "ft12 frame"...)
	case len(pdu) == 1:
		// FT1.2 single-character acknowledgement.
		return append(dst, "ft12 single"...)
	}
	return t.describeASDU(dst, pdu)
}

// describe104 renders the APCI header and, when present, the ASDU.
func (t *Trace) describe104(dst, pdu []byte) []byte {
	ctrl := pdu[2:6]
	switch {
	case ctrl[0]&0x01 == 0:
		ns := uint16(ctrl[0]>>1) | uint16(ctrl[1])<<7
		nr := uint16(ctrl[2]>>1) | uint16(ctrl[3])<<7
		dst = fmt.Appendf(dst, "I(ns=%d,nr=%d) ", ns, nr)
		return t.describeASDU(dst, pdu[6:])
	case ctrl[0]&0x03 == 0x01:
		nr := uint16(ctrl[2]>>1) | uint16(ctrl[3])<<7
		return fmt.Appendf(dst, "S(nr=%d)", nr)
	default:
		return append(dst, uFrameName(ctrl[0])...)
	}
}

// describeASDU renders type, cause, common address and the IOA list.
func (t *Trace) describeASDU(dst, asdu []byte) []byte {
	a, err := iec.Decode(asdu, t.fields())
	if err != nil {
		return fmt.Appendf(dst, "undecodable(%d octets)", len(asdu))
	}
	dst = append(dst, a.Type.String()...)
	dst = fmt.Appendf(dst, " cot=%s ca=%d ioa=[", a.Cause, a.CA)
	for i, o := range a.Objects {
		if i > 0 {
			dst = append(dst, ' ')
		}
		dst = strconv.AppendUint(dst, uint64(o.Addr()), 10)
	}
	return append(dst, ']')
}

// fields reports the ASDU widths: the recording's when known, the configured
// default otherwise.
func (t *Trace) fields() iec.FieldLengths {
	if t.md.Fields.Valid() {
		return t.md.Fields
	}
	if t.opts.Fields.Valid() {
		return t.opts.Fields
	}
	return iec.IEC104Fields()
}

// linkAddrLen reports the FT1.2 link address width in octets.
func (t *Trace) linkAddrLen() int {
	if t.md.LinkAddrLen == 1 || t.md.LinkAddrLen == 2 {
		return t.md.LinkAddrLen
	}
	return 1
}

// looksLike104 reports whether pdu is an IEC 104 APDU: a 0x68 start octet whose
// length octet accounts for the whole frame.
func looksLike104(pdu []byte) bool {
	return len(pdu) >= 6 && pdu[0] == 0x68 && int(pdu[1])+2 == len(pdu)
}

// looksLikeFT12 reports whether pdu is an IEC 101 variable frame.
func looksLikeFT12(pdu []byte) bool {
	return len(pdu) >= 5 && pdu[0] == 0x68 && pdu[1] == pdu[2] && pdu[3] == 0x68
}

// uFrameName names an APCI U-format control octet.
func uFrameName(c uint8) string {
	switch c {
	case 0x07:
		return "STARTDT act"
	case 0x0b:
		return "STARTDT con"
	case 0x13:
		return "STOPDT act"
	case 0x23:
		return "STOPDT con"
	case 0x43:
		return "TESTFR act"
	case 0x83:
		return "TESTFR con"
	default:
		return fmt.Sprintf("U(0x%02x)", c)
	}
}

// dirTag renders the direction in a fixed two-to-three column field.
func dirTag(d Direction) string {
	switch d {
	case DirIn:
		return "in "
	case DirOut:
		return "out"
	default:
		return "?  "
	}
}

// appendHex renders at most limit octets of p as space-separated lowercase hex.
func appendHex(dst, p []byte, limit int) []byte {
	n := len(p)
	if limit > 0 && n > limit {
		n = limit
	}
	for i, v := range p[:n] {
		if i > 0 {
			dst = append(dst, ' ')
		}
		dst = append(dst, hexDigits[v>>4], hexDigits[v&0x0f])
	}
	if n < len(p) {
		dst = append(dst, " .."...)
	}
	return dst
}

const hexDigits = "0123456789abcdef"
