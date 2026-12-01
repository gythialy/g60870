package station

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gythialy/g60870/iec"
)

// Store errors.
var (
	// ErrDuplicateIOA reports an insertion of an address that already exists.
	ErrDuplicateIOA = errors.New("station: duplicate information object address")
	// ErrUnknownIOA reports an update of an address that was never added.
	ErrUnknownIOA = errors.New("station: unknown information object address")
	// ErrBadGroup reports an interrogation group outside 1..16.
	ErrBadGroup = errors.New("station: interrogation group out of range")
	// ErrKindMismatch reports a value that does not match the point kind.
	ErrKindMismatch = errors.New("station: point kind does not match value")
)

// GroupCount is the number of interrogation groups (QOI 21..36).
const GroupCount = 16

// ValueKind classifies the information element a point carries. The zero value
// is invalid so a point built without a kind is rejected, not silently stored.
type ValueKind uint8

// Point value kinds.
const (
	KindSingle     ValueKind = iota + 1 // iec.SinglePoint
	KindDouble                          // iec.DoublePoint
	KindStep                            // iec.StepPosition
	KindBits                            // iec.Bitstring32
	KindNormalized                      // iec.Normalized
	KindScaled                          // iec.Scaled
	KindFloat                           // iec.Float
	KindCounter                         // iec.Counter
	KindPacked                          // iec.PackedSinglePoint
)

// String returns the kind name.
func (k ValueKind) String() string {
	switch k {
	case KindSingle:
		return "single"
	case KindDouble:
		return "double"
	case KindStep:
		return "step"
	case KindBits:
		return "bits"
	case KindNormalized:
		return "normalized"
	case KindScaled:
		return "scaled"
	case KindFloat:
		return "float"
	case KindCounter:
		return "counter"
	case KindPacked:
		return "packed"
	default:
		return "invalid"
	}
}

// typeID returns the monitor type used on the wire for this kind. tagged
// selects the time-tagged variants (M_*_TB_1) used for SOE upload.
func (k ValueKind) typeID(tagged bool) iec.TypeID {
	switch k {
	case KindSingle:
		if tagged {
			return iec.MSPTB1
		}
		return iec.MSPNA1
	case KindDouble:
		if tagged {
			return iec.MDPTB1
		}
		return iec.MDPNA1
	case KindStep:
		if tagged {
			return iec.MSTTB1
		}
		return iec.MSTNA1
	case KindBits:
		if tagged {
			return iec.MBOTB1
		}
		return iec.MBONA1
	case KindNormalized:
		if tagged {
			return iec.MMETD1
		}
		return iec.MMENA1
	case KindScaled:
		if tagged {
			return iec.MMETE1
		}
		return iec.MMENB1
	case KindFloat:
		if tagged {
			return iec.MMETF1
		}
		return iec.MMENC1
	case KindCounter:
		if tagged {
			return iec.MITTBB1
		}
		return iec.MITNA1
	case KindPacked:
		return iec.MPSNA1
	default:
		return 0
	}
}

// Point is one entry of the point table.
type Point struct {
	IOA   uint32
	Kind  ValueKind
	Value any // *iec.SinglePoint, *iec.DoublePoint, ... share the point address
	Group int // interrogation group, 1..16
	TS    time.Time
}

// Clone returns a copy whose value is owned by the caller.
func (p Point) Clone() Point {
	p.Value = cloneValue(p.Value)
	return p
}

// prepare validates the point and returns the canonical form: a private copy of
// the value whose address equals the point address.
func (p Point) prepare() (Point, error) {
	if p.Group < 1 || p.Group > GroupCount {
		return Point{}, fmt.Errorf("%w: %d", ErrBadGroup, p.Group)
	}
	v, kind, err := normalizeValue(p.IOA, p.Value)
	if err != nil {
		return Point{}, err
	}
	if p.Kind != 0 && p.Kind != kind {
		return Point{}, fmt.Errorf("%w: point %d declares %s but carries %T", ErrKindMismatch, p.IOA, p.Kind, p.Value)
	}
	p.Kind = kind
	p.Value = v
	return p, nil
}

// Change is one published point update.
type Change struct {
	Seq   uint64
	Point Point
}

// Store is a concurrent point table. Reads take a read lock and copy; writes
// publish on a bounded change feed and never call back into the caller.
type Store struct {
	mu      sync.RWMutex
	points  map[uint32]Point
	causes  map[uint32]iec.COT
	order   []uint32 // ascending information object addresses
	changes chan Change
	seq     atomic.Uint64
	dropped atomic.Uint64
}

// NewStore returns a store whose change feed buffers feedSize entries. A
// non-positive size uses 256.
func NewStore(feedSize int) *Store {
	if feedSize <= 0 {
		feedSize = 256
	}
	return &Store{
		points:  make(map[uint32]Point),
		causes:  make(map[uint32]iec.COT),
		changes: make(chan Change, feedSize),
	}
}

// Add registers a new point. A duplicate address and an out-of-range group are
// rejected; so is a value that disagrees with the declared kind.
func (s *Store) Add(p Point) error {
	np, err := p.prepare()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.points[np.IOA]; exists {
		return fmt.Errorf("%w: %d", ErrDuplicateIOA, np.IOA)
	}
	s.points[np.IOA] = np
	i := sort.Search(len(s.order), func(i int) bool { return s.order[i] >= np.IOA })
	s.order = append(s.order, 0)
	copy(s.order[i+1:], s.order[i:])
	s.order[i] = np.IOA
	return nil
}

// Set updates an existing point and publishes a change when the value differs.
// The timestamp is adopted even when the value is unchanged.
func (s *Store) Set(p Point) error { return s.SetWithCause(p, 0) }

// SetWithCause updates a point and records the cause that touched it.
func (s *Store) SetWithCause(p Point, cause iec.COT) error {
	np, err := p.prepare()
	if err != nil {
		return err
	}
	s.mu.Lock()
	old, ok := s.points[np.IOA]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("%w: %d", ErrUnknownIOA, np.IOA)
	}
	if old.Kind != np.Kind {
		s.mu.Unlock()
		return fmt.Errorf("%w: point %d is %s but the value is %s", ErrKindMismatch, np.IOA, old.Kind, np.Kind)
	}
	s.points[np.IOA] = np
	s.causes[np.IOA] = cause
	s.mu.Unlock()
	if !sameValue(old.Value, np.Value) {
		s.publish(np)
	}
	return nil
}

// Get returns one point.
func (s *Store) Get(ioa uint32) (Point, bool) {
	s.mu.RLock()
	p, ok := s.points[ioa]
	s.mu.RUnlock()
	return p, ok
}

// Snapshot returns every point ordered by address.
func (s *Store) Snapshot() []Point {
	s.mu.RLock()
	ioas := make([]uint32, len(s.order))
	copy(ioas, s.order)
	out := make([]Point, len(ioas))
	for i, ioa := range ioas {
		out[i] = s.points[ioa]
	}
	s.mu.RUnlock()
	return clonePoints(out)
}

// Group returns the points of one interrogation group ordered by address.
func (s *Store) Group(group int) []Point {
	all := s.Snapshot()
	out := all[:0]
	for _, p := range all {
		if p.Group == group {
			out = append(out, p)
		}
	}
	return out
}

// Len reports how many points the table holds.
func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.points)
}

// Changes is the bounded change feed. A subscriber that falls behind loses
// entries; Dropped counts them.
func (s *Store) Changes() <-chan Change { return s.changes }

// Dropped reports how many changes were discarded because the feed was full.
func (s *Store) Dropped() uint64 { return s.dropped.Load() }

// publish offers one change without blocking the writer.
func (s *Store) publish(p Point) {
	select {
	case s.changes <- Change{Seq: s.seq.Add(1), Point: p}:
	default:
		s.dropped.Add(1)
	}
}

// clonePoints copies the values so a reader cannot mutate the table.
func clonePoints(in []Point) []Point {
	for i := range in {
		in[i] = in[i].Clone()
	}
	return in
}

// normalizeValue boxes a value into its pointer form, copies it and pins the
// address to the point address.
func normalizeValue(ioa uint32, v any) (any, ValueKind, error) {
	switch x := asObject(v).(type) {
	case *iec.SinglePoint:
		c := *x
		c.IOA = ioa
		return &c, KindSingle, nil
	case *iec.DoublePoint:
		c := *x
		c.IOA = ioa
		return &c, KindDouble, nil
	case *iec.StepPosition:
		c := *x
		c.IOA = ioa
		return &c, KindStep, nil
	case *iec.Bitstring32:
		c := *x
		c.IOA = ioa
		return &c, KindBits, nil
	case *iec.Normalized:
		c := *x
		c.IOA = ioa
		return &c, KindNormalized, nil
	case *iec.Scaled:
		c := *x
		c.IOA = ioa
		return &c, KindScaled, nil
	case *iec.Float:
		c := *x
		c.IOA = ioa
		return &c, KindFloat, nil
	case *iec.Counter:
		c := *x
		c.IOA = ioa
		return &c, KindCounter, nil
	case *iec.PackedSinglePoint:
		c := *x
		c.IOA = ioa
		return &c, KindPacked, nil
	default:
		return nil, 0, fmt.Errorf("%w: unsupported value %T", ErrKindMismatch, v)
	}
}

// asObject boxes a value-form information element into its pointer form so the
// store holds exactly one representation.
func asObject(v any) any {
	switch x := v.(type) {
	case iec.SinglePoint:
		return &x
	case iec.DoublePoint:
		return &x
	case iec.StepPosition:
		return &x
	case iec.Bitstring32:
		return &x
	case iec.Normalized:
		return &x
	case iec.Scaled:
		return &x
	case iec.Float:
		return &x
	case iec.Counter:
		return &x
	case iec.PackedSinglePoint:
		return &x
	default:
		return v
	}
}

// stampValue copies an information element and sets its time tag, which the
// time-tagged monitor types require. A zero ts means "now".
func stampValue(v any, ts time.Time) any {
	if ts.IsZero() {
		ts = time.Now()
	}
	tag := iec.CP56From(ts)
	switch x := asObject(v).(type) {
	case *iec.SinglePoint:
		c := *x
		c.T = &tag
		return &c
	case *iec.DoublePoint:
		c := *x
		c.T = &tag
		return &c
	case *iec.StepPosition:
		c := *x
		c.T = &tag
		return &c
	case *iec.Bitstring32:
		c := *x
		c.T = &tag
		return &c
	case *iec.Normalized:
		c := *x
		c.T = &tag
		return &c
	case *iec.Scaled:
		c := *x
		c.T = &tag
		return &c
	case *iec.Float:
		c := *x
		c.T = &tag
		return &c
	case *iec.Counter:
		c := *x
		c.T = &tag
		return &c
	default:
		return v // M_PS_NA_1 and M_EP_*_1 carry no CP56 tag
	}
}

// cloneValue copies one information element.
func cloneValue(v any) any {
	if v == nil {
		return nil
	}
	c, _, err := normalizeValue(0, v)
	if err != nil {
		return v
	}
	setIOA(c, valueIOA(v))
	return c
}

// setIOA rewrites the address of a normalised information element.
func setIOA(v any, ioa uint32) {
	switch x := v.(type) {
	case *iec.SinglePoint:
		x.IOA = ioa
	case *iec.DoublePoint:
		x.IOA = ioa
	case *iec.StepPosition:
		x.IOA = ioa
	case *iec.Bitstring32:
		x.IOA = ioa
	case *iec.Normalized:
		x.IOA = ioa
	case *iec.Scaled:
		x.IOA = ioa
	case *iec.Float:
		x.IOA = ioa
	case *iec.Counter:
		x.IOA = ioa
	case *iec.PackedSinglePoint:
		x.IOA = ioa
	}
}

// valueIOA reports the address carried by an information element.
func valueIOA(v any) uint32 {
	if o, ok := asObject(v).(iec.Object); ok {
		return o.Addr()
	}
	return 0
}

// sameValue reports whether two information elements carry the same content
// apart from the address.
func sameValue(a, b any) bool {
	if _, ok := asObject(a).(iec.Object); !ok {
		return false
	}
	if _, ok := asObject(b).(iec.Object); !ok {
		return false
	}
	return objectKey(a) == objectKey(b)
}

// valueKey is the comparable content of an information element. Timestamps are
// deliberately excluded: they change on every scan and are not a state change.
type valueKey struct {
	kind  ValueKind
	num   uint32 // unsigned value
	snum  int32  // signed value
	aux   uint32 // bitstring, float bits or packed complement
	seq   uint8
	q     uint8
	flags uint8
}

// objectKey renders the content of one information element.
func objectKey(v any) valueKey {
	switch x := asObject(v).(type) {
	case *iec.SinglePoint:
		return valueKey{kind: KindSingle, num: uint32(boolBit(x.Val)), q: x.Q.Byte()}
	case *iec.DoublePoint:
		return valueKey{kind: KindDouble, num: uint32(x.Val & 0x03), q: x.Q.Byte()}
	case *iec.StepPosition:
		return valueKey{kind: KindStep, snum: int32(x.Val), flags: boolBit(x.Transient), q: x.Q.Byte()}
	case *iec.Bitstring32:
		return valueKey{kind: KindBits, aux: x.Val, q: x.Q.Byte()}
	case *iec.Normalized:
		return valueKey{kind: KindNormalized, snum: int32(x.Val), q: x.Q.Byte()}
	case *iec.Scaled:
		return valueKey{kind: KindScaled, snum: int32(x.Val), q: x.Q.Byte()}
	case *iec.Float:
		return valueKey{kind: KindFloat, aux: math.Float32bits(x.Val), q: x.Q.Byte()}
	case *iec.Counter:
		return valueKey{kind: KindCounter, snum: x.Count, seq: x.Seq, flags: counterFlags(x)}
	case *iec.PackedSinglePoint:
		return valueKey{kind: KindPacked, num: uint32(x.SP), aux: uint32(x.CD), q: x.Q.Byte()}
	default:
		return valueKey{}
	}
}

// counterFlags packs the counter status bits into one comparable octet.
func counterFlags(c *iec.Counter) uint8 {
	var b uint8
	b |= boolBit(c.Carry)
	b |= boolBit(c.Adjusted) << 1
	b |= boolBit(c.Invalid) << 2
	return b
}

// boolBit renders a flag as 0 or 1.
func boolBit(b bool) uint8 {
	if b {
		return 1
	}
	return 0
}
