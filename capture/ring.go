package capture

import (
	"runtime"
	"sync/atomic"
)

// slot is one preallocated ring position. The payload storage is inline, so a
// producer copies into memory it already owns and never allocates.
type slot struct {
	// published holds position+1 once the entry is complete.
	published atomic.Uint64
	entry     Entry // PDU aliases buf while the slot is published
	buf       [MaxPDU]byte
}

// cursor is one reader's position. head is the next position the reader will
// consume, so position p may only be reused once every cursor has passed
// p-capacity.
type cursor struct {
	head atomic.Uint64
	// idle is set while the reader waits for data, so a producer only pays for a
	// wakeup when somebody is actually asleep.
	idle atomic.Bool
	// notify has capacity one: a pending wakeup is queued when it is non-empty.
	notify chan struct{}
}

// ring is a bounded, sequence-numbered frame queue: many lock-free producers,
// one cursor per reader, fixed storage, no allocation per frame.
//
// Producers claim a position with one compare-and-swap on tail and publish the
// slot by storing its sequence number last. A frame that does not fit, because
// the slowest reader has not consumed far enough, is counted as dropped and
// discarded: the producer never waits for a reader.
type ring struct {
	slots   []slot
	mask    uint64
	tail    atomic.Uint64 // next position a producer may claim
	dropped atomic.Uint64
	cursors []*cursor
}

// newRing allocates a ring of at least capacity slots, rounded up to a power of
// two, plus one cursor per reader.
func newRing(capacity, readers int) *ring {
	if capacity < 2 {
		capacity = 2
	}
	n := 2
	for n < capacity {
		n <<= 1
	}
	r := &ring{
		slots:   make([]slot, n),
		mask:    uint64(n - 1),
		cursors: make([]*cursor, 0, readers),
	}
	for range readers {
		r.cursors = append(r.cursors, &cursor{notify: make(chan struct{}, 1)})
	}
	return r
}

// roomState is the verdict on a candidate position.
type roomState uint8

const (
	// roomOK means the position may be claimed.
	roomOK roomState = iota
	// roomFull means the slowest reader has not consumed far enough.
	roomFull
	// roomRetry means other producers moved the ring while we looked, so the
	// answer describes a stale position and must be taken again.
	roomRetry
)

// room reports whether position pos may be claimed. It observes reader positions
// that only grow, so a full verdict is a lower bound: the frame is dropped and
// counted, never overwritten.
func (r *ring) room(pos uint64) roomState {
	if len(r.cursors) == 0 {
		return roomFull // nobody to consume: the frame is counted and dropped
	}
	for _, c := range r.cursors {
		head := c.head.Load()
		if head > pos {
			return roomRetry
		}
		if pos-head >= uint64(len(r.slots)) {
			return roomFull
		}
	}
	return roomOK
}

// claim reserves the next position, or reports that the ring is full.
func (r *ring) claim() (uint64, bool) {
	for {
		pos := r.tail.Load()
		switch r.room(pos) {
		case roomRetry:
			continue
		case roomFull:
			return 0, false
		case roomOK:
		}
		if r.tail.CompareAndSwap(pos, pos+1) {
			return pos, true
		}
	}
}

// publish copies pdu into the ring and reports whether the frame was retained.
// The sequence number is the claimed position plus one, so retained frames are
// numbered contiguously in drain order even when frames were dropped.
func (r *ring) publish(e Entry, pdu []byte) bool {
	pos, ok := r.claim()
	if !ok {
		r.dropped.Add(1)
		return false
	}
	s := &r.slots[pos&r.mask]
	n := copy(s.buf[:], pdu)
	if n < len(pdu) {
		e.Flags |= FlagTruncated
	}
	e.Seq = pos + 1
	e.PDU = s.buf[:n]
	s.entry = e
	s.published.Store(pos + 1)
	r.wake()
	return true
}

// next returns the entry at the cursor. It reports false when the ring holds
// nothing for this cursor and may spin briefly while a producer finishes
// copying a slot it has already claimed.
func (r *ring) next(c *cursor) (Entry, bool) {
	for {
		pos := c.head.Load()
		if pos == r.tail.Load() {
			return Entry{}, false
		}
		s := &r.slots[pos&r.mask]
		if s.published.Load() == pos+1 {
			return s.entry, true
		}
		runtime.Gosched()
	}
}

// tryNext is next without the spin: it reports false both when the ring is empty
// and when the entry is claimed but not published yet.
func (r *ring) tryNext(c *cursor) (Entry, bool) {
	pos := c.head.Load()
	if pos == r.tail.Load() {
		return Entry{}, false
	}
	s := &r.slots[pos&r.mask]
	if s.published.Load() != pos+1 {
		return Entry{}, false
	}
	return s.entry, true
}

// commit releases the entry at the cursor back to the producers. The caller must
// be done with the Entry and its PDU before calling it.
func (r *ring) commit(c *cursor) { c.head.Add(1) }

// wake nudges a sleeping reader that new data is available. It never blocks: a
// pending wakeup is already enough, and a reader that is busy reading finds the
// record on its next try instead.
func (r *ring) wake() {
	for _, c := range r.cursors {
		if !c.idle.Load() {
			continue
		}
		select {
		case c.notify <- struct{}{}:
		default:
		}
	}
}
