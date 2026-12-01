package station

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gythialy/go60870/iec"
)

// newTestOutstation returns a station with a fake link, ready for Handle.
func newTestOutstation(t *testing.T, opts OutstationOptions) (*Outstation, *Store) {
	t.Helper()
	if opts.CA == 0 {
		opts.CA = 1
	}
	o, err := NewOutstation(newFakeConn(), opts)
	if err != nil {
		t.Fatalf("new outstation: %v", err)
	}
	return o, o.Store()
}

// fillScaled adds n consecutive scaled measurements starting at ioa 1.
func fillScaled(t *testing.T, s *Store, n int, group int) {
	t.Helper()
	for i := 0; i < n; i++ {
		ioa := uint32(i + 1)
		if err := s.Add(Point{IOA: ioa, Value: &iec.Scaled{Val: int16(i)}, Group: group}); err != nil {
			t.Fatalf("add %d: %v", ioa, err)
		}
	}
}

func TestInterrogationAnswersInOrder(t *testing.T) {
	const n = 200
	o, store := newTestOutstation(t, OutstationOptions{CA: 7})
	fillScaled(t, store, n, 1)

	frames := o.Handle(interrogation(7, QOIStation))
	if len(frames) < 3 {
		t.Fatalf("%d frames, want at least an ACTCON, data and an ACTTERM", len(frames))
	}

	first := roundTrip(t, fields(), frames[0].ASDU)
	if first.Type != iec.CICNA1 || first.Cause.Reason != iec.COTActivationConfirm || first.Cause.PN {
		t.Fatalf("first frame is %s %s", first.Type, first.Cause)
	}
	last := roundTrip(t, fields(), frames[len(frames)-1].ASDU)
	if last.Type != iec.CICNA1 || last.Cause.Reason != iec.COTActivationTerminated {
		t.Fatalf("last frame is %s %s", last.Type, last.Cause)
	}

	total := 0
	var prev uint32
	for _, f := range frames[1 : len(frames)-1] {
		if f.Prio != PrioInterrogation {
			t.Fatalf("data frame priority %s", f.Prio)
		}
		data := roundTrip(t, fields(), f.ASDU)
		if data.Type != iec.MMENB1 {
			t.Fatalf("data type %s, want M_ME_NB_1", data.Type)
		}
		if data.Cause.Reason != iec.COTInterrogatedStation {
			t.Fatalf("data cause %s, want COT 20", data.Cause)
		}
		if !data.SQ {
			t.Fatal("data frame does not use the sequence form")
		}
		if len(data.Objects) > 127 {
			t.Fatalf("data frame carries %d objects", len(data.Objects))
		}
		for i, obj := range data.Objects {
			if obj.Addr() != prev+1 {
				t.Fatalf("address %d follows %d", obj.Addr(), prev)
			}
			prev = obj.Addr()
			if i > 0 && data.Objects[i-1].Addr()+1 != obj.Addr() {
				t.Fatalf("frame is not consecutive at %d", obj.Addr())
			}
			total++
		}
	}
	if total != n {
		t.Fatalf("answer carries %d objects, want %d", total, n)
	}
	if prev != n {
		t.Fatalf("last address %d, want %d", prev, n)
	}
}

func TestInterrogationOfEmptyTable(t *testing.T) {
	o, _ := newTestOutstation(t, OutstationOptions{CA: 1})
	frames := o.Handle(interrogation(1, QOIStation))
	if len(frames) != 2 {
		t.Fatalf("%d frames, want ACTCON and ACTTERM", len(frames))
	}
	if frames[0].ASDU.Cause.Reason != iec.COTActivationConfirm || frames[0].ASDU.Cause.PN {
		t.Fatalf("ACTCON is %s", frames[0].ASDU.Cause)
	}
	if frames[1].ASDU.Cause.Reason != iec.COTActivationTerminated {
		t.Fatalf("last frame is %s", frames[1].ASDU.Cause)
	}
	if !o.InterrogationInProgress() {
		t.Fatal("the guard was released before ACTTERM left the queue")
	}
	frames[1].Release()
	if o.InterrogationInProgress() {
		t.Fatal("the guard survived ACTTERM")
	}
}

func TestSecondInterrogationIsRejected(t *testing.T) {
	o, store := newTestOutstation(t, OutstationOptions{CA: 1})
	fillScaled(t, store, 3, 1)

	if got := len(o.Handle(interrogation(1, QOIStation))); got < 3 {
		t.Fatalf("first answer has %d frames", got)
	}
	second := o.Handle(interrogation(1, QOIStation))
	if len(second) != 1 {
		t.Fatalf("second answer has %d frames, want a single rejection", len(second))
	}
	if r := roundTrip(t, fields(), second[0].ASDU); !r.Cause.PN {
		t.Fatalf("second answer is not a negative confirmation: %s", r.Cause)
	}
	if o.Stats().Rejected != 1 {
		t.Fatalf("rejected counter is %d", o.Stats().Rejected)
	}
}

func TestInterrogationOfOneGroup(t *testing.T) {
	o, store := newTestOutstation(t, OutstationOptions{CA: 1})
	fillScaled(t, store, 3, 1)
	for i := 0; i < 4; i++ {
		ioa := uint32(10 + i)
		if err := store.Add(Point{IOA: ioa, Value: &iec.Scaled{}, Group: 2}); err != nil {
			t.Fatalf("add %d: %v", ioa, err)
		}
	}

	frames := o.Handle(interrogation(1, QOIGroup1+1)) // group 2
	if len(frames) != 3 {
		t.Fatalf("%d frames, want ACTCON, one data frame and ACTTERM", len(frames))
	}
	data := roundTrip(t, fields(), frames[1].ASDU)
	if data.Cause.Reason != iec.COTInterrogatedGroup1+1 {
		t.Fatalf("cause %s, want COT 22", data.Cause)
	}
	if len(data.Objects) != 4 || data.Objects[0].Addr() != 10 {
		t.Fatalf("group answer carries %d objects from %d", len(data.Objects), data.Objects[0].Addr())
	}
}

func TestInterrogationRespectsFrameBudget(t *testing.T) {
	o, store := newTestOutstation(t, OutstationOptions{
		CA:            1,
		Interrogation: InterrogationOptions{MaxBytes: 24, MaxObjects: 8},
	})
	fillScaled(t, store, 20, 1)

	frames := o.Handle(interrogation(1, QOIStation))
	data := frames[1 : len(frames)-1]
	if len(data) < 3 {
		t.Fatalf("%d data frames, want the budget to split them", len(data))
	}
	total := 0
	for _, f := range data {
		b := mustEncode(t, fields(), f.ASDU)
		if len(b) > 24 {
			t.Fatalf("frame is %d bytes, budget is 24", len(b))
		}
		if n := len(f.ASDU.Objects); n > 8 {
			t.Fatalf("frame carries %d objects, budget is 8", n)
		}
		total += len(f.ASDU.Objects)
	}
	if total != 20 {
		t.Fatalf("answer carries %d objects, want 20", total)
	}
}

func TestInterrogationRejectsUnknownQualifier(t *testing.T) {
	o, _ := newTestOutstation(t, OutstationOptions{CA: 1})
	frames := o.Handle(interrogation(1, 41))
	if len(frames) != 1 {
		t.Fatalf("%d frames, want a single rejection", len(frames))
	}
	if !frames[0].ASDU.Cause.PN {
		t.Fatal("unknown qualifier was not rejected")
	}
	if o.InterrogationInProgress() {
		t.Fatal("a rejected request must not hold the guard")
	}
}

func TestBuildInterrogationAnswerRejectsBadQualifier(t *testing.T) {
	_, err := BuildInterrogationAnswer(nil, 19, 1, fields(), InterrogationOptions{}, nil)
	if !errors.Is(err, ErrBadQOI) {
		t.Fatalf("got %v, want ErrBadQOI", err)
	}
}

func TestInterrogationKeepsKindsApart(t *testing.T) {
	o, store := newTestOutstation(t, OutstationOptions{CA: 1})
	if err := store.Add(Point{IOA: 1, Value: &iec.SinglePoint{Val: true}, Group: 1}); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := store.Add(Point{IOA: 2, Value: &iec.Scaled{Val: 7}, Group: 1}); err != nil {
		t.Fatalf("add: %v", err)
	}
	frames := o.Handle(interrogation(1, QOIStation))
	if len(frames) != 4 {
		t.Fatalf("%d frames, want ACTCON, two data frames and ACTTERM", len(frames))
	}
	if got := frames[1].ASDU.Type; got != iec.MSPNA1 {
		t.Fatalf("first data frame is %s, want M_SP_NA_1", got)
	}
	if got := frames[2].ASDU.Type; got != iec.MMENB1 {
		t.Fatalf("second data frame is %s, want M_ME_NB_1", got)
	}
}

func TestTimestampedInterrogationOfEveryKind(t *testing.T) {
	o, store := newTestOutstation(t, OutstationOptions{
		CA:            1,
		Interrogation: InterrogationOptions{Timestamped: true},
	})
	ts := time.Date(2026, 12, 1, 10, 30, 15, 250*int(time.Millisecond), time.Local)
	values := []any{
		&iec.SinglePoint{Val: true}, &iec.DoublePoint{Val: 2}, &iec.StepPosition{Val: 1},
		&iec.Bitstring32{Val: 5}, &iec.Normalized{Val: 6}, &iec.Scaled{Val: 7},
		&iec.Float{Val: 8.5}, &iec.Counter{Count: 9}, &iec.PackedSinglePoint{SP: 1},
	}
	for i, v := range values {
		ioa := uint32(i + 1)
		if err := store.Add(Point{IOA: ioa, Value: v, Group: 1, TS: ts}); err != nil {
			t.Fatalf("add %d: %v", ioa, err)
		}
	}
	if snap := store.Snapshot(); len(snap) != len(values) {
		t.Fatalf("snapshot holds %d points, want %d", len(snap), len(values))
	}

	frames := o.Handle(interrogation(1, QOIStation))
	if len(frames) != len(values)+2 {
		t.Fatalf("%d frames, want one per kind plus ACTCON and ACTTERM", len(frames))
	}
	for _, f := range frames[1 : len(frames)-1] {
		// Every time-tagged type must encode, which fails when the tag is missing.
		got := roundTrip(t, fields(), f.ASDU)
		if got.Type == iec.MPSNA1 {
			continue // packed single points carry no time tag
		}
		if !strings.HasPrefix(got.Type.String(), "M_") || !strings.HasSuffix(got.Type.String(), "_TB_1") &&
			!strings.HasSuffix(got.Type.String(), "_TD_1") && !strings.HasSuffix(got.Type.String(), "_TE_1") &&
			!strings.HasSuffix(got.Type.String(), "_TF_1") {
			t.Fatalf("%s is not a time-tagged type", got.Type)
		}
	}
}
