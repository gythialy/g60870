package iec

import "time"

// CP16Time2a is a two-octet elapsed time in milliseconds.
type CP16Time2a struct{ Ms uint16 }

// CP24Time2a is CP16Time2a plus a minute. Objects that carry a CP24 tag store
// it in their CP56 field with only the minute and millisecond meaningful: the
// year, month and day are placeholders and are never written to the wire.
type CP24Time2a struct {
	Ms      uint16
	Minute  uint8
	Invalid bool
}

// CP56Time2a is the seven-octet time tag. At carries the wall clock; DST and
// Invalid mirror the two flag bits on the wire.
type CP56Time2a struct {
	At      time.Time
	DST     bool
	Invalid bool
}

// CP56From builds a time tag from t.
func CP56From(t time.Time) CP56Time2a { return CP56Time2a{At: t} }

func encodeCP16(e *Encoder, v CP16Time2a) { e.U16(v.Ms) }

func decodeCP16(d *Decoder) CP16Time2a { return CP16Time2a{Ms: d.U16()} }

func encodeCP24(e *Encoder, v CP24Time2a) {
	e.U16(v.Ms)
	min := v.Minute & 0x7f
	if v.Invalid {
		min |= 0x80
	}
	e.U8(min)
}

func decodeCP24(d *Decoder) CP24Time2a {
	ms := d.U16()
	min := d.U8()
	return CP24Time2a{Ms: ms, Minute: min & 0x7f, Invalid: min&0x80 != 0}
}

func encodeCP56(e *Encoder, v CP56Time2a) {
	t := v.At
	ms := uint16(t.Nanosecond()/int(time.Millisecond)) + uint16(t.Second())*1000
	e.U16(ms)
	min := uint8(t.Minute()) & 0x7f
	if v.Invalid {
		min |= 0x80
	}
	e.U8(min)
	hour := uint8(t.Hour()) & 0x7f
	if v.DST {
		hour |= 0x80
	}
	e.U8(hour)
	wd := int(t.Weekday())
	if wd == 0 {
		wd = 7
	}
	e.U8(uint8(t.Day())&0x1f | uint8(wd)<<5)
	e.U8(uint8(t.Month()))
	e.U8(uint8(t.Year() % 100))
}

func decodeCP56(d *Decoder) CP56Time2a {
	ms := d.U16()
	min := d.U8()
	hour := d.U8()
	day := d.U8()
	month := d.U8()
	year := d.U8()
	v := CP56Time2a{Invalid: min&0x80 != 0, DST: hour&0x80 != 0}
	if d.Err() != nil {
		return v
	}
	v.At = time.Date(2000+int(year), time.Month(month&0x0f), int(day&0x1f),
		int(hour&0x1f), int(min&0x3f), int(ms/1000), int(ms%1000)*int(time.Millisecond), time.Local)
	return v
}

// encodeCP24FromT writes the 24-bit form from a 56-bit tag, preserving the
// minute and the invalid flag.
func encodeCP24FromT(e *Encoder, t *CP56Time2a) {
	ms := uint16(t.At.Second())*1000 + uint16(t.At.Nanosecond()/int(time.Millisecond))
	e.U16(ms)
	min := uint8(t.At.Minute()) & 0x7f
	if t.Invalid {
		min |= 0x80
	}
	e.U8(min)
}
