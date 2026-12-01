package iec

import (
	"encoding/json"
	"fmt"
)

// ElementKind is the wire encoding of one descriptor element.
type ElementKind string

// Element encodings a descriptor can name.
const (
	ElementU8    ElementKind = "u8"
	ElementU16   ElementKind = "u16"
	ElementU24   ElementKind = "u24"
	ElementU32   ElementKind = "u32"
	ElementBytes ElementKind = "bytes"
)

// Element is one field in a user-defined information element.
type Element struct {
	Name string      `json:"name"`
	Kind ElementKind `json:"kind"`
	Size int         `json:"size,omitempty"` // only for ElementBytes
}

// Descriptor is a user-defined layout for one type identification. It is the
// declarative form of a Codec: the registry turns it into encode/decode
// functions, and it can be saved and loaded as JSON.
type Descriptor struct {
	Type     TypeID    `json:"type"`
	Elements []Element `json:"elements"`
}

// DescriptorValue is one decoded element.
type DescriptorValue struct {
	U uint64
	B []byte
}

// DescriptorObject is the information object produced by a Descriptor. Values
// follow Descriptor.Elements in order; Bytes elements use B, the rest use U.
type DescriptorObject struct {
	IOA    uint32
	Values []DescriptorValue
}

// Addr implements Object.
func (o *DescriptorObject) Addr() uint32 { return o.IOA }

// IECObject implements Object.
func (*DescriptorObject) IECObject() {}

// Validate reports whether d can be registered.
func (d Descriptor) Validate() error {
	if len(d.Elements) == 0 {
		return fmt.Errorf("%w: descriptor %s has no elements", ErrBadLength, d.Type)
	}
	for i, e := range d.Elements {
		if e.Name == "" {
			return fmt.Errorf("%w: element %d has no name", ErrBadLength, i)
		}
		switch e.Kind {
		case ElementU8, ElementU16, ElementU24, ElementU32:
			if e.Size != 0 {
				return fmt.Errorf("%w: element %q size is implicit for %s", ErrBadLength, e.Name, e.Kind)
			}
		case ElementBytes:
			if e.Size <= 0 {
				return fmt.Errorf("%w: element %q needs a positive size", ErrBadLength, e.Name)
			}
		default:
			return fmt.Errorf("%w: element %q has unknown kind %q", ErrBadLength, e.Name, e.Kind)
		}
	}
	return nil
}

// JSON returns the descriptor as indented JSON.
func (d Descriptor) JSON() ([]byte, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return json.MarshalIndent(d, "", "  ")
}

// DescriptorFromJSON parses and validates a descriptor.
func DescriptorFromJSON(b []byte) (Descriptor, error) {
	var d Descriptor
	if err := json.Unmarshal(b, &d); err != nil {
		return Descriptor{}, err
	}
	if err := d.Validate(); err != nil {
		return Descriptor{}, err
	}
	return d, nil
}

// RegisterDescriptor installs the codec described by d. It follows Register's
// rules: assigned standard types are refused, reserved and private types are
// accepted.
func RegisterDescriptor(d Descriptor) error {
	if err := d.Validate(); err != nil {
		return err
	}
	elements := append([]Element(nil), d.Elements...)
	return Register(d.Type, Codec{
		Decode: func(dec *Decoder, addr uint32, _ FieldLengths) (Object, error) {
			o := &DescriptorObject{IOA: addr, Values: make([]DescriptorValue, 0, len(elements))}
			for _, e := range elements {
				switch e.Kind {
				case ElementU8:
					o.Values = append(o.Values, DescriptorValue{U: uint64(dec.U8())})
				case ElementU16:
					o.Values = append(o.Values, DescriptorValue{U: uint64(dec.U16())})
				case ElementU24:
					o.Values = append(o.Values, DescriptorValue{U: uint64(dec.U24())})
				case ElementU32:
					o.Values = append(o.Values, DescriptorValue{U: uint64(dec.U32())})
				case ElementBytes:
					o.Values = append(o.Values, DescriptorValue{B: append([]byte(nil), dec.Bytes(e.Size)...)})
				}
				if err := dec.Err(); err != nil {
					return nil, err
				}
			}
			return o, nil
		},
		Encode: func(enc *Encoder, obj Object) error {
			o, ok := obj.(*DescriptorObject)
			if !ok {
				return fmt.Errorf("%w: descriptor %s cannot carry %T", ErrUnknownType, d.Type, obj)
			}
			if len(o.Values) != len(elements) {
				return fmt.Errorf("%w: descriptor %s has %d values, want %d", ErrBadLength, d.Type, len(o.Values), len(elements))
			}
			for i, e := range elements {
				v := o.Values[i]
				switch e.Kind {
				case ElementU8:
					enc.U8(uint8(v.U))
				case ElementU16:
					enc.U16(uint16(v.U))
				case ElementU24:
					enc.U24(uint32(v.U))
				case ElementU32:
					enc.U32(uint32(v.U))
				case ElementBytes:
					if len(v.B) != e.Size {
						return fmt.Errorf("%w: element %q has %d bytes, want %d", ErrBadLength, e.Name, len(v.B), e.Size)
					}
					enc.Append(v.B)
				}
			}
			return nil
		},
	})
}
