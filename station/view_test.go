package station

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/gythialy/g60870/iec"
)

func TestSnapshotViewOrdersAndCopies(t *testing.T) {
	s := NewStore(8)
	ts := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if err := s.Add(Point{IOA: 20, Kind: KindNormalized, Value: &iec.Normalized{IOA: 20, Val: 7, Q: iec.Quality{BL: true}}, Group: 1, TS: ts}); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Point{IOA: 10, Kind: KindSingle, Value: &iec.SinglePoint{IOA: 10, Val: true}, Group: 1, TS: ts}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWithCause(Point{IOA: 10, Kind: KindSingle, Value: &iec.SinglePoint{IOA: 10, Val: false}, Group: 1, TS: ts}, iec.COTSpontaneous); err != nil {
		t.Fatal(err)
	}
	got := s.SnapshotView(5)
	if len(got) != 2 || got[0].IOA != 10 || got[1].IOA != 20 {
		t.Fatalf("order = %+v", got)
	}
	if got[0].CA != 5 || got[0].COT != iec.COTSpontaneous || got[0].Type != iec.MSPNA1 {
		t.Fatalf("view = %+v", got[0])
	}
	if got[1].Quality.BL != true {
		t.Fatalf("quality = %+v", got[1].Quality)
	}
	// A copy: mutating the returned value must not touch the store.
	got[0].IOA = 999
	if _, ok := s.Get(10); !ok {
		t.Fatal("store lost the point")
	}
}

func TestSnapshotViewEmpty(t *testing.T) {
	if got := NewStore(1).SnapshotView(1); len(got) != 0 {
		t.Fatalf("%d rows", len(got))
	}
}

func TestWriteCSV(t *testing.T) {
	s := NewStore(8)
	ts := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if err := s.Add(Point{IOA: 10, Kind: KindSingle, Value: &iec.SinglePoint{IOA: 10, Val: true}, Group: 1, TS: ts}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := s.WriteCSV(&buf, 5); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines = %q", lines)
	}
	if lines[0] != "ca,ioa,type,value,quality,time,cot" {
		t.Fatalf("header = %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "5,10,M_SP_NA_1,") || !strings.Contains(lines[1], "2026-12-01T09:00:00Z") {
		t.Fatalf("row = %q", lines[1])
	}
}

func TestOutstationSnapshotAndCSV(t *testing.T) {
	o, _, st := started(t, OutstationOptions{CA: 7})
	if err := st.Add(Point{IOA: 1, Kind: KindSingle, Value: &iec.SinglePoint{IOA: 1, Val: true}, Group: 1}); err != nil {
		t.Fatal(err)
	}
	got := o.Snapshot()
	if len(got) != 1 || got[0].CA != 7 {
		t.Fatalf("snapshot = %+v", got)
	}
	var buf bytes.Buffer
	if err := o.WriteCSV(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "7,1,M_SP_NA_1") {
		t.Fatalf("csv = %q", buf.String())
	}
}

func TestQualityOfVariants(t *testing.T) {
	cases := []struct {
		name string
		v    any
		want string
	}{
		{"single", &iec.SinglePoint{Q: iec.Quality{BL: true, NT: true}}, "BL|NT"},
		{"double", &iec.DoublePoint{Q: iec.Quality{SB: true}}, "SB"},
		{"step", &iec.StepPosition{Q: iec.Quality{OV: true}}, "OV"},
		{"bits", &iec.Bitstring32{Q: iec.Quality{IV: true}}, "IV"},
		{"normalized", &iec.Normalized{Q: iec.Quality{BL: true}}, "BL"},
		{"scaled", &iec.Scaled{Q: iec.Quality{SB: true}}, "SB"},
		{"float", &iec.Float{Q: iec.Quality{NT: true}}, "NT"},
		{"counter", &iec.Counter{Invalid: true}, "IV"},
		{"packed", &iec.PackedSinglePoint{Q: iec.Quality{BL: true}}, "BL"},
		{"protection", &iec.ProtectionEvent{Q: iec.ProtectionQuality{SB: true}}, "SB"},
		{"other", &iec.Read{}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := qualityOf(c.v).String(); got != c.want {
				t.Fatalf("quality = %q, want %q", got, c.want)
			}
		})
	}
}
