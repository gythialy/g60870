package station

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gythialy/g60870/iec"
	"github.com/gythialy/g60870/link"
)

func newStartedMaster(t *testing.T, opts MasterOptions) (*Master, *fakeConn) {
	t.Helper()
	conn := newFakeConn()
	m, err := NewMaster(conn, opts)
	if err != nil {
		t.Fatalf("master: %v", err)
	}
	m.begin(context.Background())
	t.Cleanup(func() { _ = m.Close() })
	return m, conn
}

func TestSendRejectsBeforeStart(t *testing.T) {
	conn := newFakeConn()
	m, err := NewMaster(conn, MasterOptions{CA: 1})
	if err != nil {
		t.Fatalf("master: %v", err)
	}
	a := &iec.ASDU{Type: iec.CICNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.Interrogation{QOI: 20}}}
	if err := m.Send(t.Context(), a); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("want ErrNotStarted, got %v", err)
	}
	if err := m.Send(t.Context(), nil); !errors.Is(err, ErrNilASDU) {
		t.Fatalf("want ErrNilASDU, got %v", err)
	}
}

func TestSendEmitsTheASDU(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1})
	a := &iec.ASDU{Type: iec.CICNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.Interrogation{QOI: 20}}}
	if err := m.Send(t.Context(), a); err != nil {
		t.Fatalf("send: %v", err)
	}
	got := conn.next(t, m.opts.Fields)
	if got.Type != iec.CICNA1 {
		t.Fatalf("type = %s", got.Type)
	}
}

func TestExchangeReturnsTheMatchingAnswer(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	req := &iec.ASDU{Type: iec.CRDNA1, Cause: iec.Cause{Reason: iec.COTRequest}, CA: 1,
		Objects: []iec.Object{&iec.Read{IOA: 7}}}
	answer := &iec.ASDU{Type: iec.MSPNA1, Cause: iec.Cause{Reason: iec.COTRequest}, CA: 1,
		Objects: []iec.Object{&iec.SinglePoint{IOA: 7, Val: true}}}

	go pushOnRequest(conn, m.opts.Fields, answer)
	got, err := m.Exchange(t.Context(), req, func(a *iec.ASDU) bool { return a.Type == iec.MSPNA1 && a.CA == 1 })
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if got.Type != iec.MSPNA1 || len(got.Objects) != 1 || got.Objects[0].Addr() != 7 {
		t.Fatalf("answer = %+v", got)
	}
}

func TestExchangeIgnoresNonMatchingAnswers(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	req := &iec.ASDU{Type: iec.CRDNA1, Cause: iec.Cause{Reason: iec.COTRequest}, CA: 1,
		Objects: []iec.Object{&iec.Read{IOA: 7}}}
	other := &iec.ASDU{Type: iec.MSPNA1, Cause: iec.Cause{Reason: iec.COTSpontaneous}, CA: 1,
		Objects: []iec.Object{&iec.SinglePoint{IOA: 8, Val: true}}}
	answer := &iec.ASDU{Type: iec.MSPNA1, Cause: iec.Cause{Reason: iec.COTRequest}, CA: 1,
		Objects: []iec.Object{&iec.SinglePoint{IOA: 7, Val: true}}}

	go func() {
		pushNoT(conn, m.opts.Fields, other)
		pushNoT(conn, m.opts.Fields, answer)
	}()
	got, err := m.Exchange(t.Context(), req, func(a *iec.ASDU) bool {
		return a.Type == iec.MSPNA1 && len(a.Objects) == 1 && a.Objects[0].Addr() == 7
	})
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if got.Objects[0].Addr() != 7 {
		t.Fatalf("accepted the wrong answer: %+v", got)
	}
}

func TestExchangeTimeoutDoesNotLeakTheLateAnswer(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: 50 * time.Millisecond})
	req := &iec.ASDU{Type: iec.CRDNA1, Cause: iec.Cause{Reason: iec.COTRequest}, CA: 1,
		Objects: []iec.Object{&iec.Read{IOA: 7}}}
	late := &iec.ASDU{Type: iec.MSPNA1, Cause: iec.Cause{Reason: iec.COTRequest}, CA: 1,
		Objects: []iec.Object{&iec.SinglePoint{IOA: 7, Val: true}}}

	go func() {
		time.Sleep(80 * time.Millisecond)
		pushNoT(conn, m.opts.Fields, late)
	}()
	if _, err := m.Exchange(t.Context(), req, func(*iec.ASDU) bool { return true }); !errors.Is(err, ErrInitTimeout) {
		t.Fatalf("want ErrInitTimeout, got %v", err)
	}

	// The late answer must not satisfy the next exchange.
	m.opts.Timeout = time.Second
	next := &iec.ASDU{Type: iec.CICNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.Interrogation{QOI: 20}}}
	go func() {
		time.Sleep(30 * time.Millisecond)
		pushNoT(conn, m.opts.Fields, &iec.ASDU{Type: iec.CICNA1, Cause: iec.Cause{Reason: iec.COTActivationTerminated}, CA: 1,
			Objects: []iec.Object{&iec.Interrogation{QOI: 20}}})
	}()
	got, err := m.Exchange(t.Context(), next, func(a *iec.ASDU) bool { return a.Type == iec.CICNA1 })
	if err != nil {
		t.Fatalf("second exchange: %v", err)
	}
	if got.Type != iec.CICNA1 {
		t.Fatalf("second exchange got %s", got.Type)
	}
}

func TestExchangeRejectsNilMatchAndBadFields(t *testing.T) {
	m, _ := newStartedMaster(t, MasterOptions{CA: 1, Fields: iec.FieldLengths{COT: 2, CA: 1, IOA: 3}})
	req := &iec.ASDU{Type: iec.CICNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.Interrogation{QOI: 20}}}
	if _, err := m.Exchange(t.Context(), req, nil); err == nil {
		t.Fatal("expected a nil-match error")
	}
	bad := &iec.ASDU{Type: iec.CICNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 0x1234,
		Objects: []iec.Object{&iec.Interrogation{QOI: 20}}}
	if _, err := m.Exchange(t.Context(), bad, func(*iec.ASDU) bool { return false }); !errors.Is(err, ErrFieldMismatch) {
		t.Fatalf("want ErrFieldMismatch, got %v", err)
	}
}

// pushNoT is fakeConn.push without *testing.T, safe to call from a goroutine.
func pushNoT(conn *fakeConn, fl iec.FieldLengths, a *iec.ASDU) {
	pdu, err := a.Encode(fl)
	if err != nil {
		panic(err)
	}
	conn.recv <- link.Event{Kind: link.EventData, PDU: pdu}
}

func TestReadReturnsTheObject(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	answer := &iec.ASDU{Type: iec.MSPNA1, Cause: iec.Cause{Reason: iec.COTRequest}, CA: 1,
		Objects: []iec.Object{&iec.SinglePoint{IOA: 7, Val: true}}}
	go pushOnRequest(conn, m.opts.Fields, answer)
	got, err := m.Read(t.Context(), 7)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.Type != iec.MSPNA1 || got.Objects[0].Addr() != 7 {
		t.Fatalf("answer = %+v", got)
	}
}

func TestReadMapsNegativeAnswers(t *testing.T) {
	cases := []struct {
		name string
		a    *iec.ASDU
		want error
	}{
		{"unknown object", &iec.ASDU{Type: iec.CRDNA1, Cause: iec.Cause{Reason: iec.COTUnknownObjectAddress, PN: true}, CA: 1,
			Objects: []iec.Object{&iec.Read{IOA: 7}}}, ErrUnknownObject},
		{"terminated", &iec.ASDU{Type: iec.CRDNA1, Cause: iec.Cause{Reason: iec.COTActivationTerminated}, CA: 1,
			Objects: []iec.Object{&iec.Read{IOA: 7}}}, ErrReadTerminated},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
			go pushOnRequest(conn, m.opts.Fields, c.a)
			if _, err := m.Read(t.Context(), 7); !errors.Is(err, c.want) {
				t.Fatalf("want %v, got %v", c.want, err)
			}
		})
	}
}

func TestReadIgnoresOtherAddresses(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: 200 * time.Millisecond})
	other := &iec.ASDU{Type: iec.MSPNA1, Cause: iec.Cause{Reason: iec.COTRequest}, CA: 1,
		Objects: []iec.Object{&iec.SinglePoint{IOA: 8, Val: true}}}
	go pushOnRequest(conn, m.opts.Fields, other)
	if _, err := m.Read(t.Context(), 7); !errors.Is(err, ErrInitTimeout) {
		t.Fatalf("want ErrInitTimeout, got %v", err)
	}
}

func TestCounterInterrogateCollectsUntilTerm(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	act := &iec.ASDU{Type: iec.CCINA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: 1,
		Objects: []iec.Object{&iec.CounterInterrogation{QCC: 5}}}
	first := &iec.ASDU{Type: iec.MITNA1, Cause: iec.Cause{Reason: iec.COTRequestCounter}, CA: 1,
		Objects: []iec.Object{&iec.Counter{IOA: 100, Count: 1, Seq: 0}}}
	second := &iec.ASDU{Type: iec.MITNA1, Cause: iec.Cause{Reason: iec.COTRequestCounter}, CA: 1,
		Objects: []iec.Object{&iec.Counter{IOA: 101, Count: 2, Seq: 1}}}
	term := &iec.ASDU{Type: iec.CCINA1, Cause: iec.Cause{Reason: iec.COTActivationTerminated}, CA: 1,
		Objects: []iec.Object{&iec.CounterInterrogation{QCC: 5}}}
	go func() {
		waitSent(conn)
		for _, a := range []*iec.ASDU{act, first, second, term} {
			pushNoT(conn, m.opts.Fields, a)
		}
	}()
	got, err := m.CounterInterrogate(t.Context(), 5)
	if err != nil {
		t.Fatalf("counter interrogation: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("%d answers, want 4", len(got))
	}
	if got[0].Type != iec.CCINA1 || got[3].Cause.Reason != iec.COTActivationTerminated {
		t.Fatalf("order = %s ... %s", got[0].Type, got[3].Cause)
	}
	c, ok := got[1].Objects[0].(*iec.Counter)
	if !ok || c.Count != 1 || c.IOA != 100 {
		t.Fatalf("first counter = %+v", got[1].Objects[0])
	}
}

func TestCounterInterrogateNegativeConfirmation(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	neg := &iec.ASDU{Type: iec.CCINA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm, PN: true}, CA: 1,
		Objects: []iec.Object{&iec.CounterInterrogation{QCC: 5}}}
	go pushOnRequest(conn, m.opts.Fields, neg)
	if _, err := m.CounterInterrogate(t.Context(), 5); !errors.Is(err, ErrRefused) {
		t.Fatalf("want ErrRefused, got %v", err)
	}
}

func TestCounterInterrogateRejectsReservedQCC(t *testing.T) {
	m, _ := newStartedMaster(t, MasterOptions{CA: 1})
	// RQT 6..63 is reserved; the freeze bits are not part of the guard, they
	// are a legal qualifier.
	for _, qcc := range []uint8{0x06, 0x3F} {
		if _, err := m.CounterInterrogate(t.Context(), qcc); !errors.Is(err, ErrBadQCC) {
			t.Fatalf("qcc %#02x: want ErrBadQCC, got %v", qcc, err)
		}
	}
}

func TestCounterInterrogateTimeout(t *testing.T) {
	m, _ := newStartedMaster(t, MasterOptions{CA: 1, Timeout: 50 * time.Millisecond})
	if _, err := m.CounterInterrogate(t.Context(), 5); !errors.Is(err, ErrInitTimeout) {
		t.Fatalf("want ErrInitTimeout, got %v", err)
	}
}

func TestSetParameterEncodesTheKind(t *testing.T) {
	cases := []struct {
		name string
		v    iec.ParameterValue
		typ  iec.TypeID
	}{
		{"normalized", iec.ParameterValue{Kind: iec.KindNormalized, N: -1000, Qual: 1}, iec.PMENA1},
		{"scaled", iec.ParameterValue{Kind: iec.KindScaled, S: 555}, iec.PMENB1},
		{"float", iec.ParameterValue{Kind: iec.KindFloat, F: 12.5}, iec.PMENC1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
			go pushOnRequest(conn, m.opts.Fields, &iec.ASDU{Type: c.typ, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: 1,
				Objects: []iec.Object{&iec.Parameter{IOA: 7}}})
			if err := m.SetParameter(t.Context(), 7, c.v); err != nil {
				t.Fatalf("set: %v", err)
			}
			sent := conn.next(t, m.opts.Fields)
			if sent.Type != c.typ {
				t.Fatalf("type = %s, want %s", sent.Type, c.typ)
			}
			p, ok := sent.Objects[0].(*iec.Parameter)
			if !ok || p.Kind != c.v.Kind {
				t.Fatalf("object = %+v", sent.Objects[0])
			}
		})
	}
}

func TestSetParameterNegativeConfirmation(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	neg := &iec.ASDU{Type: iec.PMENA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm, PN: true}, CA: 1,
		Objects: []iec.Object{&iec.Parameter{IOA: 7}}}
	go pushOnRequest(conn, m.opts.Fields, neg)
	err := m.SetParameter(t.Context(), 7, iec.ParameterValue{Kind: iec.KindNormalized})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("want ErrRefused, got %v", err)
	}
}

func TestReadParameterRejectsNonParameter(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	answer := &iec.ASDU{Type: iec.MSPNA1, Cause: iec.Cause{Reason: iec.COTRequest}, CA: 1,
		Objects: []iec.Object{&iec.SinglePoint{IOA: 7, Val: true}}}
	go pushOnRequest(conn, m.opts.Fields, answer)
	if _, err := m.ReadParameter(t.Context(), 7); !errors.Is(err, ErrNotParameter) {
		t.Fatalf("want ErrNotParameter, got %v", err)
	}
}

func TestActivateParameter(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	go pushOnRequest(conn, m.opts.Fields, &iec.ASDU{Type: iec.PACNA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: 1,
		Objects: []iec.Object{&iec.ParameterActivation{IOA: 7, QPA: 2}}})
	if err := m.ActivateParameter(t.Context(), 7, 2); err != nil {
		t.Fatalf("activate: %v", err)
	}
	sent := conn.next(t, m.opts.Fields)
	if sent.Type != iec.PACNA1 {
		t.Fatalf("type = %s", sent.Type)
	}
}

// waitSent blocks until the master has written one frame, so a scripted
// response cannot race ahead of the waiter registration.
func waitSent(conn *fakeConn) {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		conn.mu.Lock()
		n := len(conn.sent)
		conn.mu.Unlock()
		if n > 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	panic("no frame sent")
}

func pushOnRequest(conn *fakeConn, fl iec.FieldLengths, a *iec.ASDU) {
	waitSent(conn)
	pushNoT(conn, fl, a)
}
