// Package trace turns one wire frame into a layered, offset-addressed field
// list for a protocol inspector. It is read-only and does not change the
// codec: the ASDU is decoded first with iec.Decode, then the same octets are
// walked to attach offsets and raw bytes to each field.
package trace

import (
	"bytes"
	"fmt"

	"github.com/gythialy/g60870/apci"
	"github.com/gythialy/g60870/ft12"
	"github.com/gythialy/g60870/iec"
)

// Protocol selects the link layer framing.
type Protocol uint8

// Link protocols.
const (
	Proto104 Protocol = iota
	Proto101
)

// Layer names one level of the frame.
type Layer string

// Trace layers, outermost first.
const (
	LayerAPCI   Layer = "apci"
	LayerFT12   Layer = "ft12"
	LayerASDU   Layer = "asdu"
	LayerObject Layer = "object"
	LayerElem   Layer = "element"
)

// Field is one decoded field with its absolute position in the frame.
type Field struct {
	Layer  Layer
	Name   string
	Offset int
	Length int
	Raw    []byte
	Value  string
}

// Frame traces one complete frame. A malformed frame returns the fields parsed
// so far together with the error; the fields always cover the input exactly.
func Frame(pdu []byte, proto Protocol, fl iec.FieldLengths) ([]Field, error) {
	if fl == (iec.FieldLengths{}) {
		fl = iec.IEC104Fields()
	}
	switch proto {
	case Proto104:
		return trace104(pdu, fl)
	case Proto101:
		return trace101(pdu, fl)
	default:
		return nil, fmt.Errorf("trace: unknown protocol %d", proto)
	}
}

func trace104(pdu []byte, fl iec.FieldLengths) ([]Field, error) {
	f, n, err := apci.Parse(pdu)
	if err != nil {
		return nil, err
	}
	fields := []Field{
		{Layer: LayerAPCI, Name: "start", Offset: 0, Length: 1, Raw: pdu[0:1], Value: fmt.Sprintf("%#02x", pdu[0])},
		{Layer: LayerAPCI, Name: "length", Offset: 1, Length: 1, Raw: pdu[1:2], Value: fmt.Sprintf("%d", pdu[1])},
		{Layer: LayerAPCI, Name: "control", Offset: 2, Length: 4, Raw: pdu[2:6], Value: f.Format.String()},
	}
	if f.Format != apci.FormatI {
		return fields, nil
	}
	asdu, err := traceASDU(pdu[6:n], 6, fl)
	fields = append(fields, asdu...)
	return fields, err
}

func trace101(pdu []byte, fl iec.FieldLengths) ([]Field, error) {
	r := bytes.NewReader(pdu)
	f, err := ft12.ReadFrame(r)
	if err != nil {
		return nil, err
	}
	n := len(pdu) - r.Len()
	switch f.Kind {
	case ft12.KindSingle:
		return []Field{{Layer: LayerFT12, Name: "single", Offset: 0, Length: 1, Raw: pdu[:1], Value: fmt.Sprintf("%#02x", pdu[0])}}, nil
	case ft12.KindFixed:
		return []Field{
			{Layer: LayerFT12, Name: "start", Offset: 0, Length: 1, Raw: pdu[0:1], Value: fmt.Sprintf("%#02x", pdu[0])},
			{Layer: LayerFT12, Name: "control", Offset: 1, Length: 1, Raw: pdu[1:2], Value: fmt.Sprintf("%#02x", pdu[1])},
			{Layer: LayerFT12, Name: "address", Offset: 2, Length: 1, Raw: pdu[2:3], Value: fmt.Sprintf("%d", pdu[2])},
			{Layer: LayerFT12, Name: "checksum", Offset: 3, Length: 1, Raw: pdu[3:4], Value: fmt.Sprintf("%#02x", pdu[3])},
			{Layer: LayerFT12, Name: "end", Offset: 4, Length: 1, Raw: pdu[4:5], Value: fmt.Sprintf("%#02x", pdu[4])},
		}, nil
	}
	fields := []Field{
		{Layer: LayerFT12, Name: "start", Offset: 0, Length: 1, Raw: pdu[0:1], Value: fmt.Sprintf("%#02x", pdu[0])},
		{Layer: LayerFT12, Name: "length", Offset: 1, Length: 1, Raw: pdu[1:2], Value: fmt.Sprintf("%d", pdu[1])},
		{Layer: LayerFT12, Name: "length repeat", Offset: 2, Length: 1, Raw: pdu[2:3], Value: fmt.Sprintf("%d", pdu[2])},
		{Layer: LayerFT12, Name: "start repeat", Offset: 3, Length: 1, Raw: pdu[3:4], Value: fmt.Sprintf("%#02x", pdu[3])},
		{Layer: LayerFT12, Name: "control", Offset: 4, Length: 1, Raw: pdu[4:5], Value: fmt.Sprintf("%#02x", pdu[4])},
		{Layer: LayerFT12, Name: "address", Offset: 5, Length: 1, Raw: pdu[5:6], Value: fmt.Sprintf("%d", pdu[5])},
	}
	asdu, err := traceASDU(pdu[6:n-2], 6, fl)
	fields = append(fields, asdu...)
	fields = append(fields,
		Field{Layer: LayerFT12, Name: "checksum", Offset: n - 2, Length: 1, Raw: pdu[n-2 : n-1], Value: fmt.Sprintf("%#02x", pdu[n-2])},
		Field{Layer: LayerFT12, Name: "end", Offset: n - 1, Length: 1, Raw: pdu[n-1 : n], Value: fmt.Sprintf("%#02x", pdu[n-1])},
	)
	return fields, err
}

// traceASDU walks an ASDU that starts at base. The header layout is validated
// by iec.Decode before any offset is computed.
func traceASDU(b []byte, base int, fl iec.FieldLengths) ([]Field, error) {
	if _, err := iec.Decode(b, fl); err != nil {
		return nil, err
	}
	fields := []Field{
		{Layer: LayerASDU, Name: "type", Offset: base, Length: 1, Raw: b[0:1], Value: iec.TypeID(b[0]).String()},
		{Layer: LayerASDU, Name: "count", Offset: base + 1, Length: 1, Raw: b[1:2], Value: fmt.Sprintf("%d", b[1]&0x7f)},
		{Layer: LayerASDU, Name: "cause", Offset: base + 2, Length: 1, Raw: b[2:3], Value: iec.CauseFrom(b[2]).String()},
	}
	i := 3
	if fl.COT == 2 {
		fields = append(fields, Field{Layer: LayerASDU, Name: "originator", Offset: base + i, Length: 1, Raw: b[i : i+1], Value: fmt.Sprintf("%d", b[i])})
		i++
	}
	fields = append(fields, Field{Layer: LayerASDU, Name: "common address", Offset: base + i, Length: fl.CA, Raw: b[i : i+fl.CA], Value: fmt.Sprintf("%d", caValue(b[i:i+fl.CA]))})
	i += fl.CA

	n := int(b[1] & 0x7f)
	if n == 0 {
		return fields, nil
	}
	payload := b[i:]
	typ := iec.TypeID(b[0])
	if typ.Category() == iec.CatFile || len(payload) < n*fl.IOA {
		fields = append(fields, Field{Layer: LayerObject, Name: "payload", Offset: base + i, Length: len(payload), Raw: payload, Value: fmt.Sprintf("%d octets", len(payload))})
		return fields, nil
	}
	sq := b[1]&0x80 != 0
	elem := (len(payload) - fl.IOA) / n
	if !sq {
		elem = (len(payload) / n) - fl.IOA
	}
	if elem < 0 {
		return fields, fmt.Errorf("trace: negative element size")
	}
	off := i
	for k := 0; k < n; k++ {
		if !sq || k == 0 {
			fields = append(fields, Field{Layer: LayerObject, Name: "information object address", Offset: base + off, Length: fl.IOA, Raw: b[off : off+fl.IOA], Value: fmt.Sprintf("%d", caValue(b[off:off+fl.IOA]))})
			off += fl.IOA
		}
		fields = append(fields, Field{Layer: LayerElem, Name: "information element", Offset: base + off, Length: elem, Raw: b[off : off+elem], Value: fmt.Sprintf("% x", b[off:off+elem])})
		off += elem
	}
	return fields, nil
}

func caValue(b []byte) uint32 {
	var v uint32
	for i := len(b) - 1; i >= 0; i-- {
		v = v<<8 | uint32(b[i])
	}
	return v
}
