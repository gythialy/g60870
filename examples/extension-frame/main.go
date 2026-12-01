// Command extension-frame registers a private ASDU type and round-trips one
// frame through the codec. It is the smallest complete extension example.
//
//	go run ./examples/extension-frame
package main

import (
	"fmt"
	"os"

	"github.com/gythialy/g60870/iec"
)

const vendorType iec.TypeID = 200

// vendorValue is the application model of the private type: two octets of
// measurement and one status octet.
type vendorValue struct {
	IOA uint32
	Raw uint16
	Sta uint8
}

func (v *vendorValue) Addr() uint32 { return v.IOA }
func (*vendorValue) IECObject()     {}

func main() {
	err := iec.Register(vendorType, iec.Codec{
		Decode: func(d *iec.Decoder, addr uint32, _ iec.FieldLengths) (iec.Object, error) {
			return &vendorValue{IOA: addr, Raw: d.U16(), Sta: d.U8()}, d.Err()
		},
		Encode: func(e *iec.Encoder, o iec.Object) error {
			v, ok := o.(*vendorValue)
			if !ok {
				return fmt.Errorf("vendor type cannot carry %T", o)
			}
			e.U16(v.Raw)
			e.U8(v.Sta)
			return nil
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "register:", err)
		os.Exit(1)
	}

	in := &iec.ASDU{
		Type:    vendorType,
		Cause:   iec.Cause{Reason: iec.COTSpontaneous},
		CA:      1,
		Objects: []iec.Object{&vendorValue{IOA: 100, Raw: 0x1234, Sta: 0x01}},
	}
	wire, err := in.AppendTo(nil, iec.IEC104Fields())
	if err != nil {
		fmt.Fprintln(os.Stderr, "encode:", err)
		os.Exit(1)
	}
	out, err := iec.Decode(wire, iec.IEC104Fields())
	if err != nil {
		fmt.Fprintln(os.Stderr, "decode:", err)
		os.Exit(1)
	}
	v := out.Objects[0].(*vendorValue)
	fmt.Printf("type=%s ca=%d ioa=%d raw=%#04x status=%d wire=% x\n",
		out.Type, out.CA, v.IOA, v.Raw, v.Sta, wire)
}
