package station

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gythialy/g60870/iec"
)

// refusalBudget is how long a refused activation may take. The master timeout in
// these tests is deliberately larger: a call that waits for T1 blows the budget.
const refusalBudget = time.Second

// TestActivateParameterRefusedFast asserts a refused activation returns at the
// refusal frame. The outstation answers an unknown parameter with COT 47, and a
// master that only watches COT 7 would sit there until T1.
func TestActivateParameterRefusedFast(t *testing.T) {
	m, _ := newLoop(t)
	m.opts.Timeout = 4 * time.Second

	start := time.Now()
	err := m.ActivateParameter(t.Context(), 24575, 2)
	took := time.Since(start)
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
	if took > refusalBudget {
		t.Fatalf("refusal took %v, want under %v", took, refusalBudget)
	}
	if !strings.Contains(err.Error(), "cause") {
		t.Fatalf("err = %v does not name the cause", err)
	}
}

// TestActivationRefusalCauses asserts every error cause ends the wait, and that
// a termination frame still counts as completion.
func TestActivationRefusalCauses(t *testing.T) {
	causes := []iec.COT{iec.COTUnknownType, iec.COTUnknownCause, iec.COTUnknownCommonAddress, iec.COTUnknownObjectAddress}
	for _, cause := range causes {
		m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: 4 * time.Second})
		neg := &iec.ASDU{Type: iec.PMENC1, Cause: iec.Cause{Reason: cause, PN: true}, CA: 1,
			Objects: []iec.Object{&iec.Parameter{IOA: 24575, Kind: iec.KindFloat}}}
		go pushOnRequest(conn, m.opts.Fields, neg)
		start := time.Now()
		err := m.SetParameter(t.Context(), 24575, iec.ParameterValue{Kind: iec.KindFloat, F: 1})
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("cause %d: err = %v, want ErrRefused", cause, err)
		}
		if took := time.Since(start); took > refusalBudget {
			t.Fatalf("cause %d: refusal took %v", cause, took)
		}
	}
}

func TestActivationTerminationIsCompletion(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	term := &iec.ASDU{Type: iec.PMENC1, Cause: iec.Cause{Reason: iec.COTActivationTerminated}, CA: 1,
		Objects: []iec.Object{&iec.Parameter{IOA: 24575, Kind: iec.KindFloat}}}
	go pushOnRequest(conn, m.opts.Fields, term)
	if err := m.SetParameter(t.Context(), 24575, iec.ParameterValue{Kind: iec.KindFloat, F: 1}); err != nil {
		t.Fatalf("termination should complete the activation: %v", err)
	}
}

// TestCommandRefusalCause asserts a command refused with an error cause does not
// wait for its confirmation.
func TestCommandRefusalCause(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: 4 * time.Second})
	neg := &iec.ASDU{Type: iec.CSCNA1, Cause: iec.Cause{Reason: iec.COTUnknownObjectAddress, PN: true}, CA: 1,
		Objects: []iec.Object{&iec.SingleCommand{IOA: 5, On: true}}}
	go pushOnRequest(conn, m.opts.Fields, neg)
	start := time.Now()
	err := m.Execute(t.Context(), &iec.SingleCommand{IOA: 5, On: true})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
	if took := time.Since(start); took > refusalBudget {
		t.Fatalf("refusal took %v", took)
	}
}

// TestReadRefusalCause asserts a read refused with an error cause other than 47
// returns that refusal instead of timing out.
func TestReadRefusalCause(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: 4 * time.Second})
	neg := &iec.ASDU{Type: iec.CRDNA1, Cause: iec.Cause{Reason: iec.COTUnknownType, PN: true}, CA: 1,
		Objects: []iec.Object{&iec.Read{IOA: 7}}}
	go pushOnRequest(conn, m.opts.Fields, neg)
	start := time.Now()
	if _, err := m.Read(t.Context(), 7); !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
	if took := time.Since(start); took > refusalBudget {
		t.Fatalf("refusal took %v", took)
	}
}
