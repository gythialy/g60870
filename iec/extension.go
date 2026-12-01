package iec

import "fmt"

// RawObject is an extension-type information object carried as opaque bytes.
// It is the zero-code fallback for a private or vendor type: the application
// layer preserves the payload and the address, and the caller interprets it.
//
// A RawObject consumes every octet after its information object address, so an
// extension ASDU carries exactly one object. Types with several raw objects
// need their own Codec.
type RawObject struct {
	IOA  uint32
	Data []byte
}

// Addr implements Object.
func (o *RawObject) Addr() uint32 { return o.IOA }

// IECObject implements Object.
func (*RawObject) IECObject() {}

// RegisterRaw installs the opaque codec for an extension type (128-255). It is
// Register with a Codec that copies the remaining payload into RawObject.Data.
func RegisterRaw(t TypeID) error {
	return Register(t, Codec{
		Decode: func(d *Decoder, addr uint32, _ FieldLengths) (Object, error) {
			if d.Remaining() == 0 {
				return nil, fmt.Errorf("%w: extension type %s has no payload", ErrShortFrame, t)
			}
			data := append([]byte(nil), d.Bytes(d.Remaining())...)
			if err := d.Err(); err != nil {
				return nil, err
			}
			return &RawObject{IOA: addr, Data: data}, nil
		},
		Encode: func(e *Encoder, o Object) error {
			raw, ok := o.(*RawObject)
			if !ok {
				return fmt.Errorf("%w: extension type %s cannot carry %T", ErrUnknownType, t, o)
			}
			e.Append(raw.Data)
			return nil
		},
	})
}
