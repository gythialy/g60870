package station

import (
	"context"
	"testing"
	"time"

	"github.com/gythialy/g60870/iec"
	"github.com/gythialy/g60870/link"
)

// started returns an outstation wired to a fake link and already running.
func started(t *testing.T, opts OutstationOptions) (*Outstation, *fakeConn, *Store) {
	t.Helper()
	if opts.CA == 0 {
		opts.CA = 1
	}
	conn := newFakeConn()
	o, err := NewOutstation(conn, opts)
	if err != nil {
		t.Fatalf("new outstation: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	t.Cleanup(func() { _ = o.Close() })
	if err := o.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	return o, conn, o.Store()
}

// TestOutstationDeclaresItselfPassive covers issue #84 from the station side:
// the controlled station tells a link that can wait for STARTDT that it is the
// controlled side, so the link never sends an act of its own.
func TestOutstationDeclaresItselfPassive(t *testing.T) {
	conn := newFakeConn()
	if _, err := NewOutstation(conn, OutstationOptions{CA: 1}); err != nil {
		t.Fatalf("outstation: %v", err)
	}
	if !conn.passive() {
		t.Fatal("NewOutstation did not mark the link passive")
	}
}

// TestInitialisationWaitsForDataTransfer covers the other half: on a link that
// is up but not transferring, M_EI_NA_1 follows the transfer event rather than
// Start, because the link refuses I frames until the master's act.
func TestInitialisationWaitsForDataTransfer(t *testing.T) {
	conn := newPassiveConn()
	o, err := NewOutstation(conn, OutstationOptions{CA: 1})
	if err != nil {
		t.Fatalf("outstation: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	t.Cleanup(func() { _ = o.Close() })
	if err := o.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}

	conn.expectQuiet(t)
	conn.setState(link.StateTransfer)
	conn.recv <- link.Event{Kind: link.EventTransferStarted}
	if a := conn.next(t, fields()); a.Type != iec.MEINA1 {
		t.Fatalf("first frame %s, want M_EI_NA_1", a.Type)
	}
}

func TestOutstationSendsEndOfInitOnStart(t *testing.T) {
	_, conn, _ := started(t, OutstationOptions{CA: 3})
	a := conn.next(t, fields())
	if a.Type != iec.MEINA1 {
		t.Fatalf("first frame is %s, want M_EI_NA_1", a.Type)
	}
	if a.Cause.Reason != iec.COTInitialized {
		t.Fatalf("cause %s, want COT 4", a.Cause)
	}
	if a.CA != 3 {
		t.Fatalf("common address %d, want 3", a.CA)
	}
	if got := conn.sentClass(0); got != link.Class1 {
		t.Fatalf("end of init is class %d, want class 1", got)
	}
}

func TestOutstationAnswersInterrogationOnTheLink(t *testing.T) {
	_, conn, store := started(t, OutstationOptions{CA: 1})
	fillScaled(t, store, 5, 1)
	conn.next(t, fields()) // M_EI_NA_1

	conn.push(t, fields(), interrogation(1, QOIStation))
	if got := conn.next(t, fields()); got.Type != iec.CICNA1 || got.Cause.Reason != iec.COTActivationConfirm {
		t.Fatalf("first answer is %s %s", got.Type, got.Cause)
	}
	data := conn.next(t, fields())
	if data.Type != iec.MMENB1 || len(data.Objects) != 5 || !data.SQ {
		t.Fatalf("data frame is %s with %d objects (SQ=%v)", data.Type, len(data.Objects), data.SQ)
	}
	if got := conn.next(t, fields()); got.Cause.Reason != iec.COTActivationTerminated {
		t.Fatalf("last answer is %s, want ACTTERM", got.Cause)
	}
}

func TestOutstationEmitsChangeEvents(t *testing.T) {
	o, conn, store := started(t, OutstationOptions{CA: 1})
	if err := store.Add(Point{IOA: 42, Value: &iec.SinglePoint{Val: false}, Group: 1}); err != nil {
		t.Fatalf("add: %v", err)
	}
	conn.next(t, fields()) // M_EI_NA_1

	if err := store.Set(Point{IOA: 42, Value: &iec.SinglePoint{Val: true}, Group: 1, TS: time.Now()}); err != nil {
		t.Fatalf("set: %v", err)
	}
	a := conn.next(t, fields())
	if a.Type != iec.MSPNA1 {
		t.Fatalf("change frame is %s, want M_SP_NA_1", a.Type)
	}
	if a.Cause.Reason != iec.COTSpontaneous {
		t.Fatalf("cause %s, want COT 3", a.Cause)
	}
	if !a.SQ {
		t.Fatal("the change-of-state flag is not set")
	}
	if !a.Objects[0].(*iec.SinglePoint).Val {
		t.Fatal("change frame carries the old value")
	}
	if got := conn.sentClass(1); got != link.Class1 {
		t.Fatalf("change is class %d, want class 1", got)
	}
	if o.Stats().Changes != 1 {
		t.Fatalf("change counter %d, want 1", o.Stats().Changes)
	}
}

func TestOutstationDeliversChange(t *testing.T) {
	o, conn, store := started(t, OutstationOptions{CA: 1})
	if err := store.Add(Point{IOA: 1, Value: &iec.SinglePoint{}, Group: 1}); err != nil {
		t.Fatalf("add: %v", err)
	}
	conn.next(t, fields()) // M_EI_NA_1

	if err := store.Set(Point{IOA: 1, Value: &iec.SinglePoint{Val: true}, Group: 1}); err != nil {
		t.Fatalf("set: %v", err)
	}
	got := conn.next(t, fields())
	if got.Type != iec.MSPNA1 || got.Cause.Reason != iec.COTSpontaneous {
		t.Fatalf("frame %s %s, want a spontaneous change", got.Type, got.Cause)
	}
	_ = o
}

// TestQueueRanksChangesAboveMeasurements checks the ordering rule at the queue,
// where it is deterministic: no dispatcher or store feed is involved.
func TestQueueRanksChangesAboveMeasurements(t *testing.T) {
	q := NewQueue(64)
	for i := range 50 {
		q.Push(Frame{Prio: PrioMeasurement, ASDU: &iec.ASDU{
			Type:    iec.MMENB1,
			Cause:   iec.Cause{Reason: iec.COTPeriodic},
			Objects: []iec.Object{&iec.Scaled{IOA: uint32(100 + i)}},
		}})
	}
	q.Push(Frame{Prio: PrioChange, ASDU: &iec.ASDU{
		Type:    iec.MSPNA1,
		Cause:   iec.Cause{Reason: iec.COTSpontaneous},
		Objects: []iec.Object{&iec.SinglePoint{IOA: 1, Val: true}},
	}})
	first, ok := q.Pop()
	if !ok || first.Prio != PrioChange {
		t.Fatalf("first frame priority %v, want the change", first.Prio)
	}
	second, ok := q.Pop()
	if !ok || second.Prio != PrioMeasurement {
		t.Fatalf("second frame priority %v, want a measurement", second.Prio)
	}
}

// TestStorePublishesChange proves the store feed carries the change the
// outstation turns into a spontaneous frame, without racing the dispatcher.
func TestStorePublishesChange(t *testing.T) {
	store := NewStore(8)
	if err := store.Add(Point{IOA: 7, Value: &iec.SinglePoint{}, Group: 1}); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := store.Set(Point{IOA: 7, Value: &iec.SinglePoint{Val: true}, Group: 1}); err != nil {
		t.Fatalf("set: %v", err)
	}
	select {
	case c := <-store.Changes():
		if c.Point.IOA != 7 {
			t.Fatalf("change for %d, want 7", c.Point.IOA)
		}
	case <-time.After(time.Second):
		t.Fatal("no change published")
	}
}

func TestOutstationIgnoresOtherCommonAddresses(t *testing.T) {
	o, conn, _ := started(t, OutstationOptions{CA: 1})
	conn.next(t, fields()) // M_EI_NA_1

	conn.push(t, fields(), interrogation(9, QOIStation))
	conn.expectQuiet(t)
	if o.Stats().OtherCA != 1 {
		t.Fatalf("other-address counter %d, want 1", o.Stats().OtherCA)
	}
}

func TestOutstationDropsUndecodableFrames(t *testing.T) {
	o, conn, _ := started(t, OutstationOptions{CA: 1})
	conn.next(t, fields()) // M_EI_NA_1

	conn.recv <- link.Event{Kind: link.EventData, PDU: []byte{0x64, 0x01}}
	conn.expectQuiet(t)
	if o.Stats().Decode != 1 {
		t.Fatalf("decode counter %d, want 1", o.Stats().Decode)
	}
}

func TestOutstationCloseIsIdempotent(t *testing.T) {
	o, conn, _ := started(t, OutstationOptions{CA: 1})
	conn.next(t, fields()) // M_EI_NA_1
	if err := o.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := o.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if !conn.isClosed() {
		t.Fatal("the link was not closed")
	}
	if conn.State() != link.StateDown {
		t.Fatalf("link state %d after close", conn.State())
	}
}

func TestOutstationStartPropagatesLinkErrors(t *testing.T) {
	conn := newFakeConn()
	conn.startErr = link.ErrTimeout
	o, err := NewOutstation(conn, OutstationOptions{CA: 1})
	if err != nil {
		t.Fatalf("new outstation: %v", err)
	}
	if err := o.Start(t.Context()); err == nil {
		t.Fatal("start ignored the link error")
	}
	if err := o.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestOutstationTimestampedChange(t *testing.T) {
	o, conn, store := started(t, OutstationOptions{
		CA:            1,
		Interrogation: InterrogationOptions{Timestamped: true},
	})
	ts := time.Date(2026, 12, 1, 10, 30, 15, 250*int(time.Millisecond), time.Local)
	if err := store.Add(Point{IOA: 9, Value: &iec.SinglePoint{Val: false}, Group: 1}); err != nil {
		t.Fatalf("add: %v", err)
	}
	conn.next(t, fields()) // M_EI_NA_1

	if err := store.Set(Point{IOA: 9, Value: &iec.SinglePoint{Val: true}, Group: 1, TS: ts}); err != nil {
		t.Fatalf("set: %v", err)
	}
	a := conn.next(t, fields())
	if a.Type != iec.MSPTB1 {
		t.Fatalf("change frame is %s, want M_SP_TB_1", a.Type)
	}
	got := a.Objects[0].(*iec.SinglePoint)
	if got.T == nil {
		t.Fatal("change frame carries no time tag")
	}
	if d := got.T.At.Sub(ts); d > time.Millisecond || d < -time.Millisecond {
		t.Fatalf("time tag %s, want %s", got.T.At, ts)
	}
	if o.Stats().Changes != 1 {
		t.Fatalf("change counter %d, want 1", o.Stats().Changes)
	}
}

func TestOutstationReinitialisesAfterALinkFailure(t *testing.T) {
	_, conn, _ := started(t, OutstationOptions{CA: 1})
	conn.next(t, fields()) // M_EI_NA_1

	conn.recv <- link.Event{Kind: link.EventLinkDown, Err: link.ErrClosed}
	conn.recv <- link.Event{Kind: link.EventLinkUp}
	again := conn.next(t, fields())
	if again.Type != iec.MEINA1 {
		t.Fatalf("frame after a link recovery is %s, want M_EI_NA_1", again.Type)
	}
	// The end-of-init flag is per session: a second event must not repeat it.
	conn.recv <- link.Event{Kind: link.EventTransferStarted}
	conn.expectQuiet(t)
}

func TestOutstationCountsUnhandledTypes(t *testing.T) {
	o, conn, _ := started(t, OutstationOptions{CA: 1})
	conn.next(t, fields()) // M_EI_NA_1

	conn.push(t, fields(), &iec.ASDU{Type: iec.CTSNA1, Cause: iec.Cause{Reason: iec.COTActivation},
		CA: 1, Objects: []iec.Object{&iec.TestCommand{Pattern: 1}}})
	conn.expectQuiet(t)
	if o.Stats().Unhandled != 1 {
		t.Fatalf("unhandled counter %d, want 1", o.Stats().Unhandled)
	}
}

func TestOutstationAnswersRead(t *testing.T) {
	_, conn, st := started(t, OutstationOptions{CA: 1})
	conn.next(t, fields()) // M_EI_NA_1
	if err := st.Add(Point{IOA: 7, Kind: KindSingle, Value: &iec.SinglePoint{IOA: 7, Val: true}, Group: 1}); err != nil {
		t.Fatalf("add: %v", err)
	}
	conn.push(t, fields(), &iec.ASDU{Type: iec.CRDNA1, Cause: iec.Cause{Reason: iec.COTRequest},
		CA: 1, Objects: []iec.Object{&iec.Read{IOA: 7}}})
	got := conn.next(t, fields())
	if got.Type != iec.MSPNA1 || got.Cause.Reason != iec.COTRequest || got.CA != 1 {
		t.Fatalf("answer = %s cause=%s ca=%d", got.Type, got.Cause, got.CA)
	}
	p, ok := got.Objects[0].(*iec.SinglePoint)
	if !ok || p.IOA != 7 || !p.Val {
		t.Fatalf("object = %+v", got.Objects[0])
	}
}

func TestOutstationReadUnknownAddress(t *testing.T) {
	_, conn, _ := started(t, OutstationOptions{CA: 1})
	conn.next(t, fields()) // M_EI_NA_1
	conn.push(t, fields(), &iec.ASDU{Type: iec.CRDNA1, Cause: iec.Cause{Reason: iec.COTRequest},
		CA: 1, Objects: []iec.Object{&iec.Read{IOA: 99}}})
	got := conn.next(t, fields())
	if got.Type != iec.CRDNA1 || got.Cause.Reason != iec.COTUnknownObjectAddress || !got.Cause.PN {
		t.Fatalf("answer = %s cause=%s pn=%v", got.Type, got.Cause, got.Cause.PN)
	}
}
