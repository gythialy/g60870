package station

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/gythialy/g60870/iec"
)

// QualityFlags is the decoded quality descriptor of one object.
type QualityFlags struct {
	OV bool
	BL bool
	SB bool
	NT bool
	IV bool
}

// String renders the flags as a compact set, e.g. "BL|NT".
func (q QualityFlags) String() string {
	var parts []string
	for _, f := range []struct {
		name string
		set  bool
	}{{"OV", q.OV}, {"BL", q.BL}, {"SB", q.SB}, {"NT", q.NT}, {"IV", q.IV}} {
		if f.set {
			parts = append(parts, f.name)
		}
	}
	return strings.Join(parts, "|")
}

// ObjectView is one information object as a viewer needs it: the value, its
// quality, when it was stamped and which cause last touched it.
type ObjectView struct {
	CA      uint16
	IOA     uint32
	Type    iec.TypeID
	Value   any
	Quality QualityFlags
	Time    time.Time
	COT     iec.COT
}

// SnapshotView returns every known object ordered by address, with ca stamped
// into each row. The result is a copy: mutating it cannot change the store.
func (s *Store) SnapshotView(ca uint16) []ObjectView {
	s.mu.RLock()
	ioas := make([]uint32, len(s.order))
	copy(ioas, s.order)
	out := make([]ObjectView, 0, len(ioas))
	for _, ioa := range ioas {
		p := s.points[ioa]
		out = append(out, ObjectView{
			CA:      ca,
			IOA:     p.IOA,
			Type:    p.Kind.typeID(false),
			Value:   cloneValue(p.Value),
			Quality: qualityOf(p.Value),
			Time:    p.TS,
			COT:     s.causes[ioa],
		})
	}
	s.mu.RUnlock()
	return out
}

// WriteCSV writes the snapshot as CSV with a fixed header. Timestamps are RFC
// 3339 in UTC; the store lock is not held during the write.
func (s *Store) WriteCSV(w io.Writer, ca uint16) error {
	rows := s.SnapshotView(ca)
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"ca", "ioa", "type", "value", "quality", "time", "cot"}); err != nil {
		return err
	}
	for _, r := range rows {
		if err := cw.Write([]string{
			strconv.Itoa(int(r.CA)),
			strconv.Itoa(int(r.IOA)),
			r.Type.String(),
			fmt.Sprint(r.Value),
			r.Quality.String(),
			r.Time.UTC().Format(time.RFC3339Nano),
			strconv.Itoa(int(r.COT)),
		}); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// Snapshot returns the outstation's objects with its common address.
func (o *Outstation) Snapshot() []ObjectView { return o.store.SnapshotView(o.opts.CA) }

// WriteCSV writes the outstation's objects with its common address.
func (o *Outstation) WriteCSV(w io.Writer) error { return o.store.WriteCSV(w, o.opts.CA) }

// qualityOf extracts the quality descriptor from a point value.
func qualityOf(v any) QualityFlags {
	switch x := v.(type) {
	case *iec.SinglePoint:
		return QualityFlags{OV: x.Q.OV, BL: x.Q.BL, SB: x.Q.SB, NT: x.Q.NT, IV: x.Q.IV}
	case *iec.DoublePoint:
		return QualityFlags{OV: x.Q.OV, BL: x.Q.BL, SB: x.Q.SB, NT: x.Q.NT, IV: x.Q.IV}
	case *iec.StepPosition:
		return QualityFlags{OV: x.Q.OV, BL: x.Q.BL, SB: x.Q.SB, NT: x.Q.NT, IV: x.Q.IV}
	case *iec.Bitstring32:
		return QualityFlags{OV: x.Q.OV, BL: x.Q.BL, SB: x.Q.SB, NT: x.Q.NT, IV: x.Q.IV}
	case *iec.Normalized:
		return QualityFlags{OV: x.Q.OV, BL: x.Q.BL, SB: x.Q.SB, NT: x.Q.NT, IV: x.Q.IV}
	case *iec.Scaled:
		return QualityFlags{OV: x.Q.OV, BL: x.Q.BL, SB: x.Q.SB, NT: x.Q.NT, IV: x.Q.IV}
	case *iec.Float:
		return QualityFlags{OV: x.Q.OV, BL: x.Q.BL, SB: x.Q.SB, NT: x.Q.NT, IV: x.Q.IV}
	case *iec.Counter:
		return QualityFlags{IV: x.Invalid}
	case *iec.PackedSinglePoint:
		return QualityFlags{OV: x.Q.OV, BL: x.Q.BL, SB: x.Q.SB, NT: x.Q.NT, IV: x.Q.IV}
	case *iec.ProtectionEvent:
		return QualityFlags{BL: x.Q.BL, SB: x.Q.SB, NT: x.Q.NT, IV: x.Q.IV}
	}
	return QualityFlags{}
}
