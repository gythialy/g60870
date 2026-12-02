package iec

import (
	"bytes"
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// tag24 is the CP24 tag 8C 3C 1E: 15.500 s, minute 30. Only those two fields are
// on the wire, so the decoder puts the tag on a placeholder date.
func tag24() *CP56Time2a {
	return &CP56Time2a{At: time.Date(2000, 1, 1, 0, 30, 15, 500*int(time.Millisecond), time.Local)}
}

// tag56 is the CP56 tag 8C 3C 1E 09 9E 07 1A: 09:30:15.500 on Thursday, the
// 30th of July 2026.
func tag56() *CP56Time2a {
	return &CP56Time2a{At: time.Date(2026, 7, 30, 9, 30, 15, 500*int(time.Millisecond), time.Local)}
}

// wireVector is one literal frame, decoded and re-encoded by TestWireVectors.
// The octets are written out on purpose: a change to a codec has to show up
// here, not be mirrored from the encoder.
type wireVector struct {
	Type  TypeID
	Cause COT
	Hex   string
	Obj   Object
}

// wireVectors holds one frame per standard type, with the header CA 1, OA 0 and
// no sequence. Every vector carries exactly one information object, and the
// system and parameter vectors are in the standard form: no information object
// address between the header and the element.
//
// Two expectations look odd on purpose, because that is what the decoder
// returns: the quality descriptor of a single or double point reads bit 0, the
// value bit, as OV, and a command keeps the raw QU bits in Qual next to the
// decoded On/State/Step alias.
var wireVectors = []wireVector{
	{MSPNA1, COTSpontaneous, "01 01 03 00 01 00 01 00 00 21",
		&SinglePoint{IOA: 1, Val: true, Q: Quality{BL: true}}},
	{MSPTA1, COTSpontaneous, "02 01 03 00 01 00 02 00 00 81 8c 3c 1e",
		&SinglePoint{IOA: 2, Val: true, Q: Quality{NT: true}, T: tag24()}},
	{MDPNA1, COTSpontaneous, "03 01 03 00 01 00 03 00 00 42",
		&DoublePoint{IOA: 3, Val: 2, Q: Quality{SB: true}}},
	{MDPTA1, COTSpontaneous, "04 01 03 00 01 00 04 00 00 23 8c 3c 1e",
		&DoublePoint{IOA: 4, Val: 3, Q: Quality{BL: true}, T: tag24()}},
	{MSTNA1, COTSpontaneous, "05 01 03 00 01 00 05 00 00 85 40",
		&StepPosition{IOA: 5, Val: 5, Transient: true, Q: Quality{SB: true}}},
	{MSTTA1, COTSpontaneous, "06 01 03 00 01 00 06 00 00 05 20 8c 3c 1e",
		&StepPosition{IOA: 6, Val: 5, Q: Quality{BL: true}, T: tag24()}},
	{MBONA1, COTSpontaneous, "07 01 03 00 01 00 07 00 00 ef be ad de 80",
		&Bitstring32{IOA: 7, Val: 0xdeadbeef, Q: Quality{NT: true}}},
	{MBOTA1, COTSpontaneous, "08 01 03 00 01 00 08 00 00 04 03 02 01 01 8c 3c 1e",
		&Bitstring32{IOA: 8, Val: 0x01020304, Q: Quality{OV: true}, T: tag24()}},
	{MMENA1, COTSpontaneous, "09 01 03 00 01 00 09 00 00 2e fb 20",
		&Normalized{IOA: 9, Val: -1234, Q: Quality{BL: true}}},
	{MMETA1, COTSpontaneous, "0a 01 03 00 01 00 0a 00 00 d2 04 80 8c 3c 1e",
		&Normalized{IOA: 10, Val: 1234, Q: Quality{NT: true}, T: tag24()}},
	{MMENB1, COTSpontaneous, "0b 01 03 00 01 00 0b 00 00 1f ef 40",
		&Scaled{IOA: 11, Val: -4321, Q: Quality{SB: true}}},
	{MMETB1, COTSpontaneous, "0c 01 03 00 01 00 0c 00 00 e1 10 20 8c 3c 1e",
		&Scaled{IOA: 12, Val: 4321, Q: Quality{BL: true}, T: tag24()}},
	{MMENC1, COTSpontaneous, "0d 01 03 00 01 00 0d 00 00 00 00 60 40 01",
		&Float{IOA: 13, Val: 3.5, Q: Quality{OV: true}}},
	{MMETC1, COTSpontaneous, "0e 01 03 00 01 00 0e 00 00 00 00 a0 bf 80 8c 3c 1e",
		&Float{IOA: 14, Val: -1.25, Q: Quality{NT: true}, T: tag24()}},
	{MITNA1, COTSpontaneous, "0f 01 03 00 01 00 0f 00 00 2a 00 00 00 43",
		&Counter{IOA: 15, Count: 42, Seq: 3, Adjusted: true}},
	{MITTA1, COTSpontaneous, "10 01 03 00 01 00 10 00 00 ff ff ff ff 3f 8c 3c 1e",
		&Counter{IOA: 16, Count: -1, Seq: 31, Carry: true, T: tag24()}},
	{MEPTA1, COTSpontaneous, "11 01 03 00 01 00 11 00 00 01 78 00 8c 3c 1e",
		&ProtectionEvent{IOA: 17, Event: 1, Elapsed: 120, T: tag24()}},
	{MEPTB1, COTSpontaneous, "12 01 03 00 01 00 12 00 00 05 80 3c 00 8c 3c 1e",
		&ProtectionEvent{IOA: 18, Event: 5, Q: ProtectionQuality{NT: true}, Elapsed: 60, T: tag24()}},
	{MEPTC1, COTSpontaneous, "13 01 03 00 01 00 13 00 00 03 20 e8 03 8c 3c 1e",
		&ProtectionEvent{IOA: 19, Event: 3, Q: ProtectionQuality{BL: true}, Elapsed: 1000, T: tag24()}},
	{MPSNA1, COTSpontaneous, "14 01 03 00 01 00 14 00 00 03 00 01 00 80",
		&PackedSinglePoint{IOA: 20, SP: 0x0003, CD: 0x0001, Q: Quality{NT: true}}},
	{MMEND1, COTSpontaneous, "15 01 03 00 01 00 15 00 00 07 00",
		&Normalized{IOA: 21, Val: 7}},
	{MSPTB1, COTSpontaneous, "1e 01 03 00 01 00 1e 00 00 01 8c 3c 1e 09 9e 07 1a",
		&SinglePoint{IOA: 30, Val: true, Q: Quality{}, T: tag56()}},
	{MDPTB1, COTSpontaneous, "1f 01 03 00 01 00 1f 00 00 22 8c 3c 1e 09 9e 07 1a",
		&DoublePoint{IOA: 31, Val: 2, Q: Quality{BL: true}, T: tag56()}},
	{MSTTB1, COTSpontaneous, "20 01 03 00 01 00 20 00 00 81 80 8c 3c 1e 09 9e 07 1a",
		&StepPosition{IOA: 32, Val: 1, Transient: true, Q: Quality{NT: true}, T: tag56()}},
	{MBOTB1, COTSpontaneous, "21 01 03 00 01 00 21 00 00 ff ff 00 00 00 8c 3c 1e 09 9e 07 1a",
		&Bitstring32{IOA: 33, Val: 0x0000ffff, T: tag56()}},
	{MMETD1, COTSpontaneous, "22 01 03 00 01 00 22 00 00 ff ff 40 8c 3c 1e 09 9e 07 1a",
		&Normalized{IOA: 34, Val: -1, Q: Quality{SB: true}, T: tag56()}},
	{MMETE1, COTSpontaneous, "23 01 03 00 01 00 23 00 00 64 00 00 8c 3c 1e 09 9e 07 1a",
		&Scaled{IOA: 35, Val: 100, T: tag56()}},
	{MMETF1, COTSpontaneous, "24 01 03 00 01 00 24 00 00 00 00 48 41 01 8c 3c 1e 09 9e 07 1a",
		&Float{IOA: 36, Val: 12.5, Q: Quality{OV: true}, T: tag56()}},
	{MITTBB1, COTSpontaneous, "25 01 03 00 01 00 25 00 00 e8 03 00 00 85 8c 3c 1e 09 9e 07 1a",
		&Counter{IOA: 37, Count: 1000, Seq: 5, Invalid: true, T: tag56()}},
	{MEPTD1, COTSpontaneous, "26 01 03 00 01 00 26 00 00 02 f4 01 8c 3c 1e 09 9e 07 1a",
		&ProtectionEvent{IOA: 38, Event: 2, Elapsed: 500, T: tag56()}},
	{MEPTE1, COTSpontaneous, "27 01 03 00 01 00 27 00 00 06 20 fa 00 8c 3c 1e 09 9e 07 1a",
		&ProtectionEvent{IOA: 39, Event: 6, Q: ProtectionQuality{BL: true}, Elapsed: 250, T: tag56()}},
	{MEPTF1, COTSpontaneous, "28 01 03 00 01 00 28 00 00 04 40 ee 02 8c 3c 1e 09 9e 07 1a",
		&ProtectionEvent{IOA: 40, Event: 4, Q: ProtectionQuality{SB: true}, Elapsed: 750, T: tag56()}},

	{CSCNA1, COTActivation, "2d 01 06 00 01 00 2d 00 00 81",
		&SingleCommand{IOA: 45, On: true, Qual: CommandQualifier{Select: true, Qual: 0}}},
	{CDCNA1, COTActivation, "2e 01 06 00 01 00 2e 00 00 04",
		&DoubleCommand{IOA: 46, State: 2, Qual: CommandQualifier{Qual: 0}}},
	{CRCNA1, COTActivation, "2f 01 06 00 01 00 2f 00 00 82",
		&RegulatingStep{IOA: 47, Step: 1, Qual: CommandQualifier{Select: true, Qual: 0}}},
	{CSENA1, COTActivation, "30 01 06 00 01 00 30 00 00 01 18 fc",
		&Setpoint{IOA: 48, Kind: KindNormalized, N: -1000, Qual: SetpointQualifier{Qual: 1}}},
	{CSENB1, COTActivation, "31 01 06 00 01 00 31 00 00 00 2b 02",
		&Setpoint{IOA: 49, Kind: KindScaled, S: 555}},
	{CSENC1, COTActivation, "32 01 06 00 01 00 32 00 00 80 00 00 48 41",
		&Setpoint{IOA: 50, Kind: KindFloat, F: 12.5, Qual: SetpointQualifier{Select: true}}},
	{CBONA1, COTActivation, "33 01 06 00 01 00 33 00 00 0f 0f 0f 0f",
		&BitstringCommand{IOA: 51, Val: 0x0f0f0f0f}},
	{CSCTA1, COTActivation, "3a 01 06 00 01 00 3a 00 00 03 8c 3c 1e 09 9e 07 1a",
		&SingleCommand{IOA: 58, On: true, Qual: CommandQualifier{Qual: 2}, T: tag56()}},
	{CDCTA1, COTActivation, "3b 01 06 00 01 00 3b 00 00 04 8c 3c 1e 09 9e 07 1a",
		&DoubleCommand{IOA: 59, State: 2, Qual: CommandQualifier{Qual: 0}, T: tag56()}},
	{CRCTA1, COTActivation, "3c 01 06 00 01 00 3c 00 00 84 8c 3c 1e 09 9e 07 1a",
		&RegulatingStep{IOA: 60, Step: 2, Qual: CommandQualifier{Select: true, Qual: 0}, T: tag56()}},
	{CSETA1, COTActivation, "3d 01 06 00 01 00 3d 00 00 03 64 00 8c 3c 1e 09 9e 07 1a",
		&Setpoint{IOA: 61, Kind: KindNormalized, N: 100, Qual: SetpointQualifier{Qual: 3}, T: tag56()}},
	{CSETB1, COTActivation, "3e 01 06 00 01 00 3e 00 00 80 d5 fd 8c 3c 1e 09 9e 07 1a",
		&Setpoint{IOA: 62, Kind: KindScaled, S: -555, Qual: SetpointQualifier{Select: true}, T: tag56()}},
	{CSETC1, COTActivation, "3f 01 06 00 01 00 3f 00 00 05 00 00 48 c1 8c 3c 1e 09 9e 07 1a",
		&Setpoint{IOA: 63, Kind: KindFloat, F: -12.5, Qual: SetpointQualifier{Qual: 5}, T: tag56()}},
	{CBOTA1, COTActivation, "40 01 06 00 01 00 40 00 00 ff ff ff ff 8c 3c 1e 09 9e 07 1a",
		&BitstringCommand{IOA: 64, Val: 0xffffffff, T: tag56()}},

	{MEINA1, COTInitialized, "46 01 04 00 01 00 04",
		&EndOfInit{Cause: 4}},
	{CICNA1, COTActivation, "64 01 06 00 01 00 14",
		&Interrogation{QOI: 20}},
	{CCINA1, COTActivation, "65 01 06 00 01 00 05",
		&CounterInterrogation{QCC: 5}},
	{CRDNA1, COTRequest, "66 01 05 00 01 00 64 00 00",
		&Read{IOA: 100}},
	{CCSNA1, COTActivation, "67 01 06 00 01 00 8c 3c 1e 09 9e 07 1a",
		&ClockSync{T: *tag56()}},
	{CTSNA1, COTActivation, "68 01 06 00 01 00 aa 55",
		&TestCommand{Pattern: 0x55aa}},
	{CRPNA1, COTActivation, "69 01 06 00 01 00 01",
		&ResetProcess{QRP: 1}},
	{CCDNA1, COTActivation, "6a 01 06 00 01 00 f4 01",
		&DelayAcquisition{Elapsed: 500}},
	{CTSTA1, COTActivation, "6b 01 06 00 01 00 07 00 8c 3c 1e 09 9e 07 1a",
		&TestWithTime{Seq: 7, T: *tag56()}},
	{PMENA1, COTActivation, "6e 01 06 00 01 00 6e 00 00 18 fc 01",
		&Parameter{IOA: 110, Kind: KindNormalized, N: -1000, Qual: 1}},
	{PMENB1, COTActivation, "6f 01 06 00 01 00 6f 00 00 2b 02 02",
		&Parameter{IOA: 111, Kind: KindScaled, S: 555, Qual: 2}},
	{PMENC1, COTActivation, "70 01 06 00 01 00 70 00 00 00 00 48 41 03",
		&Parameter{IOA: 112, Kind: KindFloat, F: 12.5, Qual: 3}},
	{PACNA1, COTActivation, "71 01 06 00 01 00 71 00 00 02",
		&ParameterActivation{IOA: 113, QPA: 2}},

	{FFRNA1, COTSpontaneous, "78 01 03 00 01 00 78 00 00 01 01 02 03 80",
		&FileReady{IOA: 120, NOF: 1, LOF: 0x030201, FRQ: 0x80}},
	{FSRNA1, COTSpontaneous, "79 01 03 00 01 00 79 00 00 02 03 02 01 00 81",
		&FileSectionReady{IOA: 121, NOF: 2, NOS: 3, LOS: 0x000102, SRQ: 0x81}},
	{FSCNA1, COTSpontaneous, "7a 01 03 00 01 00 7a 00 00 04 05 01",
		&FileCall{IOA: 122, NOF: 4, NOS: 5, SCQ: 1}},
	{FLSNA1, COTSpontaneous, "7b 01 03 00 01 00 7b 00 00 06 07 02 a5",
		&FileLastSection{IOA: 123, NOF: 6, NOS: 7, LSQ: 2, CHS: 0xa5}},
	{FAFNA1, COTSpontaneous, "7c 01 03 00 01 00 7c 00 00 08 09 03",
		&FileAck{IOA: 124, NOF: 8, NOS: 9, AFQ: 3}},
	{FSGNA1, COTSpontaneous, "7d 01 03 00 01 00 7d 00 00 0a 0b 04 00 00 de ad be ef",
		&FileSegment{IOA: 125, NOF: 10, NOS: 11, LOS: 4, Data: []byte{0xde, 0xad, 0xbe, 0xef}}},
	{FDRTA1, COTSpontaneous, "7e 01 03 00 01 00 7e 00 00 0c 03 02 01 04 01 02",
		&FileDirectory{IOA: 126, NOF: 12, LOF: 0x010203, FRQ: 4, Data: []byte{0x01, 0x02}}},
	{FSCNB1, COTSpontaneous, "7f 01 03 00 01 00 7f 00 00 0d",
		&FileQueryLog{IOA: 127, NOF: 13}},
}

// TestWireVectors decodes each golden frame, checks the header it declares and
// the element field by field, then re-encodes it to the same octets.
func TestWireVectors(t *testing.T) {
	fl := IEC104Fields()
	for _, v := range wireVectors {
		t.Run(v.Type.String(), func(t *testing.T) {
			wire := unhex(t, v.Hex)
			got, err := Decode(wire, fl)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if got.Type != v.Type {
				t.Fatalf("type %s, want %s", got.Type, v.Type)
			}
			if got.Cause.Reason != v.Cause || got.Cause.PN || got.Cause.Test {
				t.Fatalf("cause %s, want COT(%d)", got.Cause, uint8(v.Cause))
			}
			if got.CA != 1 || got.OA != 0 || got.SQ {
				t.Fatalf("header CA=%d OA=%d SQ=%v, want CA=1 OA=0 SQ=false", got.CA, got.OA, got.SQ)
			}
			if len(got.Objects) != 1 {
				t.Fatalf("%d objects, want 1", len(got.Objects))
			}
			if !reflect.DeepEqual(got.Objects[0], v.Obj) {
				t.Fatalf("element differs:\n got %+v\nwant %+v", got.Objects[0], v.Obj)
			}
			again, err := got.AppendTo(make([]byte, 0, len(wire)), fl)
			if err != nil {
				t.Fatalf("re-encode: %v", err)
			}
			if !bytes.Equal(again, wire) {
				t.Fatalf("re-encode differs:\n got % x\nwant % x", again, wire)
			}
		})
	}
}

// TestAddrlessVectorsAcceptAddressBearingForm covers the older form a peer may
// still send: the same element, preceded by an information object address the
// standard does not define. Decoding keeps the address it read, and re-encoding
// returns the standard form.
func TestAddrlessVectorsAcceptAddressBearingForm(t *testing.T) {
	fl := IEC104Fields()
	for _, v := range wireVectors {
		if !v.Type.addrless() {
			continue
		}
		t.Run(v.Type.String(), func(t *testing.T) {
			std := unhex(t, v.Hex)
			// Type, VSQ, COT, CA: IEC104Fields puts no OA in the header.
			header := 2 + fl.COT + fl.CA
			legacy := make([]byte, 0, len(std)+fl.IOA)
			legacy = append(legacy, std[:header]...)
			legacy = append(legacy, make([]byte, fl.IOA)...)
			legacy = append(legacy, std[header:]...)

			got, err := Decode(legacy, fl)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if len(got.Objects) != 1 {
				t.Fatalf("%d objects, want 1", len(got.Objects))
			}
			if !reflect.DeepEqual(got.Objects[0], v.Obj) {
				t.Fatalf("element differs:\n got %+v\nwant %+v", got.Objects[0], v.Obj)
			}
			again, err := got.AppendTo(make([]byte, 0, len(std)), fl)
			if err != nil {
				t.Fatalf("re-encode: %v", err)
			}
			if !bytes.Equal(again, std) {
				t.Fatalf("re-encode is not the standard form:\n got % x\nwant % x", again, std)
			}
		})
	}
}

// TestAddrlessElementLengths keeps addrlessElement in step with the codecs: the
// decoder sizes the element to tell the two forms apart, so the encoder has to
// produce exactly that many octets.
func TestAddrlessElementLengths(t *testing.T) {
	fl := IEC104Fields()
	header := 2 + fl.COT + fl.CA
	for _, v := range wireVectors {
		if !v.Type.addrless() {
			continue
		}
		a := &ASDU{Type: v.Type, Cause: Cause{Reason: v.Cause}, CA: 1, Objects: []Object{v.Obj}}
		b, err := a.Encode(fl)
		if err != nil {
			t.Fatalf("%s: encode: %v", v.Type, err)
		}
		if got, want := len(b)-header, addrlessElement(v.Type); got != want {
			t.Errorf("%s: element is %d octets, addrlessElement says %d", v.Type, got, want)
		}
	}
}

// TestAddrlessShapeIsEnforced pins the shape rule on both sides: one object,
// no sequence.
func TestAddrlessShapeIsEnforced(t *testing.T) {
	fl := IEC104Fields()
	obj := &Interrogation{QOI: 20}
	cases := []struct {
		name string
		a    *ASDU
	}{
		{"sequence", &ASDU{Type: CICNA1, Cause: Cause{Reason: COTActivation}, CA: 1, SQ: true,
			Objects: []Object{obj}}},
		{"two objects", &ASDU{Type: CICNA1, Cause: Cause{Reason: COTActivation}, CA: 1,
			Objects: []Object{obj, &Interrogation{IOA: 1, QOI: 20}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := c.a.Encode(fl); !errors.Is(err, ErrNotPermitted) {
				t.Fatalf("encode: %v, want ErrNotPermitted", err)
			}
		})
	}

	if _, err := Decode(unhex(t, "64 02 06 00 01 00 14 14"), fl); !errors.Is(err, ErrNotPermitted) {
		t.Fatalf("decode of n=2: %v, want ErrNotPermitted", err)
	}
}

// TestAddrlessRejectsAWrongLength keeps a truncated or padded element from
// being read as whichever form happens to fit.
func TestAddrlessRejectsAWrongLength(t *testing.T) {
	fl := IEC104Fields()
	for _, hex := range []string{
		"64 01 06 00 01 00",       // no QOI at all
		"64 01 06 00 01 00 14 ff", // QOI plus a stray octet
	} {
		if _, err := Decode(unhex(t, hex), fl); err == nil {
			t.Fatalf("%s: decoded, want a length error", hex)
		}
	}
}

// TestWireVectorsCoverStandardTypes is the table gate: every assigned standard
// type has a vector and every vector is a standard type, so a type added to
// typeid.go without a golden frame fails here. An id inside a standard category
// that stands for no type carries no vector.
func TestWireVectorsCoverStandardTypes(t *testing.T) {
	have := make(map[TypeID]bool, len(wireVectors))
	for _, v := range wireVectors {
		if have[v.Type] {
			t.Errorf("%s has more than one vector", v.Type)
		}
		have[v.Type] = true
		if c := v.Type.Category(); c == CatReserved || c == CatPrivate {
			t.Errorf("%s is not a standard type", v.Type)
		}
	}
	for i := 0; i < 256; i++ {
		typ := TypeID(i)
		switch typ.Category() {
		case CatReserved, CatPrivate:
			continue
		}
		if _, assigned := typeNames[typ]; !assigned {
			continue
		}
		if !have[typ] {
			t.Errorf("%s has no wire vector", typ)
		}
	}
}

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatalf("vector %q: %v", s, err)
	}
	return b
}
