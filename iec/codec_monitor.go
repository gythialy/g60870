package iec

import (
	"encoding/binary"
	"math"
	"time"
)

// decodeMonitor decodes the elements of the monitor direction (types 1-21 and
// 30-40) into the arena.
func decodeMonitor(d *Decoder, t TypeID, addr uint32, ar *Arena) (Object, error) {
	switch t {
	case MSPNA1:
		siq := d.U8()
		return ar.putSingle(SinglePoint{IOA: addr, Val: siq&0x01 != 0, Q: QualityFromSIQ(siq)}), nil
	case MSPTA1:
		siq := d.U8()
		return ar.putSingle(SinglePoint{IOA: addr, Val: siq&0x01 != 0, Q: QualityFromSIQ(siq), T: decodeCP24ToT(d)}), nil
	case MSPTB1:
		siq := d.U8()
		return ar.putSingle(SinglePoint{IOA: addr, Val: siq&0x01 != 0, Q: QualityFromSIQ(siq), T: decodeCP56Ptr(d)}), nil
	case MDPNA1:
		diq := d.U8()
		return ar.putDouble(DoublePoint{IOA: addr, Val: diq & 0x03, Q: QualityFromDIQ(diq)}), nil
	case MDPTA1:
		diq := d.U8()
		return ar.putDouble(DoublePoint{IOA: addr, Val: diq & 0x03, Q: QualityFromDIQ(diq), T: decodeCP24ToT(d)}), nil
	case MDPTB1:
		diq := d.U8()
		return ar.putDouble(DoublePoint{IOA: addr, Val: diq & 0x03, Q: QualityFromDIQ(diq), T: decodeCP56Ptr(d)}), nil
	case MSTNA1, MSTTA1:
		vti := d.U8()
		o := StepPosition{IOA: addr, Val: stepValue(vti), Transient: vti&0x80 != 0, Q: QualityFrom(d.U8())}
		if t == MSTTA1 {
			o.T = decodeCP24ToT(d)
		}
		return ar.putStep(o), nil
	case MSTTB1:
		vti := d.U8()
		return ar.putStep(StepPosition{IOA: addr, Val: stepValue(vti), Transient: vti&0x80 != 0,
			Q: QualityFrom(d.U8()), T: decodeCP56Ptr(d)}), nil
	case MBONA1, MBOTA1:
		o := Bitstring32{IOA: addr, Val: d.U32(), Q: QualityFrom(d.U8())}
		if t == MBOTA1 {
			o.T = decodeCP24ToT(d)
		}
		return ar.putBitstring(o), nil
	case MBOTB1:
		return ar.putBitstring(Bitstring32{IOA: addr, Val: d.U32(), Q: QualityFrom(d.U8()), T: decodeCP56Ptr(d)}), nil
	case MMENA1, MMETA1:
		o := Normalized{IOA: addr, Val: int16(d.U16()), Q: QualityFrom(d.U8())}
		if t == MMETA1 {
			o.T = decodeCP24ToT(d)
		}
		return ar.putNormalized(o), nil
	case MMETD1:
		return ar.putNormalized(Normalized{IOA: addr, Val: int16(d.U16()), Q: QualityFrom(d.U8()), T: decodeCP56Ptr(d)}), nil
	case MMEND1:
		return ar.putNormalized(Normalized{IOA: addr, Val: int16(d.U16())}), nil
	case MMENB1, MMETB1:
		o := Scaled{IOA: addr, Val: int16(d.U16()), Q: QualityFrom(d.U8())}
		if t == MMETB1 {
			o.T = decodeCP24ToT(d)
		}
		return ar.putScaled(o), nil
	case MMETE1:
		return ar.putScaled(Scaled{IOA: addr, Val: int16(d.U16()), Q: QualityFrom(d.U8()), T: decodeCP56Ptr(d)}), nil
	case MMENC1, MMETC1:
		o := Float{IOA: addr, Val: decodeFloat32(d), Q: QualityFrom(d.U8())}
		if t == MMETC1 {
			o.T = decodeCP24ToT(d)
		}
		return ar.putFloat(o), nil
	case MMETF1:
		return ar.putFloat(Float{IOA: addr, Val: decodeFloat32(d), Q: QualityFrom(d.U8()), T: decodeCP56Ptr(d)}), nil
	case MITNA1, MITTA1:
		o := decodeCounter(d, addr)
		if t == MITTA1 {
			o.T = decodeCP24ToT(d)
		}
		return ar.putCounter(o), nil
	case MITTBB1:
		o := decodeCounter(d, addr)
		o.T = decodeCP56Ptr(d)
		return ar.putCounter(o), nil
	case MPSNA1:
		sp := d.U16()
		cd := d.U16()
		return ar.putPacked(PackedSinglePoint{IOA: addr, SP: sp, CD: cd, Q: QualityFrom(d.U8())}), nil
	case MEPTA1, MEPTD1:
		o := ProtectionEvent{IOA: addr, Event: d.U8(), Elapsed: decodeCP16(d).Ms}
		if t == MEPTA1 {
			o.T = decodeCP24ToT(d)
		} else {
			o.T = decodeCP56Ptr(d)
		}
		return ar.putProtection(o), nil
	case MEPTB1, MEPTE1, MEPTC1, MEPTF1:
		o := ProtectionEvent{IOA: addr, Event: d.U8(), Q: ProtectionQualityFrom(d.U8()), Elapsed: decodeCP16(d).Ms}
		if t == MEPTE1 || t == MEPTF1 {
			o.T = decodeCP56Ptr(d)
		} else {
			o.T = decodeCP24ToT(d)
		}
		return ar.putProtection(o), nil
	}
	return nil, errNoCodec
}

// encodeMonitor writes the element of a monitor-direction type.
func encodeMonitor(e *Encoder, t TypeID, o Object) error {
	switch t {
	case MSPNA1, MSPTA1, MSPTB1:
		v, ok := o.(*SinglePoint)
		if !ok {
			return typeMismatch(t, o)
		}
		siq := v.Q.Byte() &^ 0x01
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
		e.U8((v.Q.Byte() &^ 0x03) | (v.Val & 0x03))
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
	default:
		return errNoCodec
	}
	return nil
}

func decodeFloat32(d *Decoder) float32 {
	b := d.Bytes(4)
	if b == nil {
		return 0
	}
	return math.Float32frombits(binary.LittleEndian.Uint32(b))
}

// decodeCounter returns the counter by value so the caller decides where it
// lives: the arena, or the heap on the allocating path.
func decodeCounter(d *Decoder, addr uint32) Counter {
	count := int32(d.U32())
	seq := d.U8()
	return Counter{IOA: addr, Count: count, Seq: seq & 0x1f, Carry: seq&0x20 != 0, Adjusted: seq&0x40 != 0, Invalid: seq&0x80 != 0}
}

// The time tag helpers below are shared with the control and system codecs: the
// tagged monitor types are their main user, so they live here.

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

// stepValue decodes the seven-bit two's complement step position. Masking
// without sign extension reports -3 as 125.
func stepValue(vti uint8) int8 {
	v := int(vti & 0x7f)
	if v&0x40 != 0 {
		v -= 0x80
	}
	return int8(v)
}
