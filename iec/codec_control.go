package iec

import "math"

// decodeControl decodes the elements of the control direction (types 45-64).
func decodeControl(d *Decoder, t TypeID, addr uint32, ar *Arena) (Object, error) {
	switch t {
	case CSCNA1, CSCTA1:
		b := d.U8()
		o := SingleCommand{IOA: addr, On: b&0x01 != 0, Qual: CommandQualifier{Select: b&0x80 != 0, Qual: b & 0x7e}}
		if t == CSCTA1 {
			o.T = decodeCP56Ptr(d)
		}
		return ar.putSingleCmd(o), nil
	case CDCNA1, CDCTA1:
		b := d.U8()
		o := DoubleCommand{IOA: addr, State: (b >> 1) & 0x03, Qual: CommandQualifier{Select: b&0x80 != 0, Qual: b & 0x78}}
		if t == CDCTA1 {
			o.T = decodeCP56Ptr(d)
		}
		return ar.putDoubleCmd(o), nil
	case CRCNA1, CRCTA1:
		b := d.U8()
		o := RegulatingStep{IOA: addr, Step: (b >> 1) & 0x03, Qual: CommandQualifier{Select: b&0x80 != 0, Qual: b & 0x78}}
		if t == CRCTA1 {
			o.T = decodeCP56Ptr(d)
		}
		return ar.putStepCmd(o), nil
	case CSENA1, CSETA1:
		b := d.U8()
		o := Setpoint{IOA: addr, Kind: KindNormalized, N: int16(d.U16()), Qual: SetpointQualifier{Select: b&0x80 != 0, Qual: b & 0x7f}}
		if t == CSETA1 {
			o.T = decodeCP56Ptr(d)
		}
		return ar.putSetpoint(o), nil
	case CSENB1, CSETB1:
		b := d.U8()
		o := Setpoint{IOA: addr, Kind: KindScaled, S: int16(d.U16()), Qual: SetpointQualifier{Select: b&0x80 != 0, Qual: b & 0x7f}}
		if t == CSETB1 {
			o.T = decodeCP56Ptr(d)
		}
		return ar.putSetpoint(o), nil
	case CSENC1, CSETC1:
		b := d.U8()
		o := Setpoint{IOA: addr, Kind: KindFloat, F: decodeFloat32(d), Qual: SetpointQualifier{Select: b&0x80 != 0, Qual: b & 0x7f}}
		if t == CSETC1 {
			o.T = decodeCP56Ptr(d)
		}
		return ar.putSetpoint(o), nil
	case CBONA1, CBOTA1:
		o := BitstringCommand{IOA: addr, Val: d.U32()}
		if t == CBOTA1 {
			o.T = decodeCP56Ptr(d)
		}
		return ar.putBitstringCmd(o), nil
	}
	return nil, errNoCodec
}

// encodeControl writes the element of a control-direction type.
func encodeControl(e *Encoder, t TypeID, o Object) error {
	switch t {
	case CSCNA1, CSCTA1:
		v, ok := o.(*SingleCommand)
		if !ok {
			return typeMismatch(t, o)
		}
		b := v.Qual.Qual & 0x7e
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
		b := (v.State&0x03)<<1 | v.Qual.Qual&0x78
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
		b := (v.Step&0x03)<<1 | v.Qual.Qual&0x78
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
	default:
		return errNoCodec
	}
	return nil
}

func setpointQual(q SetpointQualifier) uint8 {
	b := q.Qual & 0x7f
	if q.Select {
		b |= 0x80
	}
	return b
}
