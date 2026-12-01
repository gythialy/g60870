package iec

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

func roundTrip(t *testing.T, a *ASDU, fl FieldLengths) *ASDU {
	t.Helper()
	b, err := a.Encode(fl)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	got, err := Decode(b, fl)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	again, err := got.AppendTo(make([]byte, 0, 255), fl)
	if err != nil {
		t.Fatalf("re-encode: %v", err)
	}
	if !bytes.Equal(b, again) {
		t.Fatalf("round trip differs:\n want % x\n  got % x", b, again)
	}
	return got
}

func TestHeaderRoundTrip(t *testing.T) {
	fl := IEC104Fields()
	a := &ASDU{
		Type:  CICNA1,
		Cause: Cause{Reason: COTActivation},
		CA:    1,
		Objects: []Object{
			&Interrogation{IOA: 0, QOI: 20},
		},
	}
	b, err := a.Encode(fl)
	if err != nil {
		t.Fatal(err)
	}
	// 64 01 06 00 01 00 | 00 00 00 14
	want := []byte{0x64, 0x01, 0x06, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x14}
	if !bytes.Equal(b, want) {
		t.Fatalf("got % x, want % x", b, want)
	}
	roundTrip(t, a, fl)
}

func TestMonitorTypesRoundTrip(t *testing.T) {
	fl := IEC104Fields()
	ts := time.Date(2026, 12, 1, 9, 30, 15, 500*int(time.Millisecond), time.Local)

	cases := []*ASDU{
		{Type: MSPNA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
			&SinglePoint{IOA: 100, Val: true, Q: Quality{BL: true}}}},
		{Type: MDPNA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
			&DoublePoint{IOA: 101, Val: 2}}},
		{Type: MSTNA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
			&StepPosition{IOA: 102, Val: -3, Transient: true}}},
		{Type: MBONA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
			&Bitstring32{IOA: 103, Val: 0xdeadbeef}}},
		{Type: MMENA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
			&Normalized{IOA: 104, Val: -1234}}},
		{Type: MMEND1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
			&Normalized{IOA: 105, Val: 77}}},
		{Type: MMENB1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
			&Scaled{IOA: 106, Val: 4321}}},
		{Type: MMENC1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
			&Float{IOA: 107, Val: 3.5}}},
		{Type: MITNA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
			&Counter{IOA: 108, Count: 42, Seq: 3, Adjusted: true}}},
		{Type: MPSNA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
			&PackedSinglePoint{IOA: 109, SP: 0x0003, CD: 0x0001}}},
		{Type: MEPTA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
			&ProtectionEvent{IOA: 110, Event: 0x01, Elapsed: 120, T: CP56From(ts).ptr()}}},
		{Type: MEPTB1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
			&ProtectionEvent{IOA: 111, Event: 0x05, Q: ProtectionQuality{NT: true}, Elapsed: 60, T: CP56From(ts).ptr()}}},
		{Type: MSPTB1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
			&SinglePoint{IOA: 112, Val: true, T: CP56From(ts).ptr()}}},
		{Type: MMETF1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
			&Float{IOA: 113, Val: -1.25, T: CP56From(ts).ptr()}}},
		{Type: MEINA1, Cause: Cause{Reason: COTInitialized}, CA: 1, Objects: []Object{
			&EndOfInit{IOA: 0, Cause: 4}}},
	}
	for _, a := range cases {
		a := a
		t.Run(a.Type.String(), func(t *testing.T) {
			roundTrip(t, a, fl)
		})
	}
}

func TestControlTypesRoundTrip(t *testing.T) {
	fl := IEC104Fields()
	ts := time.Date(2026, 12, 1, 9, 30, 15, 0, time.Local)
	cases := []*ASDU{
		{Type: CSCNA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&SingleCommand{IOA: 6001, On: true, Qual: CommandQualifier{Select: true}}}},
		{Type: CDCTA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&DoubleCommand{IOA: 6002, State: 2, T: CP56From(ts).ptr()}}},
		{Type: CRCNA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&RegulatingStep{IOA: 6003, Step: 1}}},
		{Type: CSENA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&Setpoint{IOA: 6004, Kind: KindNormalized, N: -1000, Qual: SetpointQualifier{Qual: 1}}}},
		{Type: CSENB1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&Setpoint{IOA: 6005, Kind: KindScaled, S: 555}}},
		{Type: CSETC1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&Setpoint{IOA: 6006, Kind: KindFloat, F: 12.5, T: CP56From(ts).ptr()}}},
		{Type: CBONA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&BitstringCommand{IOA: 6007, Val: 0x0f0f0f0f}}},
		{Type: CCSNA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&ClockSync{IOA: 0, T: CP56From(ts)}}},
		{Type: CTSTA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&TestWithTime{IOA: 0, Seq: 7, T: CP56From(ts)}}},
		{Type: PACNA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&ParameterActivation{IOA: 5, QPA: 2}}},
	}
	for _, a := range cases {
		a := a
		t.Run(a.Type.String(), func(t *testing.T) {
			roundTrip(t, a, fl)
		})
	}
}

func TestSequenceRoundTrip(t *testing.T) {
	fl := IEC104Fields()
	a := &ASDU{Type: MMENC1, Cause: Cause{Reason: COTInterrogatedStation}, CA: 1, SQ: true}
	for i := 0; i < 3; i++ {
		a.Objects = append(a.Objects, &Float{IOA: uint32(4001 + i), Val: float32(i) + 0.5})
	}
	got := roundTrip(t, a, fl)
	if !got.SQ || len(got.Objects) != 3 {
		t.Fatalf("sequence lost: sq=%v n=%d", got.SQ, len(got.Objects))
	}
	for i, o := range got.Objects {
		if o.Addr() != uint32(4001+i) {
			t.Fatalf("address %d = %d", i, o.Addr())
		}
	}

	a.Objects[2].(*Float).IOA = 5000
	if _, err := a.Encode(fl); !errors.Is(err, ErrSequenceAddr) {
		t.Fatalf("want ErrSequenceAddr, got %v", err)
	}
}

func TestCommandWithSequenceRejected(t *testing.T) {
	fl := IEC104Fields()
	a := &ASDU{Type: CSCNA1, Cause: Cause{Reason: COTActivation}, CA: 1, SQ: true,
		Objects: []Object{&SingleCommand{IOA: 1}}}
	if _, err := a.Encode(fl); !errors.Is(err, ErrNotPermitted) {
		t.Fatalf("want ErrNotPermitted, got %v", err)
	}
}

func TestFieldLengths(t *testing.T) {
	if err := (FieldLengths{COT: 3, CA: 1, IOA: 1}).Validate(); !errors.Is(err, ErrFieldLength) {
		t.Fatalf("want field length error, got %v", err)
	}
	if err := (FieldLengths{COT: 2, CA: 2, IOA: 4}).Validate(); !errors.Is(err, ErrFieldLength) {
		t.Fatalf("want field length error, got %v", err)
	}
	fl := DL5101Fields()
	b, err := (&ASDU{Type: MSPNA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1,
		Objects: []Object{&SinglePoint{IOA: 300}}}).Encode(fl)
	if err != nil {
		t.Fatal(err)
	}
	// 1 COT + 1 CA + 2 IOA
	if len(b) != 1+1+1+1+1+2 {
		t.Fatalf("unexpected 101 frame length %d: % x", len(b), b)
	}
	if _, err := Decode(b, fl); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateTypeRoundTrip(t *testing.T) {
	fl := IEC104Fields()
	a := &ASDU{Type: TypeID(200), Cause: Cause{Reason: COTSpontaneous}, CA: 1,
		Objects: []Object{&Raw{IOA: 9, Type: 200, Data: []byte{0xde, 0xad, 0xbe, 0xef}}}}
	got := roundTrip(t, a, fl)
	if _, ok := got.Objects[0].(*Raw); !ok {
		t.Fatalf("expected Raw, got %T", got.Objects[0])
	}
}

func TestRegisterRejectsStandardType(t *testing.T) {
	if err := Register(MSPNA1, Codec{Decode: nil, Encode: nil}); !errors.Is(err, ErrReservedType) {
		t.Fatalf("want ErrReservedType, got %v", err)
	}
}

// ptr returns a pointer to the tag, for compact literals.
func (c CP56Time2a) ptr() *CP56Time2a { return &c }
