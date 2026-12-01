package station

import (
	"context"
	"testing"
	"time"

	"github.com/gythialy/g60870/link"
)

// newLoop returns a master and an outstation that talk to each other over an
// in-process pair: every PDU one side sends reaches the other as a data event.
// It is as close to a real exchange as a unit test gets without a wire.
func newLoop(t *testing.T, points ...Point) (*Master, *Outstation) {
	t.Helper()
	return newLoopWith(t, OutstationOptions{CA: 1}, points...)
}

// newLoopWith is newLoop with control over the outstation options.
func newLoopWith(t *testing.T, oopts OutstationOptions, points ...Point) (*Master, *Outstation) {
	t.Helper()
	mconn, oconn := newFakeConn(), newFakeConn()
	m, err := NewMaster(mconn, MasterOptions{CA: 1, Timeout: time.Second})
	if err != nil {
		t.Fatalf("master: %v", err)
	}
	out, err := NewOutstation(oconn, oopts)
	if err != nil {
		t.Fatalf("outstation: %v", err)
	}
	for _, p := range points {
		if err := out.Store().Add(p); err != nil {
			t.Fatalf("add point %d: %v", p.IOA, err)
		}
	}
	go relay(mconn.sentCh, oconn.recv)
	go relay(oconn.sentCh, mconn.recv)

	ctx, cancel := context.WithCancel(context.Background())
	m.begin(ctx)
	if err := out.Start(ctx); err != nil {
		t.Fatalf("outstation start: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = out.Close()
		_ = m.Close()
	})
	return m, out
}

// relay carries frames from one side of the pair to the other.
func relay(in <-chan []byte, out chan<- link.Event) {
	for pdu := range in {
		out <- link.Event{Kind: link.EventData, PDU: pdu}
	}
}
