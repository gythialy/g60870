package capture

import (
	"bytes"
	"sync"
	"testing"
	"time"
)

// takeNext drains one entry from the cursor and copies its payload, because the
// slot is released as soon as the cursor moves on.
func takeNext(t *testing.T, r *ring, c *cursor) (Entry, bool) {
	t.Helper()
	e, ok := r.next(c)
	if !ok {
		return Entry{}, false
	}
	e = cloneEntry(e)
	r.commit(c)
	return e, true
}

func TestRingWrapPreservesOrder(t *testing.T) {
	const capacity, total = 4, 20
	r := newRing(capacity, 1)
	c := r.cursors[0]

	for i := range total {
		if !r.publish(Entry{Dir: DirIn}, []byte{byte(i)}) {
			t.Fatalf("publish %d was dropped in an empty ring", i)
		}
		e, ok := takeNext(t, r, c)
		if !ok {
			t.Fatalf("record %d missing after publish", i)
		}
		if e.Seq != uint64(i+1) {
			t.Fatalf("seq = %d, want %d", e.Seq, i+1)
		}
		if len(e.PDU) != 1 || e.PDU[0] != byte(i) {
			t.Fatalf("payload = %v, want [%d]", e.PDU, byte(i))
		}
	}
	if got := r.dropped.Load(); got != 0 {
		t.Fatalf("dropped = %d, want 0", got)
	}
	if _, ok := takeNext(t, r, c); ok {
		t.Fatal("ring yielded a record that was never published")
	}
}

// TestRingDropAccountingConcurrent floods a ring that nobody drains, so every
// frame beyond the capacity must be counted exactly once.
func TestRingDropAccountingConcurrent(t *testing.T) {
	const capacity, writers, perWriter = 8, 4, 250
	const attempts = writers * perWriter

	r := newRing(capacity, 1) // one cursor that never advances
	var wg sync.WaitGroup
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range perWriter {
				r.publish(Entry{Dir: DirOut}, []byte{0x68})
			}
		}()
	}
	wg.Wait()

	if got := r.dropped.Load(); got != attempts-capacity {
		t.Fatalf("dropped = %d, want %d", got, attempts-capacity)
	}
	if got := r.tail.Load(); got != capacity {
		t.Fatalf("tail = %d, want %d retained frames", got, capacity)
	}
	if got := r.dropped.Load() + r.tail.Load(); got != attempts {
		t.Fatalf("dropped+retained = %d, want %d attempts", got, attempts)
	}
}

// TestRingSlowestCursorGatesReuse proves that a reader which lags blocks reuse
// even while a faster reader keeps up.
func TestRingSlowestCursorGatesReuse(t *testing.T) {
	const capacity = 4
	r := newRing(capacity, 2)
	fast, slow := r.cursors[0], r.cursors[1]

	for range capacity {
		if !r.publish(Entry{Dir: DirIn}, []byte{1}) {
			t.Fatal("publish dropped before the ring was full")
		}
	}
	// The fast reader consumes everything; the slow one has consumed nothing.
	for range capacity {
		if _, ok := takeNext(t, r, fast); !ok {
			t.Fatal("fast reader lost a record")
		}
	}
	for _, v := range []byte{2, 3} {
		if r.publish(Entry{Dir: DirIn}, []byte{v}) {
			t.Fatal("ring reused a slot the slow reader had not consumed")
		}
	}
	if got := r.dropped.Load(); got != 2 {
		t.Fatalf("dropped = %d, want 2", got)
	}
	// Once the slow reader catches up the ring accepts frames again.
	if _, ok := takeNext(t, r, slow); !ok {
		t.Fatal("slow reader lost a record")
	}
	if !r.publish(Entry{Dir: DirIn}, []byte{4}) {
		t.Fatal("ring stayed full after the slow reader consumed")
	}
}

func TestRingWithoutReadersDropsEverything(t *testing.T) {
	r := newRing(4, 0)
	if r.publish(Entry{Dir: DirIn}, []byte{1}) {
		t.Fatal("a ring with no reader retained a frame")
	}
	if got := r.dropped.Load(); got != 1 {
		t.Fatalf("dropped = %d, want 1", got)
	}
}

func TestRingTruncatesOversizePayload(t *testing.T) {
	r := newRing(4, 1)
	e := Entry{Dir: DirIn}
	if !r.publish(e, bytes.Repeat([]byte{0xaa}, MaxPDU+20)) {
		t.Fatal("publish dropped in an empty ring")
	}
	got, ok := takeNext(t, r, r.cursors[0])
	if !ok {
		t.Fatal("record missing")
	}
	if got.Flags&FlagTruncated == 0 {
		t.Fatal("oversize payload was not flagged")
	}
	if len(got.PDU) != MaxPDU {
		t.Fatalf("payload = %d octets, want %d", len(got.PDU), MaxPDU)
	}
}

// TestRingTryNextDoesNotSpin checks the shutdown path: an unpublished claim must
// be reported as "nothing yet", not waited for.
func TestRingTryNextDoesNotSpin(t *testing.T) {
	r := newRing(4, 1)
	c := r.cursors[0]
	// Claim a position the way a producer would, without publishing it.
	r.tail.Add(1)
	if _, ok := r.tryNext(c); ok {
		t.Fatal("tryNext returned an unpublished record")
	}
	r.slots[0].published.Store(1)
	if _, ok := r.tryNext(c); !ok {
		t.Fatal("tryNext missed a published record")
	}
}

func TestRingWakeIsNonBlocking(t *testing.T) {
	r := newRing(4, 2)
	// Park both readers and fill their notification channels, so the next wake
	// has to fall through instead of blocking.
	for _, c := range r.cursors {
		c.idle.Store(true)
		c.notify <- struct{}{}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.wake()
		r.wake()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("wake blocked when a notification was already pending")
	}
}
