package iec

import (
	"bytes"
	"errors"
	"testing"
)

func TestRegisterRawRoundTrip(t *testing.T) {
	const typ TypeID = 200
	if err := RegisterRaw(typ); err != nil {
		t.Fatalf("register: %v", err)
	}
	t.Cleanup(func() { Unregister(typ) })

	in := &ASDU{
		Type:  typ,
		Cause: Cause{Reason: COTSpontaneous},
		CA:    1,
		Objects: []Object{
			&RawObject{IOA: 7, Data: []byte{0xde, 0xad, 0xbe, 0xef}},
		},
	}
	wire, err := in.AppendTo(nil, IEC104Fields())
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	out, err := Decode(wire, IEC104Fields())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Type != typ || len(out.Objects) != 1 {
		t.Fatalf("type=%s objects=%d", out.Type, len(out.Objects))
	}
	raw, ok := out.Objects[0].(*RawObject)
	if !ok {
		t.Fatalf("object is %T, want *RawObject", out.Objects[0])
	}
	if raw.IOA != 7 || !bytes.Equal(raw.Data, []byte{0xde, 0xad, 0xbe, 0xef}) {
		t.Fatalf("object = %+v", raw)
	}
}

func TestRegisterRawRejectsStandardType(t *testing.T) {
	if err := RegisterRaw(MSPNA1); !errors.Is(err, ErrReservedType) {
		t.Fatalf("want ErrReservedType, got %v", err)
	}
}

func TestRawCodecRejectsWrongObject(t *testing.T) {
	const typ TypeID = 201
	if err := RegisterRaw(typ); err != nil {
		t.Fatalf("register: %v", err)
	}
	t.Cleanup(func() { Unregister(typ) })

	a := &ASDU{
		Type:    typ,
		Cause:   Cause{Reason: COTSpontaneous},
		CA:      1,
		Objects: []Object{&SinglePoint{IOA: 1}},
	}
	if _, err := a.AppendTo(nil, IEC104Fields()); err == nil {
		t.Fatal("expected a type error for a non-raw object")
	}
}
