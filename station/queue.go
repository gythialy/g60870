package station

import (
	"sync"

	"github.com/gythialy/go60870/iec"
	"github.com/gythialy/go60870/link"
)

// Priority orders outbound ASDUs. The value is the send order: lower goes first.
type Priority uint8

// Outbound priorities, highest first.
const (
	// PrioEndOfInit carries M_EI_NA_1; the master must see it first.
	PrioEndOfInit Priority = iota
	// PrioInterrogation carries ACTCON, the interrogation data and ACTTERM.
	PrioInterrogation
	// PrioCommand carries command confirmations.
	PrioCommand
	// PrioChange carries spontaneous changes and SOE.
	PrioChange
	// PrioClock carries the clock synchronisation confirmation.
	PrioClock
	// PrioMeasurement carries cyclic and background measurements.
	PrioMeasurement
	prioCount
)

// String returns the priority name.
func (p Priority) String() string {
	switch p {
	case PrioEndOfInit:
		return "end-of-init"
	case PrioInterrogation:
		return "interrogation"
	case PrioCommand:
		return "command"
	case PrioChange:
		return "change"
	case PrioClock:
		return "clock"
	case PrioMeasurement:
		return "measurement"
	default:
		return "invalid"
	}
}

// Class maps the priority to the IEC 60870-5-101 data class: events and
// confirmations travel as class 1, bulk answers as class 2. IEC 104 ignores it.
func (p Priority) Class() link.Class {
	switch p {
	case PrioEndOfInit, PrioCommand, PrioChange:
		return link.Class1
	default:
		return link.Class2
	}
}

// Frame is one outbound ASDU together with its queue priority. Release, when
// set, runs once the frame has left the queue.
type Frame struct {
	ASDU    *iec.ASDU
	Prio    Priority
	Release func()
}

// Queue is a bounded multi-level priority queue. Equal priorities stay FIFO.
// It is safe for concurrent producers and one consumer.
type Queue struct {
	mu      sync.Mutex
	cap     int
	levels  [prioCount][]Frame
	n       int
	dropped uint64
}

// NewQueue returns a queue holding at most capacity frames. A non-positive
// capacity uses 1024.
func NewQueue(capacity int) *Queue {
	if capacity <= 0 {
		capacity = 1024
	}
	return &Queue{cap: capacity}
}

// Push appends one frame. When the queue is full the newest frame of the lowest
// queued priority is evicted to make room for a more important arrival; the
// arrival itself is rejected when it is not more important. Either way the
// eviction or rejection is counted by Dropped, and the Release hook of the
// frame that never reaches the wire still runs.
func (q *Queue) Push(f Frame) bool {
	if f.ASDU == nil || f.Prio >= prioCount {
		releaseFrame(f)
		return false
	}
	var evicted Frame
	q.mu.Lock()
	accepted := true
	if q.n >= q.cap {
		if low := q.lowestLocked(); low <= f.Prio {
			accepted = false
		} else {
			evicted = q.evictLocked(low)
		}
		q.dropped++
	}
	if accepted {
		q.levels[f.Prio] = append(q.levels[f.Prio], f)
		q.n++
	}
	q.mu.Unlock()
	releaseFrame(evicted)
	if !accepted {
		releaseFrame(f)
	}
	return accepted
}

// releaseFrame runs a frame's release hook outside the queue lock.
func releaseFrame(f Frame) {
	if f.Release != nil {
		f.Release()
	}
}

// Pop removes the most important frame, FIFO within one priority.
func (q *Queue) Pop() (Frame, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for p := Priority(0); p < prioCount; p++ {
		if len(q.levels[p]) == 0 {
			continue
		}
		f := q.levels[p][0]
		q.levels[p] = q.levels[p][1:]
		q.n--
		return f, true
	}
	return Frame{}, false
}

// Len reports how many frames are queued.
func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.n
}

// Dropped reports rejected and evicted frames.
func (q *Queue) Dropped() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.dropped
}

// lowestLocked returns the index of the lowest non-empty priority.
func (q *Queue) lowestLocked() Priority {
	for p := prioCount - 1; p > 0; p-- {
		if len(q.levels[p]) > 0 {
			return p
		}
	}
	return 0
}

// evictLocked removes the newest frame of one priority level.
func (q *Queue) evictLocked(p Priority) Frame {
	buf := q.levels[p]
	if len(buf) == 0 {
		return Frame{}
	}
	f := buf[len(buf)-1]
	q.levels[p] = buf[:len(buf)-1]
	q.n--
	return f
}
