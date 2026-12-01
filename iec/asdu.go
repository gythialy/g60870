package iec

import (
	"encoding/binary"
	"fmt"
	"math"
	"time"
)

// ASDU is one application service data unit.
type ASDU struct {
	Type    TypeID
	Cause   Cause
	OA      uint8
	CA      uint16
	SQ      bool
	Objects []Object
}

const maxObjects = 127

// Encode serialises the ASDU into a fresh buffer.
func (a *ASDU) Encode(fl FieldLengths) ([]byte, error) {
	return a.AppendTo(make([]byte, 0, 255), fl)
}

// AppendTo serialises into dst, reusing its capacity.
func (a *ASDU) AppendTo(dst []byte, fl FieldLengths) ([]byte, error) {
	if err := fl.Validate(); err != nil {
		return nil, err
	}
	if len(a.Objects) > maxObjects {
		return nil, fmt.Errorf("%w: %d", ErrTooMany, len(a.Objects))
	}
	if a.Type.IsCommand() && (len(a.Objects) != 1 || a.SQ) {
		return nil, fmt.Errorf("%w: command type %s needs exactly one object and no sequence", ErrNotPermitted, a.Type)
	}
	if requiresTag(a.Type) {
		for _, o := range a.Objects {
			if TagOf(o) == nil {
				return nil, fmt.Errorf("%w: type %s requires a time tag", ErrBadLength, a.Type)
			}
		}
	}
	if a.SQ && len(a.Objects) > 1 {
		for i := 1; i < len(a.Objects); i++ {
			if a.Objects[i].Addr() != a.Objects[i-1].Addr()+1 {
				return nil, fmt.Errorf("%w: objects %d and %d", ErrSequenceAddr, a.Objects[i-1].Addr(), a.Objects[i].Addr())
			}
		}
	}

	if a.Type >= 128 {
		if c, ok := lookup(a.Type); ok {
			return a.appendRegistered(dst, fl, c)
		}
	}

	e := &Encoder{b: dst[:0]}
	e.U8(uint8(a.Type))
	n := len(a.Objects)
	if a.SQ {
		e.U8(uint8(n) | 0x80)
	} else {
		e.U8(uint8(n))
	}
	e.U8(a.Cause.Byte())
	if fl.COT == 2 {
		e.U8(a.OA)
	}
	e.U8(uint8(a.CA))
	if fl.CA == 2 {
		e.U8(uint8(a.CA >> 8))
	}

	if a.SQ && n > 0 {
		writeIOA(e, a.Objects[0].Addr(), fl.IOA)
	}
	for _, o := range a.Objects {
		if !a.SQ {
			writeIOA(e, o.Addr(), fl.IOA)
		}
		if err := encodeValue(e, a.Type, o); err != nil {
			return nil, err
		}
	}
	return e.Bytes(), nil
}

// Decode parses one ASDU from b.
func Decode(b []byte, fl FieldLengths) (*ASDU, error) {
	return DecodeInto(&ASDU{}, nil, b, fl)
}

// DecodeInto parses into dst and reuses buf for the object slice when it has
// enough capacity.
func DecodeInto(dst *ASDU, buf []Object, b []byte, fl FieldLengths) (*ASDU, error) {
	if err := fl.Validate(); err != nil {
		return nil, err
	}
	if len(b) > 0 && TypeID(b[0]) >= 128 {
		if c, ok := lookup(TypeID(b[0])); ok {
			return decodeRegistered(dst, buf, b, fl, c)
		}
	}

	d := &Decoder{b: b}

	t := TypeID(d.U8())
	vsq := d.U8()
	cause := CauseFrom(d.U8())
	var oa uint8
	if fl.COT == 2 {
		oa = d.U8()
	}
	ca := uint16(d.U8())
	if fl.CA == 2 {
		ca |= uint16(d.U8()) << 8
	}

	sq := vsq&0x80 != 0
	n := int(vsq & 0x7f)
	if t.IsCommand() && (n != 1 || sq) {
		return nil, fmt.Errorf("%w: command type %s declares n=%d sq=%v", ErrNotPermitted, t, n, sq)
	}

	objects := buf[:0]
	if cap(objects) < n {
		objects = make([]Object, 0, n)
	}
	switch {
	case t >= 128:
		// Private type without a codec: IOA followed by an opaque payload.
		addr := readIOA(d, fl.IOA)
		rest := make([]byte, d.Remaining())
		copy(rest, d.Bytes(d.Remaining()))
		objects = append(objects, &Raw{IOA: addr, Type: t, Data: rest})
	case t.Category() == CatFile:
		addr := readIOA(d, fl.IOA)
		rest := make([]byte, d.Remaining())
		copy(rest, d.Bytes(d.Remaining()))
		objects = append(objects, &File{IOA: addr, Data: rest})
	case sq:
		if n > 0 {
			base := readIOA(d, fl.IOA)
			for i := 0; i < n; i++ {
				o, err := decodeValue(d, t, base+uint32(i))
				if err != nil {
					return nil, err
				}
				objects = append(objects, o)
			}
		}
	default:
		for i := 0; i < n; i++ {
			addr := readIOA(d, fl.IOA)
			o, err := decodeValue(d, t, addr)
			if err != nil {
				return nil, err
			}
			objects = append(objects, o)
		}
	}
	if err := d.Err(); err != nil {
		return nil, &ProtocolError{Layer: "asdu", Fault: "short frame", Type: t, Detail: err.Error()}
	}

	dst.Type, dst.Cause, dst.OA, dst.CA, dst.SQ, dst.Objects = t, cause, oa, ca, sq, objects
	return dst, nil
}

func readIOA(d *Decoder, n int) uint32 {
	switch n {
	case 1:
		return uint32(d.U8())
	case 2:
		return uint32(d.U16())
	default:
		return d.U24()
	}
}

func writeIOA(e *Encoder, v uint32, n int) {
	switch n {
	case 1:
		e.U8(uint8(v))
	case 2:
		e.U16(uint16(v))
	default:
		e.U24(v)
	}
}

func decodeValue(d *Decoder, t TypeID, addr uint32) (Object, error) {
	switch t {
	case MSPNA1:
		return &SinglePoint{IOA: addr, Val: d.U8()&0x01 != 0, Q: QualityFrom(d.b[d.i-1])}, nil
	case MSPTA1:
		siq := d.U8()
		return &SinglePoint{IOA: addr, Val: siq&0x01 != 0, Q: QualityFrom(siq), T: decodeCP24ToT(d)}, nil
	case MSPTB1:
		siq := d.U8()
		return &SinglePoint{IOA: addr, Val: siq&0x01 != 0, Q: QualityFrom(siq), T: decodeCP56Ptr(d)}, nil
	case MDPNA1:
		diq := d.U8()
		return &DoublePoint{IOA: addr, Val: diq & 0x03, Q: QualityFrom(diq)}, nil
	case MDPTA1:
		diq := d.U8()
		return &DoublePoint{IOA: addr, Val: diq & 0x03, Q: QualityFrom(diq), T: decodeCP24ToT(d)}, nil
	case MDPTB1:
		diq := d.U8()
		return &DoublePoint{IOA: addr, Val: diq & 0x03, Q: QualityFrom(diq), T: decodeCP56Ptr(d)}, nil
	case MSTNA1, MSTTA1:
		vti := d.U8()
		o := &StepPosition{IOA: addr, Val: int8(vti & 0x7f), Transient: vti&0x80 != 0, Q: QualityFrom(d.U8())}
		if t == MSTTA1 {
			o.T = decodeCP24ToT(d)
		}
		return o, nil
	case MSTTB1:
		vti := d.U8()
		return &StepPosition{IOA: addr, Val: int8(vti & 0x7f), Transient: vti&0x80 != 0,
			Q: QualityFrom(d.U8()), T: decodeCP56Ptr(d)}, nil
	case MBONA1, MBOTA1:
		o := &Bitstring32{IOA: addr, Val: d.U32(), Q: QualityFrom(d.U8())}
		if t == MBOTA1 {
			o.T = decodeCP24ToT(d)
		}
		return o, nil
	case MBOTB1:
		return &Bitstring32{IOA: addr, Val: d.U32(), Q: QualityFrom(d.U8()), T: decodeCP56Ptr(d)}, nil
	case MMENA1, MMETA1:
		o := &Normalized{IOA: addr, Val: int16(d.U16()), Q: QualityFrom(d.U8())}
		if t == MMETA1 {
			o.T = decodeCP24ToT(d)
		}
		return o, nil
	case MMETD1:
		return &Normalized{IOA: addr, Val: int16(d.U16()), Q: QualityFrom(d.U8()), T: decodeCP56Ptr(d)}, nil
	case MMEND1:
		return &Normalized{IOA: addr, Val: int16(d.U16())}, nil
	case MMENB1, MMETB1:
		o := &Scaled{IOA: addr, Val: int16(d.U16()), Q: QualityFrom(d.U8())}
		if t == MMETB1 {
			o.T = decodeCP24ToT(d)
		}
		return o, nil
	case MMETE1:
		return &Scaled{IOA: addr, Val: int16(d.U16()), Q: QualityFrom(d.U8()), T: decodeCP56Ptr(d)}, nil
	case MMENC1, MMETC1:
		o := &Float{IOA: addr, Val: decodeFloat32(d), Q: QualityFrom(d.U8())}
		if t == MMETC1 {
			o.T = decodeCP24ToT(d)
		}
		return o, nil
	case MMETF1:
		return &Float{IOA: addr, Val: decodeFloat32(d), Q: QualityFrom(d.U8()), T: decodeCP56Ptr(d)}, nil
	case MITNA1, MITTA1:
		o := decodeCounter(d, addr)
		if t == MITTA1 {
			o.T = decodeCP24ToT(d)
		}
		return o, nil
	case MITTBB1:
		o := decodeCounter(d, addr)
		o.T = decodeCP56Ptr(d)
		return o, nil
	case MPSNA1:
		sp := d.U16()
		cd := d.U16()
		return &PackedSinglePoint{IOA: addr, SP: sp, CD: cd, Q: QualityFrom(d.U8())}, nil
	case MEPTA1, MEPTD1:
		o := &ProtectionEvent{IOA: addr, Event: d.U8(), Elapsed: decodeCP16(d).Ms}
		if t == MEPTA1 {
			o.T = decodeCP24ToT(d)
		} else {
			o.T = decodeCP56Ptr(d)
		}
		return o, nil
	case MEPTB1, MEPTE1, MEPTC1, MEPTF1:
		o := &ProtectionEvent{IOA: addr, Event: d.U8(), Q: ProtectionQualityFrom(d.U8()), Elapsed: decodeCP16(d).Ms}
		if t == MEPTE1 || t == MEPTF1 {
			o.T = decodeCP56Ptr(d)
		} else {
			o.T = decodeCP24ToT(d)
		}
		return o, nil
	case MEINA1:
		return &EndOfInit{IOA: addr, Cause: d.U8()}, nil
	case CSCNA1, CSCTA1:
		b := d.U8()
		o := &SingleCommand{IOA: addr, On: b&0x01 != 0, Qual: CommandQualifier{Select: b&0x80 != 0, Qual: b & 0x7f}}
		if t == CSCTA1 {
			o.T = decodeCP56Ptr(d)
		}
		return o, nil
	case CDCNA1, CDCTA1:
		b := d.U8()
		o := &DoubleCommand{IOA: addr, State: (b >> 1) & 0x03, Qual: CommandQualifier{Select: b&0x80 != 0, Qual: b & 0x7f}}
		if t == CDCTA1 {
			o.T = decodeCP56Ptr(d)
		}
		return o, nil
	case CRCNA1, CRCTA1:
		b := d.U8()
		o := &RegulatingStep{IOA: addr, Step: (b >> 1) & 0x03, Qual: CommandQualifier{Select: b&0x80 != 0, Qual: b & 0x7f}}
		if t == CRCTA1 {
			o.T = decodeCP56Ptr(d)
		}
		return o, nil
	case CSENA1, CSETA1:
		b := d.U8()
		o := &Setpoint{IOA: addr, Kind: KindNormalized, N: int16(d.U16()), Qual: SetpointQualifier{Select: b&0x80 != 0, Qual: b & 0x7f}}
		if t == CSETA1 {
			o.T = decodeCP56Ptr(d)
		}
		return o, nil
	case CSENB1, CSETB1:
		b := d.U8()
		o := &Setpoint{IOA: addr, Kind: KindScaled, S: int16(d.U16()), Qual: SetpointQualifier{Select: b&0x80 != 0, Qual: b & 0x7f}}
		if t == CSETB1 {
			o.T = decodeCP56Ptr(d)
		}
		return o, nil
	case CSENC1, CSETC1:
		b := d.U8()
		o := &Setpoint{IOA: addr, Kind: KindFloat, F: decodeFloat32(d), Qual: SetpointQualifier{Select: b&0x80 != 0, Qual: b & 0x7f}}
		if t == CSETC1 {
			o.T = decodeCP56Ptr(d)
		}
		return o, nil
	case CBONA1, CBOTA1:
		o := &BitstringCommand{IOA: addr, Val: d.U32()}
		if t == CBOTA1 {
			o.T = decodeCP56Ptr(d)
		}
		return o, nil
	case CICNA1:
		return &Interrogation{IOA: addr, QOI: d.U8()}, nil
	case CCINA1:
		return &CounterInterrogation{IOA: addr, QCC: d.U8()}, nil
	case CRDNA1:
		return &Read{IOA: addr}, nil
	case CCSNA1:
		return &ClockSync{IOA: addr, T: decodeCP56(d)}, nil
	case CTSNA1:
		return &TestCommand{IOA: addr, Pattern: d.U16()}, nil
	case CRPNA1:
		return &ResetProcess{IOA: addr, QRP: d.U8()}, nil
	case CCDNA1:
		return &DelayAcquisition{IOA: addr, Elapsed: decodeCP16(d).Ms}, nil
	case CTSTA1:
		seq := d.U16()
		return &TestWithTime{IOA: addr, Seq: seq, T: decodeCP56(d)}, nil
	case PMENA1:
		q := d.U8()
		return &Parameter{IOA: addr, Kind: KindNormalized, N: int16(d.U16()), Qual: q}, nil
	case PMENB1:
		q := d.U8()
		return &Parameter{IOA: addr, Kind: KindScaled, S: int16(d.U16()), Qual: q}, nil
	case PMENC1:
		q := d.U8()
		return &Parameter{IOA: addr, Kind: KindFloat, F: decodeFloat32(d), Qual: q}, nil
	case PACNA1:
		return &ParameterActivation{IOA: addr, QPA: d.U8()}, nil
	default:
		return nil, &ProtocolError{Layer: "asdu", Fault: "unknown type", Type: t, Detail: fmt.Sprintf("type %s not implemented", t)}
	}
}

func decodeFloat32(d *Decoder) float32 {
	b := d.Bytes(4)
	if b == nil {
		return 0
	}
	return math.Float32frombits(binary.LittleEndian.Uint32(b))
}

func decodeCounter(d *Decoder, addr uint32) *Counter {
	count := int32(d.U32())
	seq := d.U8()
	return &Counter{IOA: addr, Count: count, Seq: seq & 0x1f, Carry: seq&0x20 != 0, Adjusted: seq&0x40 != 0, Invalid: seq&0x80 != 0}
}

func decodeCP24ToT(d *Decoder) *CP56Time2a {
	v := decodeCP24(d)
	return &CP56Time2a{
		At:      time.Date(2000, 1, 1, 0, int(v.Minute), int(v.Ms/1000), int(v.Ms%1000)*int(time.Millisecond), time.Local),
		Invalid: v.Invalid,
	}
}

func decodeCP56Ptr(d *Decoder) *CP56Time2a {
	v := decodeCP56(d)
	return &v
}

func encodeValue(e *Encoder, t TypeID, o Object) error {
	switch t {
	case MSPNA1, MSPTA1, MSPTB1:
		v, ok := o.(*SinglePoint)
		if !ok {
			return typeMismatch(t, o)
		}
		siq := v.Q.Byte()
		if v.Val {
			siq |= 0x01
		}
		e.U8(siq)
		encodeTagFor(e, t, v.T)
	case MDPNA1, MDPTA1, MDPTB1:
		v, ok := o.(*DoublePoint)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.Q.Byte() | (v.Val & 0x03))
		encodeTagFor(e, t, v.T)
	case MSTNA1, MSTTA1, MSTTB1:
		v, ok := o.(*StepPosition)
		if !ok {
			return typeMismatch(t, o)
		}
		vti := uint8(v.Val) & 0x7f
		if v.Transient {
			vti |= 0x80
		}
		e.U8(vti)
		e.U8(v.Q.Byte())
		encodeTagFor(e, t, v.T)
	case MBONA1, MBOTA1, MBOTB1:
		v, ok := o.(*Bitstring32)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U32(v.Val)
		e.U8(v.Q.Byte())
		encodeTagFor(e, t, v.T)
	case MMENA1, MMETA1, MMEND1, MMETD1:
		v, ok := o.(*Normalized)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U16(uint16(v.Val))
		if t != MMEND1 {
			e.U8(v.Q.Byte())
		}
		encodeTagFor(e, t, v.T)
	case MMENB1, MMETB1, MMETE1:
		v, ok := o.(*Scaled)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U16(uint16(v.Val))
		e.U8(v.Q.Byte())
		encodeTagFor(e, t, v.T)
	case MMENC1, MMETC1, MMETF1:
		v, ok := o.(*Float)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U32(math.Float32bits(v.Val))
		e.U8(v.Q.Byte())
		encodeTagFor(e, t, v.T)
	case MITNA1, MITTA1, MITTBB1:
		v, ok := o.(*Counter)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U32(uint32(v.Count))
		seq := v.Seq & 0x1f
		if v.Carry {
			seq |= 0x20
		}
		if v.Adjusted {
			seq |= 0x40
		}
		if v.Invalid {
			seq |= 0x80
		}
		e.U8(seq)
		encodeTagFor(e, t, v.T)
	case MPSNA1:
		v, ok := o.(*PackedSinglePoint)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U16(v.SP)
		e.U16(v.CD)
		e.U8(v.Q.Byte())
	case MEPTA1, MEPTB1, MEPTC1, MEPTD1, MEPTE1, MEPTF1:
		v, ok := o.(*ProtectionEvent)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.Event)
		switch t {
		case MEPTB1, MEPTC1, MEPTE1, MEPTF1:
			e.U8(v.Q.Byte())
		}
		encodeCP16(e, CP16Time2a{Ms: v.Elapsed})
		encodeTagFor(e, t, v.T)
	case MEINA1:
		v, ok := o.(*EndOfInit)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.Cause)
	case CSCNA1, CSCTA1:
		v, ok := o.(*SingleCommand)
		if !ok {
			return typeMismatch(t, o)
		}
		b := v.Qual.Qual & 0x7f
		if v.On {
			b |= 0x01
		}
		if v.Qual.Select {
			b |= 0x80
		}
		e.U8(b)
		encodeTagFor(e, t, v.T)
	case CDCNA1, CDCTA1:
		v, ok := o.(*DoubleCommand)
		if !ok {
			return typeMismatch(t, o)
		}
		b := (v.State&0x03)<<1 | v.Qual.Qual&0x7f
		if v.Qual.Select {
			b |= 0x80
		}
		e.U8(b)
		encodeTagFor(e, t, v.T)
	case CRCNA1, CRCTA1:
		v, ok := o.(*RegulatingStep)
		if !ok {
			return typeMismatch(t, o)
		}
		b := (v.Step&0x03)<<1 | v.Qual.Qual&0x7f
		if v.Qual.Select {
			b |= 0x80
		}
		e.U8(b)
		encodeTagFor(e, t, v.T)
	case CSENA1, CSETA1:
		v, ok := o.(*Setpoint)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(setpointQual(v.Qual))
		e.U16(uint16(v.N))
		encodeTagFor(e, t, v.T)
	case CSENB1, CSETB1:
		v, ok := o.(*Setpoint)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(setpointQual(v.Qual))
		e.U16(uint16(v.S))
		encodeTagFor(e, t, v.T)
	case CSENC1, CSETC1:
		v, ok := o.(*Setpoint)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(setpointQual(v.Qual))
		e.U32(math.Float32bits(v.F))
		encodeTagFor(e, t, v.T)
	case CBONA1, CBOTA1:
		v, ok := o.(*BitstringCommand)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U32(v.Val)
		encodeTagFor(e, t, v.T)
	case CICNA1:
		v, ok := o.(*Interrogation)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.QOI)
	case CCINA1:
		v, ok := o.(*CounterInterrogation)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.QCC)
	case CRDNA1:
		if _, ok := o.(*Read); !ok {
			return typeMismatch(t, o)
		}
	case CCSNA1:
		v, ok := o.(*ClockSync)
		if !ok {
			return typeMismatch(t, o)
		}
		encodeCP56(e, v.T)
	case CTSNA1:
		v, ok := o.(*TestCommand)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U16(v.Pattern)
	case CRPNA1:
		v, ok := o.(*ResetProcess)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.QRP)
	case CCDNA1:
		v, ok := o.(*DelayAcquisition)
		if !ok {
			return typeMismatch(t, o)
		}
		encodeCP16(e, CP16Time2a{Ms: v.Elapsed})
	case CTSTA1:
		v, ok := o.(*TestWithTime)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U16(v.Seq)
		encodeCP56(e, v.T)
	case PMENA1, PMENB1, PMENC1:
		v, ok := o.(*Parameter)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.Qual)
		switch t {
		case PMENA1:
			e.U16(uint16(v.N))
		case PMENB1:
			e.U16(uint16(v.S))
		default:
			e.U32(math.Float32bits(v.F))
		}
	case PACNA1:
		v, ok := o.(*ParameterActivation)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.QPA)
	default:
		switch v := o.(type) {
		case *File:
			e.Append(v.Data)
		case *Raw:
			e.Append(v.Data)
		default:
			return fmt.Errorf("%w: cannot encode %T for type %s", ErrUnknownType, o, t)
		}
	}
	return nil
}

func typeMismatch(t TypeID, o Object) error {
	return fmt.Errorf("%w: type %s cannot carry %T", ErrUnknownType, t, o)
}

func setpointQual(q SetpointQualifier) uint8 {
	b := q.Qual & 0x7f
	if q.Select {
		b |= 0x80
	}
	return b
}

// encodeTagFor writes the tag in the width the type actually uses.
func encodeTagFor(e *Encoder, t TypeID, tag *CP56Time2a) {
	if tag == nil {
		return
	}
	switch t {
	case MSPTA1, MDPTA1, MSTTA1, MBOTA1, MMETA1, MMETB1, MMETC1, MITTA1, MEPTA1, MEPTB1, MEPTC1:
		encodeCP24FromT(e, tag)
	default:
		encodeCP56(e, *tag)
	}
}

// requiresTag reports whether the type always carries a CP24/CP56 time tag.
func requiresTag(t TypeID) bool {
	switch t {
	case MSPTA1, MDPTA1, MSTTA1, MBOTA1, MMETA1, MMETB1, MMETC1, MITTA1,
		MEPTA1, MEPTB1, MEPTC1, MSPTB1, MDPTB1, MSTTB1, MBOTB1, MMETD1,
		MMETE1, MMETF1, MITTBB1, MEPTD1, MEPTE1, MEPTF1,
		CSCTA1, CDCTA1, CRCTA1, CSETA1, CSETB1, CSETC1, CBOTA1:
		return true
	}
	return false
}

// TagOf returns an object's time tag, or nil when the type carries none.
func TagOf(o Object) *CP56Time2a {
	switch v := o.(type) {
	case *SinglePoint:
		return v.T
	case *DoublePoint:
		return v.T
	case *StepPosition:
		return v.T
	case *Bitstring32:
		return v.T
	case *Normalized:
		return v.T
	case *Scaled:
		return v.T
	case *Float:
		return v.T
	case *Counter:
		return v.T
	case *ProtectionEvent:
		return v.T
	case *SingleCommand:
		return v.T
	case *DoubleCommand:
		return v.T
	case *RegulatingStep:
		return v.T
	case *Setpoint:
		return v.T
	case *BitstringCommand:
		return v.T
	}
	return nil
}

// appendRegistered encodes an extension type. It is deliberately separate from
// AppendTo: the indirect call through the codec would make the encoder escape
// and force an allocation on every standard frame.
func (a *ASDU) appendRegistered(dst []byte, fl FieldLengths, c Codec) ([]byte, error) {
	e := NewEncoder(dst)
	e.U8(uint8(a.Type))
	e.U8(uint8(len(a.Objects)))
	e.U8(a.Cause.Byte())
	if fl.COT == 2 {
		e.U8(a.OA)
	}
	e.U8(uint8(a.CA))
	if fl.CA == 2 {
		e.U8(uint8(a.CA >> 8))
	}
	for _, o := range a.Objects {
		writeIOA(e, o.Addr(), fl.IOA)
		if err := c.Encode(e, o); err != nil {
			return nil, err
		}
	}
	return e.Bytes(), nil
}

// decodeRegistered parses an extension type through its codec.
func decodeRegistered(dst *ASDU, buf []Object, b []byte, fl FieldLengths, c Codec) (*ASDU, error) {
	d := NewDecoder(b)
	t := TypeID(d.U8())
	vsq := d.U8()
	cause := CauseFrom(d.U8())
	var oa uint8
	if fl.COT == 2 {
		oa = d.U8()
	}
	ca := uint16(d.U8())
	if fl.CA == 2 {
		ca |= uint16(d.U8()) << 8
	}
	objects := buf[:0]
	if cap(objects) < 1 {
		objects = make([]Object, 0, 1)
	}
	for i := 0; i < int(vsq&0x7f); i++ {
		addr := readIOA(d, fl.IOA)
		o, err := c.Decode(d, addr, fl)
		if err != nil {
			return nil, err
		}
		objects = append(objects, o)
	}
	if err := d.Err(); err != nil {
		return nil, &ProtocolError{Layer: "asdu", Fault: "short frame", Type: t, Detail: err.Error()}
	}
	dst.Type, dst.Cause, dst.OA, dst.CA, dst.SQ, dst.Objects = t, cause, oa, ca, vsq&0x80 != 0, objects
	return dst, nil
}
