package station

import (
	"testing"

	"github.com/gythialy/g60870/iec"
)

// counterValues returns the M_IT_NA_1 counts of a counter answer, in order.
func counterValues(t *testing.T, answers []*iec.ASDU) []int32 {
	t.Helper()
	var out []int32
	for _, a := range answers {
		if a.Type != iec.MITNA1 {
			continue
		}
		for _, o := range a.Objects {
			c, ok := o.(*iec.Counter)
			if !ok {
				t.Fatalf("M_IT_NA_1 carries %T", o)
			}
			out = append(out, c.Count)
		}
	}
	return out
}

// TestCounterQualifier pins the QCC layout: RQT in bits 1-6, FRZ in bits 7-8.
func TestCounterQualifier(t *testing.T) {
	cases := []struct {
		rqt, frz, qcc uint8
	}{
		{CounterGeneral, CounterRead, 0x05},
		{CounterGeneral, CounterFreeze, 0x45},
		{CounterGeneral, CounterFreezeReset, 0x85},
		{CounterGeneral, CounterReset, 0xC5},
		{CounterGroup2, CounterRead, 0x02},
	}
	for _, c := range cases {
		qcc := CounterQualifier(c.rqt, c.frz)
		if qcc != c.qcc {
			t.Fatalf("CounterQualifier(%d, %d) = %#02x, want %#02x", c.rqt, c.frz, qcc, c.qcc)
		}
		if got := CounterRequest(qcc); got != c.rqt {
			t.Fatalf("CounterRequest(%#02x) = %d, want %d", qcc, got, c.rqt)
		}
		if got := CounterFreezeQualifier(qcc); got != c.frz {
			t.Fatalf("CounterFreezeQualifier(%#02x) = %d, want %d", qcc, got, c.frz)
		}
	}
}

// TestCounterFreezeWalk is the sequence a counter test exists to check: freeze,
// read the frozen value, reset, read zero.
func TestCounterFreezeWalk(t *testing.T) {
	m, out := newLoop(t, Point{IOA: 5, Group: 1, Value: &iec.Counter{Count: 42}})
	ctx := t.Context()

	froze, err := m.CounterInterrogate(ctx, CounterQualifier(CounterGeneral, CounterFreeze))
	if err != nil {
		t.Fatalf("freeze: %v", err)
	}
	if len(froze) != 1 || froze[0].Cause.Reason != iec.COTActivationConfirm {
		t.Fatalf("freeze answers = %d, want one confirmation", len(froze))
	}

	read, err := m.CounterInterrogate(ctx, CounterQualifier(CounterGeneral, CounterRead))
	if err != nil {
		t.Fatalf("read after freeze: %v", err)
	}
	if got := counterValues(t, read); len(got) != 1 || got[0] != 42 {
		t.Fatalf("frozen counts = %v, want [42]", got)
	}

	if _, err := m.CounterInterrogate(ctx, CounterQualifier(CounterGeneral, CounterReset)); err != nil {
		t.Fatalf("reset: %v", err)
	}
	read, err = m.CounterInterrogate(ctx, CounterQualifier(CounterGeneral, CounterRead))
	if err != nil {
		t.Fatalf("read after reset: %v", err)
	}
	if got := counterValues(t, read); len(got) != 1 || got[0] != 0 {
		t.Fatalf("counts after reset = %v, want [0]", got)
	}
	if p, ok := out.Store().Get(5); !ok || p.Value.(*iec.Counter).Count != 0 {
		t.Fatalf("running counter after reset = %+v", p.Value)
	}
}

// TestCounterFreezeWithReset asserts the running counter is cleared while the
// snapshot keeps what the freeze captured.
func TestCounterFreezeWithReset(t *testing.T) {
	m, out := newLoop(t, Point{IOA: 7, Group: 1, Value: &iec.Counter{Count: 9}})
	ctx := t.Context()

	if _, err := m.CounterInterrogate(ctx, CounterQualifier(CounterGeneral, CounterFreezeReset)); err != nil {
		t.Fatalf("freeze with reset: %v", err)
	}
	if p, ok := out.Store().Get(7); !ok || p.Value.(*iec.Counter).Count != 0 {
		t.Fatalf("running counter = %+v, want 0", p.Value)
	}
	read, err := m.CounterInterrogate(ctx, CounterQualifier(CounterGeneral, CounterRead))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := counterValues(t, read); len(got) != 1 || got[0] != 9 {
		t.Fatalf("frozen counts = %v, want [9]", got)
	}
}

// TestCounterFreezeKeepsQualifiers asserts the CY and CA bits survive the
// snapshot: a freeze must not launder the counter quality.
func TestCounterFreezeKeepsQualifiers(t *testing.T) {
	m, _ := newLoop(t, Point{IOA: 3, Group: 1, Value: &iec.Counter{Count: 1, Seq: 2, Carry: true, Adjusted: true}})
	ctx := t.Context()

	if _, err := m.CounterInterrogate(ctx, CounterQualifier(CounterGeneral, CounterFreeze)); err != nil {
		t.Fatalf("freeze: %v", err)
	}
	got, err := m.Read(ctx, 3)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	c, ok := got.Objects[0].(*iec.Counter)
	if !ok {
		t.Fatalf("read answered %T", got.Objects[0])
	}
	if !c.Carry || !c.Adjusted || c.Seq != 2 {
		t.Fatalf("frozen counter lost its qualifiers: %+v", c)
	}
}

// TestCounterGroupSelection asserts a group request does not hand out another
// group's counters.
func TestCounterGroupSelection(t *testing.T) {
	m, _ := newLoop(t,
		Point{IOA: 1, Group: 1, Value: &iec.Counter{Count: 11}},
		Point{IOA: 2, Group: 2, Value: &iec.Counter{Count: 22}},
	)
	read, err := m.CounterInterrogate(t.Context(), CounterQualifier(CounterGroup2, CounterRead))
	if err != nil {
		t.Fatalf("read group 2: %v", err)
	}
	if got := counterValues(t, read); len(got) != 1 || got[0] != 22 {
		t.Fatalf("group 2 counts = %v, want [22]", got)
	}
}

// TestCounterAnswerIgnoresSpontaneous pins the filter: a counter interrogation
// collects its own exchange, not everything of the counter shape that happens to
// arrive while it runs (issue #93).
func TestCounterAnswerIgnoresSpontaneous(t *testing.T) {
	cases := []struct {
		name string
		a    *iec.ASDU
		want bool
	}{
		{"confirmation", &iec.ASDU{Type: iec.CCINA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}}, true},
		{"termination", &iec.ASDU{Type: iec.CCINA1, Cause: iec.Cause{Reason: iec.COTActivationTerminated}}, true},
		{"refusal", &iec.ASDU{Type: iec.CCINA1, Cause: iec.Cause{Reason: iec.COTUnknownObjectAddress}}, true},
		{"answer", &iec.ASDU{Type: iec.MITNA1, Cause: iec.Cause{Reason: iec.COTRequestCounter}}, true},
		{"group answer", &iec.ASDU{Type: iec.MITNA1, Cause: iec.Cause{Reason: iec.COTRequestCounter + 3}}, true},
		{"spontaneous", &iec.ASDU{Type: iec.MITNA1, Cause: iec.Cause{Reason: iec.COTSpontaneous}}, false},
		{"periodic", &iec.ASDU{Type: iec.MITNA1, Cause: iec.Cause{Reason: iec.COTPeriodic}}, false},
		{"monitor type", &iec.ASDU{Type: iec.MSPNA1, Cause: iec.Cause{Reason: iec.COTInterrogatedStation}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isCounterAnswer(c.a); got != c.want {
				t.Fatalf("isCounterAnswer = %v, want %v", got, c.want)
			}
		})
	}
}
