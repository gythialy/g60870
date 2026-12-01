package station

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/gythialy/go60870/iec"
)

func addScaled(t *testing.T, s *Store, ioa uint32, val int16, group int) {
	t.Helper()
	err := s.Add(Point{IOA: ioa, Value: &iec.Scaled{Val: val}, Group: group})
	if err != nil {
		t.Fatalf("add %d: %v", ioa, err)
	}
}

func TestStoreRejectsBadPoints(t *testing.T) {
	s := NewStore(4)
	addScaled(t, s, 1, 10, 1)

	cases := []struct {
		name  string
		point Point
		want  error
	}{
		{"duplicate", Point{IOA: 1, Value: &iec.Scaled{}, Group: 1}, ErrDuplicateIOA},
		{"group zero", Point{IOA: 2, Value: &iec.Scaled{}, Group: 0}, ErrBadGroup},
		{"group high", Point{IOA: 2, Value: &iec.Scaled{}, Group: GroupCount + 1}, ErrBadGroup},
		{"unsupported value", Point{IOA: 2, Value: "text", Group: 1}, ErrKindMismatch},
		{"kind mismatch", Point{IOA: 2, Kind: KindSingle, Value: &iec.Scaled{}, Group: 1}, ErrKindMismatch},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := s.Add(c.point); !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
		})
	}
	if s.Len() != 1 {
		t.Fatalf("store holds %d points, want 1", s.Len())
	}
}

func TestStoreSetPublishesOnlyChanges(t *testing.T) {
	s := NewStore(4)
	addScaled(t, s, 7, 1, 2)

	if err := s.Set(Point{IOA: 7, Value: &iec.Scaled{Val: 1}, Group: 2}); err != nil {
		t.Fatalf("set same value: %v", err)
	}
	select {
	case c := <-s.Changes():
		t.Fatalf("unchanged value published: %+v", c)
	default:
	}

	if err := s.Set(Point{IOA: 7, Value: &iec.Scaled{Val: 9}, Group: 2}); err != nil {
		t.Fatalf("set new value: %v", err)
	}
	select {
	case c := <-s.Changes():
		if c.Seq != 1 {
			t.Fatalf("sequence %d, want 1", c.Seq)
		}
		if got := c.Point.Value.(*iec.Scaled).Val; got != 9 {
			t.Fatalf("published value %d, want 9", got)
		}
	default:
		t.Fatal("changed value not published")
	}

	if err := s.Set(Point{IOA: 99, Value: &iec.Scaled{}, Group: 1}); !errors.Is(err, ErrUnknownIOA) {
		t.Fatalf("set unknown point: %v", err)
	}
	if err := s.Set(Point{IOA: 7, Value: &iec.SinglePoint{}, Group: 2}); !errors.Is(err, ErrKindMismatch) {
		t.Fatalf("set wrong kind: %v", err)
	}
}

func TestStoreFeedIsBounded(t *testing.T) {
	s := NewStore(1)
	addScaled(t, s, 1, 0, 1)
	for i := 1; i <= 5; i++ {
		if err := s.Set(Point{IOA: 1, Value: &iec.Scaled{Val: int16(i)}, Group: 1}); err != nil {
			t.Fatalf("set: %v", err)
		}
	}
	// One buffered change, four discarded, and Set never blocked.
	if got := s.Dropped(); got != 4 {
		t.Fatalf("dropped %d, want 4", got)
	}
}

func TestStoreSnapshotIsOrdered(t *testing.T) {
	const n = 10000
	s := NewStore(n)
	for i := 0; i < n; i++ {
		// A stride coprime with n scatters the insertion order.
		ioa := uint32((i * 7919) % n)
		group := int(ioa%GroupCount) + 1
		if err := s.Add(Point{IOA: ioa, Value: &iec.Normalized{Val: int16(ioa)}, Group: group}); err != nil {
			t.Fatalf("add %d: %v", ioa, err)
		}
	}
	snap := s.Snapshot()
	if len(snap) != n {
		t.Fatalf("snapshot holds %d points, want %d", len(snap), n)
	}
	for i := 1; i < len(snap); i++ {
		if snap[i-1].IOA >= snap[i].IOA {
			t.Fatalf("snapshot not ordered at %d: %d then %d", i, snap[i-1].IOA, snap[i].IOA)
		}
	}
	if got := snap[5]; got.IOA != 5 || got.Value.(*iec.Normalized).IOA != 5 {
		t.Fatalf("point %d does not carry address 5", got.IOA)
	}

	group := s.Group(3)
	if len(group) == 0 {
		t.Fatal("group 3 is empty")
	}
	for _, p := range group {
		if p.Group != 3 {
			t.Fatalf("group 3 contains a point of group %d", p.Group)
		}
	}
}

func TestStoreConcurrentAccess(t *testing.T) {
	const n = 1000
	s := NewStore(n)
	for i := uint32(0); i < n; i++ {
		addScaled(t, s, i, 0, 1)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(2)
	go func() { // writers
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			ioa := uint32(i) % n
			if err := s.Set(Point{IOA: ioa, Value: &iec.Scaled{Val: int16(i)}, Group: 1}); err != nil {
				t.Errorf("set %d: %v", ioa, err)
				return
			}
		}
	}()
	go func() { // a reader that keeps draining the change feed
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			case <-s.Changes():
			}
		}
	}()

	// Interrogation-style snapshots must stay consistent and ordered while the
	// table is being written.
	for i := 0; i < 200; i++ {
		snap := s.Snapshot()
		if len(snap) != n {
			t.Fatalf("snapshot holds %d points, want %d", len(snap), n)
		}
		for j := 1; j < len(snap); j++ {
			if snap[j-1].IOA >= snap[j].IOA {
				t.Fatalf("snapshot not ordered at %d", j)
			}
		}
		s.Group(1)
	}
	close(stop)
	wg.Wait()
}

func TestPointCloneIsIndependent(t *testing.T) {
	s := NewStore(2)
	ts := time.Now()
	if err := s.Add(Point{IOA: 3, Value: &iec.SinglePoint{Val: true}, Group: 1, TS: ts}); err != nil {
		t.Fatalf("add: %v", err)
	}
	snap := s.Snapshot()
	snap[0].Value.(*iec.SinglePoint).Val = false

	got, ok := s.Get(3)
	if !ok {
		t.Fatal("point 3 vanished")
	}
	if !got.Value.(*iec.SinglePoint).Val {
		t.Fatal("a snapshot handed out a value the store still shares")
	}
}

func TestStoreHandlesEveryValueKind(t *testing.T) {
	cases := []struct {
		kind   ValueKind
		plain  iec.TypeID
		tagged iec.TypeID
		first  any
		second any
	}{
		{KindSingle, iec.MSPNA1, iec.MSPTB1, &iec.SinglePoint{Val: true}, &iec.SinglePoint{Val: false}},
		{KindDouble, iec.MDPNA1, iec.MDPTB1, &iec.DoublePoint{Val: 1}, &iec.DoublePoint{Val: 2}},
		{KindStep, iec.MSTNA1, iec.MSTTB1, &iec.StepPosition{Val: 1}, &iec.StepPosition{Val: -1}},
		{KindBits, iec.MBONA1, iec.MBOTB1, &iec.Bitstring32{Val: 1}, &iec.Bitstring32{Val: 0xffffffff}},
		{KindNormalized, iec.MMENA1, iec.MMETD1, &iec.Normalized{Val: 100}, &iec.Normalized{Val: -100}},
		{KindScaled, iec.MMENB1, iec.MMETE1, &iec.Scaled{Val: 7}, &iec.Scaled{Val: -7}},
		{KindFloat, iec.MMENC1, iec.MMETF1, &iec.Float{Val: 1.5}, &iec.Float{Val: -1.5}},
		{KindCounter, iec.MITNA1, iec.MITTBB1, &iec.Counter{Count: 1, Seq: 2}, &iec.Counter{Count: -1, Carry: true}},
		{KindPacked, iec.MPSNA1, iec.MPSNA1, &iec.PackedSinglePoint{SP: 1, CD: 2}, &iec.PackedSinglePoint{SP: 3, CD: 4}},
	}
	for _, c := range cases {
		t.Run(c.kind.String(), func(t *testing.T) {
			s := NewStore(2)
			if err := s.Add(Point{IOA: 5, Value: c.first, Group: 1}); err != nil {
				t.Fatalf("add: %v", err)
			}
			p, ok := s.Get(5)
			if !ok || p.Kind != c.kind {
				t.Fatalf("kind %s, want %s", p.Kind, c.kind)
			}
			if got := c.kind.typeID(false); got != c.plain {
				t.Fatalf("plain type %s, want %s", got, c.plain)
			}
			if got := c.kind.typeID(true); got != c.tagged {
				t.Fatalf("tagged type %s, want %s", got, c.tagged)
			}
			if err := s.Set(Point{IOA: 5, Value: c.second, Group: 1}); err != nil {
				t.Fatalf("set: %v", err)
			}
			select {
			case change := <-s.Changes():
				if objectKey(change.Point.Value) != objectKey(c.second) {
					t.Fatal("the change does not carry the new value")
				}
			default:
				t.Fatal("no change published")
			}
			// The value forms are accepted and normalised to pointers.
			s2 := NewStore(1)
			if err := s2.Add(Point{IOA: 6, Value: valueForm(c.second), Group: 1}); err != nil {
				t.Fatalf("add value form: %v", err)
			}
			if p, _ := s2.Get(6); objectKey(p.Value) != objectKey(c.second) {
				t.Fatal("value form was not normalised")
			}
		})
	}
}

// valueForm returns the non-pointer form of one information element.
func valueForm(v any) any {
	switch x := v.(type) {
	case *iec.SinglePoint:
		return *x
	case *iec.DoublePoint:
		return *x
	case *iec.StepPosition:
		return *x
	case *iec.Bitstring32:
		return *x
	case *iec.Normalized:
		return *x
	case *iec.Scaled:
		return *x
	case *iec.Float:
		return *x
	case *iec.Counter:
		return *x
	default:
		return v
	}
}

func TestValueKindString(t *testing.T) {
	for _, k := range []ValueKind{KindSingle, KindDouble, KindStep, KindBits, KindNormalized,
		KindScaled, KindFloat, KindCounter, KindPacked} {
		if k.String() == "invalid" || k.String() == "" {
			t.Fatalf("kind %d has no name", k)
		}
	}
	if ValueKind(0).String() != "invalid" {
		t.Fatal("the zero kind is not rejected")
	}
	if ValueKind(0).typeID(false) != 0 {
		t.Fatal("the zero kind has a wire type")
	}
}
