package iec

import (
	"bytes"
	"errors"
	"testing"
)

func TestDescriptorRoundTrip(t *testing.T) {
	const typ TypeID = 210
	d := Descriptor{Type: typ, Elements: []Element{
		{Name: "measurement", Kind: ElementU16},
		{Name: "status", Kind: ElementU8},
		{Name: "blob", Kind: ElementBytes, Size: 2},
	}}
	if err := RegisterDescriptor(d); err != nil {
		t.Fatalf("register: %v", err)
	}
	t.Cleanup(func() { Unregister(typ) })

	in := &ASDU{Type: typ, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
		&DescriptorObject{IOA: 9, Values: []DescriptorValue{{U: 0x1234}, {U: 0x05}, {B: []byte{0xde, 0xad}}}},
	}}
	wire, err := in.Encode(IEC104Fields())
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	out, err := Decode(wire, IEC104Fields())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	o, ok := out.Objects[0].(*DescriptorObject)
	if !ok {
		t.Fatalf("object is %T", out.Objects[0])
	}
	if o.IOA != 9 || len(o.Values) != 3 || o.Values[0].U != 0x1234 || !bytes.Equal(o.Values[2].B, []byte{0xde, 0xad}) {
		t.Fatalf("object = %+v", o)
	}
}

func TestDescriptorJSON(t *testing.T) {
	d := Descriptor{Type: 211, Elements: []Element{{Name: "x", Kind: ElementU8}}}
	b, err := d.JSON()
	if err != nil {
		t.Fatalf("json: %v", err)
	}
	got, err := DescriptorFromJSON(b)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got.Type != d.Type || len(got.Elements) != 1 || got.Elements[0].Name != "x" {
		t.Fatalf("descriptor = %+v", got)
	}
}

func TestDescriptorRejectsStandardType(t *testing.T) {
	err := RegisterDescriptor(Descriptor{Type: MSPNA1, Elements: []Element{{Name: "x", Kind: ElementU8}}})
	if !errors.Is(err, ErrReservedType) {
		t.Fatalf("want ErrReservedType, got %v", err)
	}
}

func TestReservedTypeCanBeRegistered(t *testing.T) {
	const typ TypeID = 22 // reserved, not assigned
	if err := RegisterDescriptor(Descriptor{Type: typ, Elements: []Element{{Name: "x", Kind: ElementU8}}}); err != nil {
		t.Fatalf("register reserved: %v", err)
	}
	t.Cleanup(func() { Unregister(typ) })
}

func TestUnregisteredReservedTypeFallsBackToRaw(t *testing.T) {
	// Type 22 has no codec; it must round-trip as opaque bytes.
	in := &ASDU{Type: 22, Cause: Cause{Reason: COTSpontaneous}, CA: 1,
		Objects: []Object{&Raw{IOA: 9, Type: 22, Data: []byte{0xaa, 0xbb}}}}
	wire, err := in.Encode(IEC104Fields())
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	out, err := Decode(wire, IEC104Fields())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	raw, ok := out.Objects[0].(*Raw)
	if !ok {
		t.Fatalf("object is %T", out.Objects[0])
	}
	if !bytes.Equal(raw.Data, []byte{0xaa, 0xbb}) {
		t.Fatalf("data = % x", raw.Data)
	}
}
