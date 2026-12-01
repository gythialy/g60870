package station

import (
	"testing"

	"github.com/gythialy/go60870/iec"
	"github.com/gythialy/go60870/link"
)

func frame(p Priority, ioa uint32) Frame {
	return Frame{Prio: p, ASDU: &iec.ASDU{
		Type:    iec.MSPNA1,
		CA:      1,
		Objects: []iec.Object{&iec.SinglePoint{IOA: ioa}},
	}}
}

func TestQueueServesHigherPriorityFirst(t *testing.T) {
	q := NewQueue(16)
	order := []Priority{PrioMeasurement, PrioClock, PrioChange, PrioCommand,
		PrioInterrogation, PrioEndOfInit}
	for i, p := range order {
		if !q.Push(frame(p, uint32(i))) {
			t.Fatalf("push %s failed", p)
		}
	}
	want := []Priority{PrioEndOfInit, PrioInterrogation, PrioCommand, PrioChange,
		PrioClock, PrioMeasurement}
	for _, w := range want {
		f, ok := q.Pop()
		if !ok {
			t.Fatalf("queue drained before %s", w)
		}
		if f.Prio != w {
			t.Fatalf("got %s, want %s", f.Prio, w)
		}
	}
	if _, ok := q.Pop(); ok {
		t.Fatal("queue not empty")
	}
}

func TestQueueIsFIFOWithinPriority(t *testing.T) {
	q := NewQueue(16)
	for i := uint32(1); i <= 5; i++ {
		q.Push(frame(PrioChange, i))
	}
	for i := uint32(1); i <= 5; i++ {
		f, ok := q.Pop()
		if !ok {
			t.Fatalf("queue drained before %d", i)
		}
		if got := f.ASDU.Objects[0].Addr(); got != i {
			t.Fatalf("got %d, want %d", got, i)
		}
	}
}

func TestQueueDropsOrEvictsWhenFull(t *testing.T) {
	q := NewQueue(2)
	q.Push(frame(PrioMeasurement, 1))
	q.Push(frame(PrioMeasurement, 2))

	if q.Push(frame(PrioMeasurement, 3)) {
		t.Fatal("a measurement was accepted into a full queue of measurements")
	}
	if got := q.Dropped(); got != 1 {
		t.Fatalf("dropped %d, want 1", got)
	}
	if q.Len() != 2 {
		t.Fatalf("queue holds %d, want 2", q.Len())
	}

	// A change is more important: it evicts the newest measurement.
	if !q.Push(frame(PrioChange, 4)) {
		t.Fatal("a change was rejected from a full queue of measurements")
	}
	if got := q.Dropped(); got != 2 {
		t.Fatalf("dropped %d, want 2", got)
	}
	f, ok := q.Pop()
	if !ok || f.Prio != PrioChange {
		t.Fatalf("got %v, want the change first", f.Prio)
	}
}

func TestQueueRejectsInvalidFrames(t *testing.T) {
	q := NewQueue(2)
	if q.Push(Frame{Prio: PrioChange}) {
		t.Fatal("a frame without an ASDU was accepted")
	}
	if q.Push(Frame{Prio: prioCount, ASDU: &iec.ASDU{}}) {
		t.Fatal("an out-of-range priority was accepted")
	}
}

func TestPriorityClass(t *testing.T) {
	cases := map[Priority]link.Class{
		PrioEndOfInit:     link.Class1,
		PrioCommand:       link.Class1,
		PrioChange:        link.Class1,
		PrioInterrogation: link.Class2,
		PrioClock:         link.Class2,
		PrioMeasurement:   link.Class2,
	}
	for p, want := range cases {
		if got := p.Class(); got != want {
			t.Fatalf("%s is class %d, want %d", p, got, want)
		}
	}
}

func TestQueueReleaseRunsOnPop(t *testing.T) {
	q := NewQueue(4)
	released := 0
	q.Push(Frame{Prio: PrioInterrogation, ASDU: &iec.ASDU{}, Release: func() { released++ }})
	f, ok := q.Pop()
	if !ok {
		t.Fatal("queue empty")
	}
	if f.Release == nil {
		t.Fatal("release hook lost")
	}
	f.Release()
	if released != 1 {
		t.Fatalf("release ran %d times", released)
	}
}

func TestQueueReleasesFramesThatNeverLeave(t *testing.T) {
	q := NewQueue(1)
	released := 0
	hook := func() { released++ }
	q.Push(Frame{Prio: PrioMeasurement, ASDU: &iec.ASDU{}, Release: hook})

	if q.Push(Frame{Prio: PrioMeasurement, ASDU: &iec.ASDU{}, Release: hook}) {
		t.Fatal("a measurement was accepted into a full queue")
	}
	if released != 1 {
		t.Fatalf("rejected frame released %d times, want 1", released)
	}
	if !q.Push(Frame{Prio: PrioChange, ASDU: &iec.ASDU{}, Release: hook}) {
		t.Fatal("the change was rejected")
	}
	if released != 2 {
		t.Fatalf("evicted frame released %d times in total, want 2", released)
	}
}

func TestPriorityAndClockStrings(t *testing.T) {
	for p := Priority(0); p < prioCount; p++ {
		if p.String() == "invalid" {
			t.Fatalf("priority %d has no name", p)
		}
	}
	if prioCount.String() != "invalid" {
		t.Fatal("an out-of-range priority is not reported")
	}
	for _, m := range []ClockMode{ClockRecord, ClockAccept} {
		if m.String() == "invalid" {
			t.Fatalf("clock mode %d has no name", m)
		}
	}
	if ClockMode(9).String() != "invalid" {
		t.Fatal("an unknown clock mode is not reported")
	}
}
