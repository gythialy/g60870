package iec

import "fmt"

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

// EncodeOptions carries the wire choices implementations disagree about. The
// zero value is the standard form.
type EncodeOptions struct {
	// SystemIOA writes an information object address in front of a system or
	// parameter element. IEC 60870-5-101 defines none, and lib60870 sends none;
	// go-iecp5 writes one for every type and its decoder requires it, so a peer
	// built on it cannot read the standard form (issue #85).
	SystemIOA bool
}

// Encode serialises the ASDU into a fresh buffer in the standard form.
func (a *ASDU) Encode(fl FieldLengths) ([]byte, error) {
	return a.EncodeWith(fl, EncodeOptions{})
}

// EncodeWith serialises the ASDU into a fresh buffer.
func (a *ASDU) EncodeWith(fl FieldLengths, opts EncodeOptions) ([]byte, error) {
	return a.AppendToWith(make([]byte, 0, 255), fl, opts)
}

// AppendTo serialises into dst, reusing its capacity, in the standard form.
func (a *ASDU) AppendTo(dst []byte, fl FieldLengths) ([]byte, error) {
	return a.AppendToWith(dst, fl, EncodeOptions{})
}

// AppendToWith serialises into dst, reusing its capacity.
func (a *ASDU) AppendToWith(dst []byte, fl FieldLengths, opts EncodeOptions) ([]byte, error) {
	if err := fl.Validate(); err != nil {
		return nil, err
	}
	if len(a.Objects) > maxObjects {
		return nil, fmt.Errorf("%w: %d", ErrTooMany, len(a.Objects))
	}
	if a.Type.IsCommand() && (len(a.Objects) != 1 || a.SQ) {
		return nil, fmt.Errorf("%w: command type %s needs exactly one object and no sequence", ErrNotPermitted, a.Type)
	}
	if a.Type.addrless() && (len(a.Objects) != 1 || a.SQ) {
		return nil, fmt.Errorf("%w: type %s needs exactly one object and no sequence", ErrNotPermitted, a.Type)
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

	if c, ok := lookup(a.Type); ok {
		return a.appendRegistered(dst, fl, c)
	}
	if !a.Type.assigned() {
		return a.appendRaw(dst, fl)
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

	// An addrless type has no information object address on the wire: the
	// element follows the header directly, unless the peer needs the legacy
	// address a go-iecp5 stack writes.
	addrless := a.Type.addrless() && !opts.SystemIOA
	if a.SQ && n > 0 {
		writeIOA(e, a.Objects[0].Addr(), fl.IOA)
	}
	for _, o := range a.Objects {
		if !a.SQ && !addrless {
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
	// DecodeArena directly, not through DecodeInto: the one-line wrapper inlines
	// here, and the &ASDU{} above then lands in a frame DecodeArena cannot see
	// through, so it escapes (+1 alloc, +48 B per call).
	return DecodeArena(&ASDU{}, nil, nil, b, fl)
}

// DecodeInto parses into dst and reuses buf for the object slice when it has
// enough capacity. It is the allocating convenience path: every object is boxed
// on the heap. Use DecodeArena with a reserved arena to decode without
// allocating.
func DecodeInto(dst *ASDU, buf []Object, b []byte, fl FieldLengths) (*ASDU, error) {
	return DecodeArena(dst, buf, nil, b, fl)
}

// DecodeArena parses one ASDU and takes the information objects from ar, so a
// caller that keeps an arena between frames decodes without touching the heap.
// The result has the shape DecodeInto returns, and buf is reused for the object
// slice the same way.
//
// The objects point into ar and the slice into buf: keep both alive, and do not
// decode into the arena again, while the ASDU is in use. Interesting corners
// still allocate — a Raw or segment payload is copied out of the frame buffer,
// and an extension type decoded through its codec allocates whatever the codec
// allocates.
func DecodeArena(dst *ASDU, buf []Object, ar *Arena, b []byte, fl FieldLengths) (*ASDU, error) {
	if err := fl.Validate(); err != nil {
		return nil, err
	}
	if len(b) > 0 {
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

	// Reserve before the first object is handed out: a growing slice would move
	// the objects returned so far.
	ar.Reserve(t, n)

	objects := buf[:0]
	if cap(objects) < n {
		objects = make([]Object, 0, n)
	}
	switch {
	case !t.assigned():
		// Type without a codec: IOA followed by an opaque payload.
		addr := readIOA(d, fl.IOA)
		rest := make([]byte, d.Remaining())
		copy(rest, d.Bytes(d.Remaining()))
		objects = append(objects, ar.putRaw(Raw{IOA: addr, Type: t, Data: rest}))
	case t.Category() == CatFile:
		// A file ASDU carries exactly one information object; a segment payload
		// runs to the end of the frame.
		addr := readIOA(d, fl.IOA)
		o, err := decodeValue(d, t, addr, ar)
		if err != nil {
			return nil, err
		}
		if d.Err() == nil && fixedFileElement(t) && d.Remaining() > 0 {
			return nil, &ProtocolError{Layer: "asdu", Fault: "bad length", Type: t,
				Detail: fmt.Sprintf("%d octets left after the element", d.Remaining())}
		}
		objects = append(objects, o)
	case t.addrless():
		// The element stands alone, but a peer may still prepend an address
		// (go-iecp5 writes IOA 0, lib60870 does not); the element length says
		// which form this is.
		if n != 1 {
			return nil, fmt.Errorf("%w: type %s declares n=%d, want 1", ErrNotPermitted, t, n)
		}
		body := addrlessElement(t)
		addr := uint32(0)
		switch d.Remaining() {
		case body:
		case body + fl.IOA:
			addr = readIOA(d, fl.IOA)
		default:
			return nil, &ProtocolError{Layer: "asdu", Fault: "bad length", Type: t,
				Detail: fmt.Sprintf("%d octets after the header, want %d or %d", d.Remaining(), body, body+fl.IOA)}
		}
		o, err := decodeValue(d, t, addr, ar)
		if err != nil {
			return nil, err
		}
		objects = append(objects, o)
	case sq:
		if n > 0 {
			base := readIOA(d, fl.IOA)
			for i := range n {
				o, err := decodeValue(d, t, base+uint32(i), ar)
				if err != nil {
					return nil, err
				}
				objects = append(objects, o)
			}
		}
	default:
		for range n {
			addr := readIOA(d, fl.IOA)
			o, err := decodeValue(d, t, addr, ar)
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

// decodeValue decodes one element of type t at addr. The family decoders live
// in codec_monitor.go, codec_control.go, codec_system.go and codec_file.go; one
// that does not implement t returns errNoCodec, which is an error only here.
func decodeValue(d *Decoder, t TypeID, addr uint32, ar *Arena) (Object, error) {
	var (
		o   Object
		err error
	)
	switch t.Category() {
	case CatMonitor:
		o, err = decodeMonitor(d, t, addr, ar)
	case CatControl:
		o, err = decodeControl(d, t, addr, ar)
	case CatSystem, CatParameter:
		o, err = decodeSystem(d, t, addr, ar)
	case CatFile:
		o, err = decodeFile(d, t, addr, ar)
	default:
		err = errNoCodec
	}
	if err != errNoCodec {
		return o, err
	}
	return nil, &ProtocolError{Layer: "asdu", Fault: "unknown type", Type: t,
		Detail: fmt.Sprintf("type %s not implemented", t)}
}

// encodeValue writes one element of type t, dispatching by object family. A
// type no family claims falls back to the opaque payload path.
func encodeValue(e *Encoder, t TypeID, o Object) error {
	var err error
	switch t.Category() {
	case CatMonitor:
		err = encodeMonitor(e, t, o)
	case CatControl:
		err = encodeControl(e, t, o)
	case CatSystem, CatParameter:
		err = encodeSystem(e, t, o)
	case CatFile:
		err = encodeFile(e, t, o)
	default:
		err = errNoCodec
	}
	if err != errNoCodec {
		return err
	}
	switch v := o.(type) {
	case *File:
		e.Append(v.Data)
	case *Raw:
		e.Append(v.Data)
	default:
		return fmt.Errorf("%w: cannot encode %T for type %s", ErrUnknownType, o, t)
	}
	return nil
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
