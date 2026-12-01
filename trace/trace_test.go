package trace

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	"github.com/gythialy/g60870/apci"
	"github.com/gythialy/g60870/ft12"
	"github.com/gythialy/g60870/iec"
)

func TestTrace104(t *testing.T) {
	a := &iec.ASDU{Type: iec.MSPNA1, Cause: iec.Cause{Reason: iec.COTSpontaneous}, CA: 1,
		Objects: []iec.Object{&iec.SinglePoint{IOA: 7, Val: true}}}
	asdu, err := a.Encode(iec.IEC104Fields())
	if err != nil {
		t.Fatal(err)
	}
	pdu, err := apci.IFrame(1, 2, asdu).Encode()
	if err != nil {
		t.Fatal(err)
	}
	fields, err := Frame(pdu, Proto104, iec.IEC104Fields())
	if err != nil {
		t.Fatalf("trace: %v", err)
	}
	assertCoverage(t, fields, len(pdu))
	if fields[0].Layer != LayerAPCI || fields[0].Name != "start" {
		t.Fatalf("first = %+v", fields[0])
	}
	var sawType, sawElem bool
	for _, f := range fields {
		if f.Name == "type" && f.Value == "M_SP_NA_1" {
			sawType = true
		}
		if f.Layer == LayerElem {
			sawElem = true
		}
	}
	if !sawType || !sawElem {
		t.Fatalf("missing fields: %+v", fields)
	}
}

func TestTrace101(t *testing.T) {
	a := &iec.ASDU{Type: iec.MSPNA1, Cause: iec.Cause{Reason: iec.COTSpontaneous}, CA: 1,
		Objects: []iec.Object{&iec.SinglePoint{IOA: 7, Val: true}}}
	asdu, err := a.Encode(iec.DL5101Fields())
	if err != nil {
		t.Fatal(err)
	}
	f := ft12.Frame{Kind: ft12.KindVariable, Ctrl: 0x08, Addr: 1, ASDU: asdu}
	pdu, err := f.Encode()
	if err != nil {
		t.Fatal(err)
	}
	fields, err := Frame(pdu, Proto101, iec.DL5101Fields())
	if err != nil {
		t.Fatalf("trace: %v", err)
	}
	assertCoverage(t, fields, len(pdu))
	if fields[0].Layer != LayerFT12 {
		t.Fatalf("first = %+v", fields[0])
	}
}

func assertCoverage(t *testing.T, fields []Field, n int) {
	t.Helper()
	if len(fields) == 0 {
		t.Fatal("no fields")
	}
	if fields[0].Offset != 0 || fields[len(fields)-1].Offset+fields[len(fields)-1].Length != n {
		t.Fatalf("coverage %d..%d of %d", fields[0].Offset, fields[len(fields)-1].Offset+fields[len(fields)-1].Length, n)
	}
	for i := 1; i < len(fields); i++ {
		if fields[i].Offset != fields[i-1].Offset+fields[i-1].Length {
			t.Fatalf("gap between %+v and %+v", fields[i-1], fields[i])
		}
	}
}

func TestTraceTruncated(t *testing.T) {
	if _, err := Frame([]byte{0x68, 0x04}, Proto104, iec.IEC104Fields()); err == nil {
		t.Fatal("expected an error")
	}
	_ = bytes.MinRead
}

func TestTraceAllStandardFrames(t *testing.T) {
	f, err := os.Open("../e2e/testdata/frames.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		asdu, err := hex.DecodeString(strings.ReplaceAll(line, " ", ""))
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		pdu, err := apci.IFrame(1, 2, asdu).Encode()
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		fields, err := Frame(pdu, Proto104, iec.IEC104Fields())
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		assertCoverage(t, fields, len(pdu))
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
}
