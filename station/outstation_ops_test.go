package station

import (
	"context"
	"testing"

	"github.com/gythialy/g60870/iec"
)

func TestOutstationCounterInterrogation(t *testing.T) {
	o, err := NewOutstation(newFakeConn(), OutstationOptions{CA: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Store().Add(Point{IOA: 100, Kind: KindCounter, Value: &iec.Counter{IOA: 100, Count: 7, Seq: 1}, Group: 1}); err != nil {
		t.Fatal(err)
	}
	frames := o.Handle(&iec.ASDU{Type: iec.CCINA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.CounterInterrogation{QCC: 5}}}) // group 1
	if len(frames) != 3 {
		t.Fatalf("%d frames, want 3", len(frames))
	}
	if frames[0].ASDU.Type != iec.CCINA1 || frames[0].ASDU.Cause.Reason != iec.COTActivationConfirm {
		t.Fatalf("first = %+v", frames[0].ASDU)
	}
	if frames[1].ASDU.Type != iec.MITNA1 {
		t.Fatalf("data = %s", frames[1].ASDU.Type)
	}
	c, ok := frames[1].ASDU.Objects[0].(*iec.Counter)
	if !ok || c.Count != 7 {
		t.Fatalf("counter = %+v", frames[1].ASDU.Objects[0])
	}
	if frames[2].ASDU.Cause.Reason != iec.COTActivationTerminated {
		t.Fatalf("last = %+v", frames[2].ASDU)
	}
}

func TestOutstationParameterSetReadActivate(t *testing.T) {
	o, err := NewOutstation(newFakeConn(), OutstationOptions{CA: 1})
	if err != nil {
		t.Fatal(err)
	}
	p := &iec.Parameter{IOA: 7, Kind: iec.KindFloat, F: 12.5}
	frames := o.Handle(&iec.ASDU{Type: iec.PMENC1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{p}})
	if len(frames) != 1 || frames[0].ASDU.Type != iec.PMENC1 || frames[0].ASDU.Cause.PN {
		t.Fatalf("set frames = %+v", frames)
	}
	frames = o.Handle(&iec.ASDU{Type: iec.CRDNA1, Cause: iec.Cause{Reason: iec.COTRequest}, CA: 1,
		Objects: []iec.Object{&iec.Read{IOA: 7}}})
	if len(frames) != 1 || frames[0].ASDU.Type != iec.PMENC1 {
		t.Fatalf("read frames = %+v", frames)
	}
	if got := frames[0].ASDU.Objects[0].(*iec.Parameter); got.F != 12.5 {
		t.Fatalf("value = %+v", got)
	}
	frames = o.Handle(&iec.ASDU{Type: iec.PACNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.ParameterActivation{IOA: 7, QPA: 2}}})
	if len(frames) != 1 || frames[0].ASDU.Cause.PN {
		t.Fatalf("activate frames = %+v", frames)
	}
}

func TestOutstationParameterUnknown(t *testing.T) {
	o, err := NewOutstation(newFakeConn(), OutstationOptions{CA: 1})
	if err != nil {
		t.Fatal(err)
	}
	frames := o.Handle(&iec.ASDU{Type: iec.PACNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.ParameterActivation{IOA: 9, QPA: 2}}})
	if len(frames) != 1 || !frames[0].ASDU.Cause.PN {
		t.Fatalf("frames = %+v", frames)
	}
}

func TestOutstationOpsRejectMalformed(t *testing.T) {
	o, err := NewOutstation(newFakeConn(), OutstationOptions{CA: 1})
	if err != nil {
		t.Fatal(err)
	}
	cases := []*iec.ASDU{
		{Type: iec.CCINA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1},
		{Type: iec.CCINA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1, Objects: []iec.Object{&iec.Read{IOA: 1}}},
		{Type: iec.PMENA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1},
		{Type: iec.PMENA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1, Objects: []iec.Object{&iec.Parameter{IOA: 1, Kind: iec.KindFloat}}},
		{Type: iec.PACNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1},
		{Type: iec.PACNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1, Objects: []iec.Object{&iec.Read{IOA: 1}}},
	}
	for i, a := range cases {
		frames := o.Handle(a)
		if len(frames) != 1 || !frames[0].ASDU.Cause.PN {
			t.Fatalf("case %d: frames = %+v", i, frames)
		}
	}
	if got := parameterType(iec.ValueKind(99)); got != 0 {
		t.Fatalf("parameterType = %s", got)
	}
}

func TestOutstationRunStopsWithContext(t *testing.T) {
	o, err := NewOutstation(newFakeConn(), OutstationOptions{CA: 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := o.Run(ctx); err == nil {
		t.Fatal("expected the context error")
	}
}

// TestLoopbackParameterKeepsItsAddress asserts a parameter survives the wire,
// which is what tells the station which parameter to write: the information
// object of 110-113 is an address, the value and QPM/QPA (issue #89).
func TestLoopbackParameterKeepsItsAddress(t *testing.T) {
	m, _ := newLoop(t)
	ctx := t.Context()

	if err := m.SetParameter(ctx, 1000, iec.ParameterValue{Kind: iec.KindFloat, F: 12.5, Qual: 3}); err != nil {
		t.Fatalf("set: %v", err)
	}
	answer, err := m.ReadParameter(ctx, 1000)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	p, ok := answer.Objects[0].(*iec.Parameter)
	if !ok || p.IOA != 1000 || p.F != 12.5 || p.Qual != 3 {
		t.Fatalf("read %+v, want IOA 1000, 12.5, qual 3", answer.Objects[0])
	}

	if err := m.ActivateParameter(ctx, 1000, 2); err != nil {
		t.Fatalf("activate: %v", err)
	}
}
