package iec

import (
	"fmt"
	"sync"
)

// Codec encodes and decodes one extension type. Decode receives the decoder
// positioned at the first octet after the information object address.
type Codec struct {
	Decode func(d *Decoder, addr uint32, fl FieldLengths) (Object, error)
	Encode func(e *Encoder, o Object) error
}

var (
	registryMu sync.RWMutex
	registry   = map[TypeID]Codec{}
)

// Register installs a codec for a private or extension type (128-255).
// Standard types cannot be overridden: a library that lets a caller redefine
// M_SP_NA_1 produces undiagnosable interoperability failures.
func Register(t TypeID, c Codec) error {
	if _, standard := typeNames[t]; standard {
		return fmt.Errorf("%w: %s is a standard type", ErrReservedType, t)
	}
	if c.Decode == nil || c.Encode == nil {
		return fmt.Errorf("%w: codec for %s is incomplete", ErrUnknownType, t)
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	if _, exists := registry[t]; exists {
		return fmt.Errorf("%w: %s already registered", ErrReservedType, t)
	}
	registry[t] = c
	return nil
}

// Unregister removes an extension codec. It exists for tests.
func Unregister(t TypeID) {
	registryMu.Lock()
	defer registryMu.Unlock()
	delete(registry, t)
}

func lookup(t TypeID) (Codec, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	c, ok := registry[t]
	return c, ok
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
	for range int(vsq & 0x7f) {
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

// appendRaw encodes a type without a codec from Raw or RawObject elements.
// It is the encode half of the opaque fallback in Decode.
func (a *ASDU) appendRaw(dst []byte, fl FieldLengths) ([]byte, error) {
	e := NewEncoder(dst)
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
	for _, o := range a.Objects {
		var data []byte
		switch x := o.(type) {
		case *Raw:
			data = x.Data
		case *RawObject:
			data = x.Data
		case *File:
			data = x.Data
		default:
			return nil, fmt.Errorf("%w: raw type %s cannot carry %T", ErrUnknownType, a.Type, o)
		}
		writeIOA(e, o.Addr(), fl.IOA)
		e.Append(data)
	}
	return e.Bytes(), nil
}
