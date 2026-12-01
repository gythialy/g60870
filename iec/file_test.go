package iec

import (
	"bytes"
	"errors"
	"reflect"
	"testing"
)

// fileObjects is one canonical object per file transfer type. A type missing
// here has no codec case, which is what TestFileTypesHaveCodec checks.
var fileObjects = map[TypeID]Object{
	FFRNA1: &FileReady{IOA: 1, NOF: 0x0a, LOF: 0xffffff, FRQ: 0x80},
	FSRNA1: &FileSectionReady{IOA: 2, NOF: 3, NOS: 4, LOS: 0x010203, SRQ: 0x81},
	FSCNA1: &FileCall{IOA: 3, NOF: 5, NOS: 6, SCQ: 0x01},
	FLSNA1: &FileLastSection{IOA: 4, NOF: 7, NOS: 8, LSQ: 0x02, CHS: 0xa5},
	FAFNA1: &FileAck{IOA: 5, NOF: 9, NOS: 10, AFQ: 0x03},
	FSGNA1: &FileSegment{IOA: 6, NOF: 11, NOS: 12, LOS: 0x000004, Data: []byte{0xde, 0xad, 0xbe, 0xef}},
	FDRTA1: &FileDirectory{IOA: 7, NOF: 13, LOF: 0x000102, FRQ: 0x04, Data: []byte{0x01, 0x02}},
	FSCNB1: &FileQueryLog{IOA: 8, NOF: 14},
}

// TestFileTypesRoundTrip encodes and decodes every file transfer type and
// compares the element field by field, so a field written in the wrong order or
// width shows up as a value mismatch, not only as a length one.
func TestFileTypesRoundTrip(t *testing.T) {
	fl := IEC104Fields()
	for typ := FFRNA1; typ <= FSCNB1; typ++ {
		want, ok := fileObjects[typ]
		if !ok {
			t.Fatalf("%s has no test object: the type has no codec case", typ)
		}
		t.Run(typ.String(), func(t *testing.T) {
			a := &ASDU{Type: typ, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{want}}
			got := roundTrip(t, a, fl)
			if len(got.Objects) != 1 {
				t.Fatalf("%d objects, want 1", len(got.Objects))
			}
			if !reflect.DeepEqual(got.Objects[0], want) {
				t.Fatalf("element differs:\n got %+v\nwant %+v", got.Objects[0], want)
			}
			if got.Objects[0].Addr() != want.Addr() {
				t.Fatalf("address %d, want %d", got.Objects[0].Addr(), want.Addr())
			}
		})
	}
}

// TestFileTypesHaveCodec is the table gate: every type identifier in the file
// category must decode to its own object. A type without a codec case would
// either fail to decode or come back as *Raw, which is the silent fallthrough
// this pins down.
func TestFileTypesHaveCodec(t *testing.T) {
	fl := IEC104Fields()
	for typ := FFRNA1; typ <= FSCNB1; typ++ {
		want, ok := fileObjects[typ]
		if !ok {
			t.Fatalf("no codec case for %s", typ)
		}
		t.Run(typ.String(), func(t *testing.T) {
			a := &ASDU{Type: typ, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{want}}
			wire, err := a.Encode(fl)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			got, err := Decode(wire, fl)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			switch got.Objects[0].(type) {
			case *Raw, *File:
				t.Fatalf("%s decoded to %T: no codec, silent fallthrough", typ, got.Objects[0])
			}
			if g, w := reflect.TypeOf(got.Objects[0]), reflect.TypeOf(want); g != w {
				t.Fatalf("%s decoded to %s, want %s", typ, g, w)
			}
		})
	}

	// The table must cover the whole category, so adding a file type to typeid
	// without a codec and a corpus entry fails here.
	inCategory := 0
	for typ := TypeID(120); typ <= 127; typ++ {
		if typ.Category() == CatFile {
			inCategory++
		}
	}
	if len(fileObjects) != inCategory {
		t.Fatalf("table covers %d types, the file category has %d", len(fileObjects), inCategory)
	}
}

// TestFileWireLayout pins the octets of two file types: field order, and the
// 24-bit width of LOF and LOS.
func TestFileWireLayout(t *testing.T) {
	fl := IEC104Fields()

	fr := &ASDU{Type: FFRNA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
		&FileReady{IOA: 5, NOF: 0x01, LOF: 0x030201, FRQ: 0x80}}}
	got, err := fr.Encode(fl)
	if err != nil {
		t.Fatal(err)
	}
	// type, vsq, cot, oa, ca, ioa, nof, lof, frq
	want := []byte{0x78, 0x01, 0x03, 0x00, 0x01, 0x00, 0x05, 0x00, 0x00, 0x01, 0x01, 0x02, 0x03, 0x80}
	if !bytes.Equal(got, want) {
		t.Fatalf("F_FR_NA_1:\n got % x\nwant % x", got, want)
	}

	sg := &ASDU{Type: FSGNA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
		&FileSegment{IOA: 5, NOF: 0x02, NOS: 0x03, LOS: 0x05, Data: []byte{0xaa, 0xbb}}}}
	got, err = sg.Encode(fl)
	if err != nil {
		t.Fatal(err)
	}
	// type, vsq, cot, oa, ca, ioa, nof, nos, los, segment
	want = []byte{0x7d, 0x01, 0x03, 0x00, 0x01, 0x00, 0x05, 0x00, 0x00, 0x02, 0x03, 0x05, 0x00, 0x00, 0xaa, 0xbb}
	if !bytes.Equal(got, want) {
		t.Fatalf("F_SG_NA_1:\n got % x\nwant % x", got, want)
	}
}

// TestFileSegmentPayloadSizes covers the empty and the largest payload a single
// frame can carry, for both segment-bearing types.
func TestFileSegmentPayloadSizes(t *testing.T) {
	fl := IEC104Fields()
	for _, typ := range []TypeID{FSGNA1, FDRTA1} {
		for _, n := range []int{0, 255} {
			payload := make([]byte, n)
			for i := range payload {
				payload[i] = byte(i)
			}
			a := &ASDU{Type: typ, Cause: Cause{Reason: COTSpontaneous}, CA: 1,
				Objects: []Object{fileSegmentObject(typ, payload)}}
			got := roundTrip(t, a, fl)
			data := fileSegmentData(t, got.Objects[0])
			if len(data) != n {
				t.Fatalf("%s with %d octets decoded %d", typ, n, len(data))
			}
			if !bytes.Equal(data, payload) {
				t.Fatalf("%s payload not preserved verbatim", typ)
			}
		}
	}
}

// TestFileSegmentPayloadIsCopied checks the payload is taken out of the caller's
// frame buffer rather than aliased, so a reused buffer cannot rewrite a segment.
func TestFileSegmentPayloadIsCopied(t *testing.T) {
	fl := IEC104Fields()
	payload := []byte{0xde, 0xad, 0xbe, 0xef}
	a := &ASDU{Type: FSGNA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1,
		Objects: []Object{&FileSegment{IOA: 6, NOF: 1, NOS: 2, LOS: 4, Data: payload}}}
	wire, err := a.Encode(fl)
	if err != nil {
		t.Fatal(err)
	}
	buf := bytes.Clone(wire)
	got, err := Decode(buf, fl)
	if err != nil {
		t.Fatal(err)
	}
	for i := range buf {
		buf[i] = 0
	}
	if data := fileSegmentData(t, got.Objects[0]); !bytes.Equal(data, payload) {
		t.Fatalf("payload aliases the frame buffer: % x", data)
	}
}

// TestFileArenaReserve checks each file type reserves its own arena slot, and
// that decoding an element of fixed length through that slot allocates nothing.
func TestFileArenaReserve(t *testing.T) {
	fl := IEC104Fields()
	slots := map[TypeID]func(*Arena) int{
		FFRNA1: func(a *Arena) int { return cap(a.fileReady) },
		FSRNA1: func(a *Arena) int { return cap(a.fileSectionReady) },
		FSCNA1: func(a *Arena) int { return cap(a.fileCall) },
		FLSNA1: func(a *Arena) int { return cap(a.fileLastSection) },
		FAFNA1: func(a *Arena) int { return cap(a.fileAck) },
		FSGNA1: func(a *Arena) int { return cap(a.fileSegment) },
		FDRTA1: func(a *Arena) int { return cap(a.fileDirectory) },
		FSCNB1: func(a *Arena) int { return cap(a.fileQueryLog) },
	}
	for typ, obj := range fileObjects {
		t.Run(typ.String(), func(t *testing.T) {
			slot, ok := slots[typ]
			if !ok {
				t.Fatalf("%s has no arena slot to check", typ)
			}
			a := &ASDU{Type: typ, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{obj}}
			wire, err := a.Encode(fl)
			if err != nil {
				t.Fatal(err)
			}
			dst := &ASDU{}
			buf := make([]Object, 0, 1)
			ar := &Arena{}
			if _, err := DecodeArena(dst, buf, ar, wire, fl); err != nil {
				t.Fatalf("warm-up decode: %v", err)
			}
			if c := slot(ar); c < 1 {
				t.Fatalf("%s reserved no arena slot", typ)
			}
			if fixedFileElement(typ) {
				allocs := testing.AllocsPerRun(100, func() {
					if _, err := DecodeArena(dst, buf, ar, wire, fl); err != nil {
						t.Fatalf("decode: %v", err)
					}
				})
				if allocs != 0 {
					t.Fatalf("%.0f allocs per decode, want 0", allocs)
				}
			}
		})
	}
}

// TestFileFixedElementRejectsTrailingOctets checks a fixed-length element does
// not silently swallow the octets behind it: only a segment type takes a tail.
func TestFileFixedElementRejectsTrailingOctets(t *testing.T) {
	fl := IEC104Fields()
	a := &ASDU{Type: FAFNA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
		&FileAck{IOA: 1, NOF: 2, NOS: 3, AFQ: 4}}}
	wire, err := a.Encode(fl)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(append(wire, 0x00), fl); !errors.Is(err, ErrBadLength) {
		t.Fatalf("want ErrBadLength, got %v", err)
	}
}

// TestDeprecatedFileEncodesVerbatim keeps the opaque path honest: a *File still
// writes its bytes after the IOA, and those bytes decode to the typed element.
func TestDeprecatedFileEncodesVerbatim(t *testing.T) {
	fl := IEC104Fields()
	a := &ASDU{Type: FSRNA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{
		&File{IOA: 5, Data: []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06}}}}
	got, err := a.Encode(fl)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x79, 0x01, 0x03, 0x00, 0x01, 0x00, 0x05, 0x00, 0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06}
	if !bytes.Equal(got, want) {
		t.Fatalf("opaque F_SR_NA_1:\n got % x\nwant % x", got, want)
	}
	dec, err := Decode(got, fl)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := dec.Objects[0].(*FileSectionReady); !ok {
		t.Fatalf("decoded to %T, want *FileSectionReady", dec.Objects[0])
	}

	// It is also an escape hatch outside the file types: the payload encodes
	// exactly like Raw.
	payload := []byte{0x11, 0x22}
	viaFile, err := (&ASDU{Type: TypeID(200), Cause: Cause{Reason: COTSpontaneous}, CA: 1,
		Objects: []Object{&File{IOA: 9, Data: payload}}}).Encode(fl)
	if err != nil {
		t.Fatal(err)
	}
	viaRaw, err := (&ASDU{Type: TypeID(200), Cause: Cause{Reason: COTSpontaneous}, CA: 1,
		Objects: []Object{&Raw{IOA: 9, Type: 200, Data: payload}}}).Encode(fl)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(viaFile, viaRaw) {
		t.Fatalf("opaque payload differs from Raw:\n file % x\n  raw % x", viaFile, viaRaw)
	}
}

// fileSegmentObject builds the segment-bearing object of typ around data.
func fileSegmentObject(typ TypeID, data []byte) Object {
	if typ == FDRTA1 {
		return &FileDirectory{IOA: 8, NOF: 3, LOF: 0x010203, FRQ: 1, Data: data}
	}
	return &FileSegment{IOA: 7, NOF: 1, NOS: 2, LOS: uint32(len(data)), Data: data}
}

// fileSegmentData returns the payload of a segment-bearing object.
func fileSegmentData(t *testing.T, o Object) []byte {
	t.Helper()
	switch v := o.(type) {
	case *FileSegment:
		return v.Data
	case *FileDirectory:
		return v.Data
	}
	t.Fatalf("got %T, want a segment-bearing object", o)
	return nil
}
