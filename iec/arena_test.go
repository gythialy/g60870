package iec

import (
	"reflect"
	"testing"
	"time"
)

// arenaCorpus returns one ASDU per object family, so every arena slice is
// decoded at least once from a real frame rather than from a constructed value.
func arenaCorpus(t *testing.T) []*ASDU {
	t.Helper()
	ts := time.Date(2026, 12, 1, 9, 30, 15, 500*int(time.Millisecond), time.Local)
	cause := Cause{Reason: COTSpontaneous}

	sq := &ASDU{Type: MMENC1, Cause: cause, CA: 1, SQ: true}
	for i := range 3 {
		sq.Objects = append(sq.Objects, &Float{IOA: uint32(4001 + i), Val: float32(i) + 0.5})
	}

	return []*ASDU{
		{Type: MSPNA1, Cause: cause, CA: 1, Objects: []Object{
			&SinglePoint{IOA: 100, Val: true, Q: Quality{BL: true}},
			&SinglePoint{IOA: 200},
			&SinglePoint{IOA: 300, Val: true, Q: Quality{NT: true}},
		}},
		{Type: MSPTA1, Cause: cause, CA: 1, Objects: []Object{
			&SinglePoint{IOA: 101, Val: true, T: new(CP56From(ts))},
		}},
		{Type: MSPTB1, Cause: cause, CA: 1, Objects: []Object{
			&SinglePoint{IOA: 102, Val: true, Q: Quality{SB: true}, T: new(CP56From(ts))},
		}},
		{Type: MDPNA1, Cause: cause, CA: 1, Objects: []Object{
			&DoublePoint{IOA: 103, Val: 2, Q: Quality{OV: true}},
		}},
		{Type: MDPTB1, Cause: cause, CA: 1, Objects: []Object{
			&DoublePoint{IOA: 104, Val: 1, T: new(CP56From(ts))},
		}},
		{Type: MSTTB1, Cause: cause, CA: 1, Objects: []Object{
			&StepPosition{IOA: 105, Val: 3, Transient: true, Q: Quality{SB: true}, T: new(CP56From(ts))},
		}},
		{Type: MBONA1, Cause: cause, CA: 1, Objects: []Object{
			&Bitstring32{IOA: 106, Val: 0xdeadbeef, Q: Quality{OV: true}},
		}},
		{Type: MMENA1, Cause: cause, CA: 1, Objects: []Object{
			&Normalized{IOA: 107, Val: -1000, Q: Quality{BL: true}},
		}},
		{Type: MMEND1, Cause: cause, CA: 1, Objects: []Object{
			&Normalized{IOA: 108, Val: 100},
		}},
		{Type: MMETD1, Cause: cause, CA: 1, Objects: []Object{
			&Normalized{IOA: 109, Val: 100, Q: Quality{SB: true}, T: new(CP56From(ts))},
		}},
		{Type: MMENB1, Cause: cause, CA: 1, Objects: []Object{
			&Scaled{IOA: 110, Val: 1234, Q: Quality{NT: true}},
		}},
		{Type: MMETE1, Cause: cause, CA: 1, Objects: []Object{
			&Scaled{IOA: 111, Val: 5, Q: Quality{OV: true}, T: new(CP56From(ts))},
		}},
		sq,
		{Type: MITNA1, Cause: cause, CA: 1, Objects: []Object{
			&Counter{IOA: 112, Count: -5, Seq: 3, Carry: true, Adjusted: true, Invalid: true},
		}},
		{Type: MITTBB1, Cause: cause, CA: 1, Objects: []Object{
			&Counter{IOA: 113, Count: 7, T: new(CP56From(ts))},
		}},
		{Type: MPSNA1, Cause: cause, CA: 1, Objects: []Object{
			&PackedSinglePoint{IOA: 114, SP: 0x0f0f, CD: 0xf0f0, Q: Quality{BL: true}},
		}},
		{Type: MEPTB1, Cause: cause, CA: 1, Objects: []Object{
			&ProtectionEvent{IOA: 115, Event: 0x81, Q: ProtectionQuality{SB: true}, Elapsed: 250,
				T: new(CP56From(ts))},
		}},
		{Type: MEPTF1, Cause: cause, CA: 1, Objects: []Object{
			&ProtectionEvent{IOA: 116, Event: 0x03, Q: ProtectionQuality{IV: true}, Elapsed: 10,
				T: new(CP56From(ts))},
		}},
		{Type: MEINA1, Cause: cause, CA: 1, Objects: []Object{&EndOfInit{IOA: 0, Cause: 1}}},
		{Type: CSCNA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&SingleCommand{IOA: 6001, On: true, Qual: CommandQualifier{Select: true}},
		}},
		{Type: CDCTA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&DoubleCommand{IOA: 6002, State: 2, T: new(CP56From(ts))},
		}},
		{Type: CRCNA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&RegulatingStep{IOA: 6003, Step: 1},
		}},
		{Type: CSENA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&Setpoint{IOA: 6004, Kind: KindNormalized, N: -1000, Qual: SetpointQualifier{Qual: 1}},
		}},
		{Type: CSENB1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&Setpoint{IOA: 6005, Kind: KindScaled, S: 555},
		}},
		{Type: CSETC1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&Setpoint{IOA: 6006, Kind: KindFloat, F: 12.5, T: new(CP56From(ts))},
		}},
		{Type: CBONA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&BitstringCommand{IOA: 6007, Val: 0x0f0f0f0f},
		}},
		{Type: CICNA1, Cause: Cause{Reason: COTInterrogatedStation}, CA: 1, Objects: []Object{
			&Interrogation{IOA: 0, QOI: 20},
		}},
		{Type: CCINA1, Cause: Cause{Reason: COTInterrogatedStation}, CA: 1, Objects: []Object{
			&CounterInterrogation{IOA: 0, QCC: 5},
		}},
		{Type: CRDNA1, Cause: Cause{Reason: COTRequest}, CA: 1, Objects: []Object{
			&Read{IOA: 5000},
		}},
		{Type: CCSNA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&ClockSync{IOA: 0, T: CP56From(ts)},
		}},
		{Type: CTSNA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&TestCommand{IOA: 0, Pattern: 0x55aa},
		}},
		{Type: CRPNA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&ResetProcess{IOA: 0, QRP: 2},
		}},
		{Type: CCDNA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&DelayAcquisition{IOA: 0, Elapsed: 300},
		}},
		{Type: CTSTA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&TestWithTime{IOA: 0, Seq: 7, T: CP56From(ts)},
		}},
		{Type: PMENA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&Parameter{IOA: 10, Kind: KindNormalized, N: 100, Qual: 2},
		}},
		{Type: PMENB1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&Parameter{IOA: 11, Kind: KindScaled, S: -3, Qual: 1},
		}},
		{Type: PMENC1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&Parameter{IOA: 12, Kind: KindFloat, F: 2.75},
		}},
		{Type: PACNA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{
			&ParameterActivation{IOA: 5, QPA: 2},
		}},
		{Type: TypeID(200), Cause: cause, CA: 1, Objects: []Object{
			&Raw{IOA: 9, Type: 200, Data: []byte{0xde, 0xad, 0xbe, 0xef}},
		}},
		{Type: FFRNA1, Cause: cause, CA: 1, Objects: []Object{
			&File{IOA: 20, Data: []byte{1, 2, 3, 4, 5}},
		}},
	}
}

// TestDecodeArenaMatchesDecodeInto is the correctness gate for the arena: the
// same frame must produce the same ASDU through both paths, object by object.
func TestDecodeArenaMatchesDecodeInto(t *testing.T) {
	fl := IEC104Fields()
	ar := &Arena{}
	buf := make([]Object, 0, maxObjects)
	for _, want := range arenaCorpus(t) {
		t.Run(want.Type.String(), func(t *testing.T) {
			wire, err := want.AppendTo(make([]byte, 0, 255), fl)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			got, err := DecodeArena(&ASDU{}, buf, ar, wire, fl)
			if err != nil {
				t.Fatalf("decode into arena: %v", err)
			}
			ref, err := DecodeInto(&ASDU{}, nil, wire, fl)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if !reflect.DeepEqual(got, ref) {
				t.Fatalf("arena decode differs:\n arena %+v\n  heap %+v", got, ref)
			}
			if len(got.Objects) != len(want.Objects) {
				t.Fatalf("%d objects, want %d", len(got.Objects), len(want.Objects))
			}
		})
	}
}

// TestArenaReserveOnlyGrowsOneType pins the property that makes an arena shared
// between several live ASDUs safe: reserving for one type leaves the others
// untouched.
func TestArenaReserveOnlyGrowsOneType(t *testing.T) {
	ar := &Arena{}
	ar.Reserve(MSPNA1, 4)
	ar.Reserve(MDPNA1, 8)
	if cap(ar.single) != 4 || len(ar.single) != 0 {
		t.Fatalf("single: cap %d len %d, want cap 4 len 0", cap(ar.single), len(ar.single))
	}
	if cap(ar.double) != 8 {
		t.Fatalf("double: cap %d, want 8", cap(ar.double))
	}
	// A wider reservation re-slices to zero, so a caller must not hold objects
	// across it. That is what Reserve documents; assert the length reset here.
	ar.Reserve(MSPNA1, 2)
	if len(ar.single) != 0 || cap(ar.single) < 2 {
		t.Fatalf("single after re-reserve: cap %d len %d", cap(ar.single), len(ar.single))
	}
}

// TestDecodeArenaIsAllocationFree is the durable form of the benchmark gate: the
// arena path allocates nothing for the shapes the protocol actually carries.
func TestDecodeArenaIsAllocationFree(t *testing.T) {
	fl := IEC104Fields()
	for _, c := range benchArenaASDUs {
		t.Run(c.name, func(t *testing.T) {
			wire, err := benchASDU(c.n, c.sq).AppendTo(make([]byte, 0, 1024), fl)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			dst := &ASDU{}
			buf := make([]Object, 0, benchObjects)
			ar := &Arena{}
			// One decode first: it reserves the arena, which is the allocation a
			// caller pays once rather than per frame.
			if _, err := DecodeArena(dst, buf, ar, wire, fl); err != nil {
				t.Fatalf("warm-up decode: %v", err)
			}
			allocs := testing.AllocsPerRun(100, func() {
				if _, err := DecodeArena(dst, buf, ar, wire, fl); err != nil {
					t.Fatalf("decode: %v", err)
				}
			})
			if allocs != 0 {
				t.Fatalf("%.0f allocs per decode, want 0", allocs)
			}
		})
	}
}

// TestDecodeArenaReservesFromDeclaredCount checks the arena is sized from the
// frame's object count, not from what the caller happened to reserve.
func TestDecodeArenaReservesFromDeclaredCount(t *testing.T) {
	fl := IEC104Fields()
	wire, err := benchASDU(benchObjects, true).AppendTo(make([]byte, 0, 1024), fl)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	ar := &Arena{}
	if _, err := DecodeArena(&ASDU{}, make([]Object, 0, benchObjects), ar, wire, fl); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if cap(ar.single) < benchObjects {
		t.Fatalf("arena reserved %d objects, want %d", cap(ar.single), benchObjects)
	}
}
