package station

import (
	"sync"

	"github.com/gythialy/g60870/iec"
)

// C_CI_NA_1 qualifier of counter interrogation (QCC): bits 1-6 carry the
// request (RQT) and bits 7-8 the freeze qualifier (FRZ). The two fields share
// one octet, so a caller that edits one must not overwrite the other.
const (
	qccRqtMask  uint8 = 0x3F
	qccFrzMask  uint8 = 0xC0
	qccMaxRqt   uint8 = 5
	qccFrzShift       = 6
)

// Counter request qualifiers (RQT): groups 1-4 and the general request. Any
// other value is reserved.
const (
	CounterGroup1  uint8 = 1
	CounterGroup2  uint8 = 2
	CounterGroup3  uint8 = 3
	CounterGroup4  uint8 = 4
	CounterGeneral uint8 = 5
)

// Counter freeze qualifiers (FRZ).
const (
	// CounterRead sends the counters without freezing them.
	CounterRead uint8 = 0
	// CounterFreeze copies the counters into the frozen snapshot and keeps
	// the running values.
	CounterFreeze uint8 = 1
	// CounterFreezeReset copies the counters and then zeroes the running
	// values.
	CounterFreezeReset uint8 = 2
	// CounterReset zeroes the running values and drops the frozen snapshot.
	CounterReset uint8 = 3
)

// CounterQualifier builds a QCC out of a request and a freeze qualifier. Both
// arguments are masked to their field rather than rejected, because this builds
// an octet and nothing else: an out-of-range frz becomes 0 instead of failing.
// Validation belongs where the request is sent — CounterInterrogate refuses a
// reserved RQT before the frame is encoded.
func CounterQualifier(rqt, frz uint8) uint8 {
	return rqt&qccRqtMask | frz<<qccFrzShift
}

// CounterRequest returns the RQT field of qcc.
func CounterRequest(qcc uint8) uint8 { return qcc & qccRqtMask }

// CounterFreezeQualifier returns the FRZ field of qcc.
func CounterFreezeQualifier(qcc uint8) uint8 { return (qcc & qccFrzMask) >> qccFrzShift }

// frozenCounters is the per-counter frozen snapshot an outstation keeps. A
// freeze copies the running counter here; a read reports this copy instead of
// the running value until the next freeze or reset.
type frozenCounters struct {
	mu     sync.Mutex
	values map[uint32]iec.Counter
}

func newFrozenCounters() *frozenCounters {
	return &frozenCounters{values: make(map[uint32]iec.Counter)}
}

func (f *frozenCounters) put(ioa uint32, c iec.Counter) {
	f.mu.Lock()
	f.values[ioa] = c
	f.mu.Unlock()
}

func (f *frozenCounters) drop(ioa uint32) {
	f.mu.Lock()
	delete(f.values, ioa)
	f.mu.Unlock()
}

func (f *frozenCounters) get(ioa uint32) (iec.Counter, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.values[ioa]
	return c, ok
}
