package capture

import (
	"fmt"
	"time"

	"github.com/gythialy/go60870/iec"
)

// MaxPDU is the largest protocol data unit the ring carries. The IEC
// 60870-5-104 APCI length field is one octet, so no frame is longer than 255
// bytes; longer input is recorded truncated and flagged.
const MaxPDU = 255

// Direction is the sense of a recorded frame relative to the local link.
type Direction uint8

// Frame directions. The zero value is invalid so a decoded record can never be
// mistaken for a real direction.
const (
	// DirIn is a frame received from the peer.
	DirIn Direction = iota + 1
	// DirOut is a frame sent to the peer.
	DirOut
)

// Valid reports whether d is a known direction.
func (d Direction) Valid() bool { return d == DirIn || d == DirOut }

// String returns "in" or "out".
func (d Direction) String() string {
	switch d {
	case DirIn:
		return "in"
	case DirOut:
		return "out"
	default:
		return fmt.Sprintf("dir(%d)", uint8(d))
	}
}

// Flags is the per-record status bit set.
type Flags uint8

// Record status bits.
const (
	// FlagTruncated marks a frame longer than MaxPDU that was stored with its
	// leading MaxPDU octets only. The flag keeps the frame visible instead of
	// dropping it: an over-long dump is still evidence of what was on the wire.
	FlagTruncated Flags = 1 << iota
)

// String renders the flags as a comma-separated list, or "ok" when none is set.
func (f Flags) String() string {
	if f == 0 {
		return "ok"
	}
	s := ""
	if f&FlagTruncated != 0 {
		s = "truncated"
	}
	if s == "" {
		return fmt.Sprintf("flags(%d)", uint8(f))
	}
	return s
}

// Entry is one captured frame: the wire bytes plus the metadata needed to place
// them in time and on a link.
//
// PDU ownership depends on where the Entry came from. A Sink receives an Entry
// whose PDU aliases ring storage that is reused as soon as Write returns, so a
// sink that keeps the bytes must copy them. Player yields an Entry the caller
// owns.
type Entry struct {
	// Seq numbers retained frames, starting at one and increasing in drain
	// order. Frames dropped before they could be buffered consume no number, so
	// a sequence has no gaps.
	Seq uint64
	// Time is when the frame crossed the wire boundary.
	Time time.Time
	// Dir is the direction of the frame.
	Dir Direction
	// LinkAddr is the link address; on IEC 104, where there is none, it is the
	// plane or session identity supplied by the caller.
	LinkAddr uint16
	// Flags carries the record status bits.
	Flags Flags
	// PDU is the raw protocol data unit, wire bytes unchanged, so frames that
	// fail to decode are still recorded.
	PDU []byte
}

// Metadata describes one recording session: what was recorded, on which link,
// and with which profile. It is stored in the file header, so a record is
// self-describing: the header alone is enough to decode the payloads.
type Metadata struct {
	// Proto names the protocol, for example "iec104" or "iec101".
	Proto string
	// Profile names the parameter set, for example "IEC 60870-5-104".
	Profile string
	// LinkName is a human-readable link identity, for example "master-a".
	LinkName string
	// LinkAddr is the link address recorded with frames whose caller does not
	// supply one.
	LinkAddr uint16
	// LinkAddrLen is the FT1.2 link address width in octets, used by the trace
	// renderer to find the ASDU inside a -101 frame. Zero means "not applicable".
	LinkAddrLen int
	// Fields are the ASDU header widths used to decode the recorded payloads.
	Fields iec.FieldLengths
}
