package capture

import (
	"testing"

	"github.com/gythialy/g60870/iec"
)

func filterASDU(t *testing.T, a *iec.ASDU) []byte {
	t.Helper()
	b, err := a.Encode(iec.IEC104Fields())
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return b
}

func TestFilterDimensions(t *testing.T) {
	a := &iec.ASDU{Type: iec.MSPNA1, Cause: iec.Cause{Reason: iec.COTSpontaneous}, CA: 10,
		Objects: []iec.Object{&iec.SinglePoint{IOA: 5, Val: true}}}
	pdu := filterASDU(t, a)

	cases := []struct {
		name string
		f    *Filter
		want bool
	}{
		{"empty", &Filter{}, true},
		{"CA match", &Filter{CA: 10}, true},
		{"CA miss", &Filter{CA: 11}, false},
		{"IOA match", &Filter{IOA: 5}, true},
		{"IOA miss", &Filter{IOA: 6}, false},
		{"COT match", &Filter{COT: iec.COTSpontaneous}, true},
		{"COT miss", &Filter{COT: iec.COTPeriodic}, false},
		{"type match", &Filter{Types: []iec.TypeID{iec.MSPNA1}}, true},
		{"type miss", &Filter{Types: []iec.TypeID{iec.MDPNA1}}, false},
		{"category match", &Filter{Categories: []iec.Category{iec.CatMonitor}}, true},
		{"category miss", &Filter{Categories: []iec.Category{iec.CatControl}}, false},
		{"combined match", &Filter{CA: 10, IOA: 5, COT: iec.COTSpontaneous, Types: []iec.TypeID{iec.MSPNA1}}, true},
		{"combined miss", &Filter{CA: 10, IOA: 6}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.f.Match(pdu); got != c.want {
				t.Fatalf("Match = %v, want %v", got, c.want)
			}
		})
	}
}

func TestFilterKeepsUndecodable(t *testing.T) {
	if !(&Filter{CA: 1}).Match([]byte{0xff, 0xff}) {
		t.Fatal("an undecodable frame must be kept")
	}
}

func TestRecorderAppliesFilter(t *testing.T) {
	sink := &collectSink{}
	rec, err := NewRecorder(Options{Filter: &Filter{CA: 10}}, sink)
	if err != nil {
		t.Fatalf("recorder: %v", err)
	}
	keep := filterASDU(t, &iec.ASDU{Type: iec.MSPNA1, Cause: iec.Cause{Reason: iec.COTSpontaneous}, CA: 10,
		Objects: []iec.Object{&iec.SinglePoint{IOA: 1}}})
	drop := filterASDU(t, &iec.ASDU{Type: iec.MSPNA1, Cause: iec.Cause{Reason: iec.COTSpontaneous}, CA: 11,
		Objects: []iec.Object{&iec.SinglePoint{IOA: 1}}})
	rec.Record(DirIn, keep)
	rec.Record(DirIn, drop)
	_ = rec.Close()
	got := sink.snapshot()
	if len(got) != 1 {
		t.Fatalf("%d entries, want 1", len(got))
	}
}
