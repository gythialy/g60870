package station

import (
	"errors"
	"sync"

	"github.com/gythialy/go60870/iec"
)

// Interrogation errors.
var (
	// ErrInterrogationBusy reports a second interrogation while one is being
	// answered. The answer is a negative activation confirmation.
	ErrInterrogationBusy = errors.New("station: interrogation already in progress")
	// ErrBadQOI reports a qualifier of interrogation outside 20..36.
	ErrBadQOI = errors.New("station: qualifier of interrogation out of range")
)

// Interrogation qualifiers that select a scope.
const (
	// QOIStation interrogates every point (station interrogation).
	QOIStation uint8 = 20
	// QOIGroup1 is the first group qualifier; groups 1..16 map to 21..36.
	QOIGroup1 uint8 = 21
)

// InterrogationOptions tunes the automatic answer.
type InterrogationOptions struct {
	// MaxObjects caps the objects in one frame. Zero uses 127.
	MaxObjects int
	// MaxBytes caps the encoded ASDU size in one frame. Zero uses 249, the
	// largest ASDU an IEC 104 frame can carry.
	MaxBytes int
	// Timestamped selects the time-tagged monitor types (M_*_TB_1) for the
	// interrogation answer and for the change/SOE frames.
	Timestamped bool
}

func (o InterrogationOptions) maxObjects() int {
	if o.MaxObjects <= 0 || o.MaxObjects > 127 {
		return 127
	}
	return o.MaxObjects
}

func (o InterrogationOptions) maxBytes() int {
	if o.MaxBytes <= 0 {
		return 249
	}
	return o.MaxBytes
}

// interrogator guards the single in-flight interrogation answer. The guard is
// held from the request until its ACTTERM leaves the queue, so two answers can
// never interleave.
type interrogator struct {
	mu   sync.Mutex
	busy bool
}

// begin claims the guard and reports whether it was free.
func (i *interrogator) begin() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.busy {
		return false
	}
	i.busy = true
	return true
}

// end releases the guard.
func (i *interrogator) end() {
	i.mu.Lock()
	i.busy = false
	i.mu.Unlock()
}

// inProgress reports whether an answer is still being delivered.
func (i *interrogator) inProgress() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.busy
}

// selectPoints returns the points one interrogation qualifier covers.
func selectPoints(snap []Point, qoi uint8) ([]Point, error) {
	if qoi == QOIStation {
		return snap, nil
	}
	if qoi < QOIGroup1 || qoi >= QOIGroup1+GroupCount {
		return nil, ErrBadQOI
	}
	group := int(qoi-QOIGroup1) + 1
	out := make([]Point, 0, len(snap)/GroupCount)
	for _, p := range snap {
		if p.Group == group {
			out = append(out, p)
		}
	}
	return out, nil
}

// interrogationCause maps a qualifier of interrogation to the cause of the data
// frames: COT 20 for the station, 21..36 for the groups.
func interrogationCause(qoi uint8) iec.Cause {
	return iec.Cause{Reason: iec.COT(qoi)}
}

// BuildInterrogationAnswer builds the frames answering one interrogation in
// send order: activation confirmation, the data frames, activation termination.
// The termination frame releases onFinish when it leaves the queue; pass nil
// when the answer is not queued.
func BuildInterrogationAnswer(snap []Point, qoi uint8, ca uint16, fl iec.FieldLengths,
	opts InterrogationOptions, onFinish func()) ([]Frame, error) {

	points, err := selectPoints(snap, qoi)
	if err != nil {
		return nil, err
	}
	cause := interrogationCause(qoi)
	data, err := buildDataFrames(points, ca, cause, fl, opts)
	if err != nil {
		return nil, err
	}
	frames := make([]Frame, 0, len(data)+2)
	frames = append(frames, Frame{
		ASDU: confirmASDU(ca, iec.CICNA1, &iec.Interrogation{IOA: 0, QOI: qoi},
			iec.COTActivationConfirm, false),
		Prio: PrioInterrogation,
	})
	for _, a := range data {
		frames = append(frames, Frame{ASDU: a, Prio: PrioInterrogation})
	}
	frames = append(frames, Frame{
		ASDU: confirmASDU(ca, iec.CICNA1, &iec.Interrogation{IOA: 0, QOI: qoi},
			iec.COTActivationTerminated, false),
		Prio:    PrioInterrogation,
		Release: onFinish,
	})
	return frames, nil
}

// buildDataFrames splits the points into frames. Only consecutive addresses of
// one kind share a frame, which is what allows the sequence form (SQ=1).
func buildDataFrames(points []Point, ca uint16, cause iec.Cause,
	fl iec.FieldLengths, opts InterrogationOptions) ([]*iec.ASDU, error) {

	var out []*iec.ASDU
	for i := 0; i < len(points); {
		kind := points[i].Kind
		j := i + 1
		for j < len(points) && points[j].Kind == kind && points[j].IOA == points[j-1].IOA+1 {
			j++
		}
		for run := points[i:j]; len(run) > 0; {
			n, err := chunkLen(run, ca, cause, fl, opts)
			if err != nil {
				return nil, err
			}
			out = append(out, dataASDU(run[:n], kind, ca, cause, opts.Timestamped))
			run = run[n:]
		}
		i = j
	}
	return out, nil
}

// chunkLen reports how many objects fit in one frame, honouring the object
// count and the encoded byte budget.
func chunkLen(run []Point, ca uint16, cause iec.Cause, fl iec.FieldLengths,
	opts InterrogationOptions) (int, error) {

	maxObj := opts.maxObjects()
	best := 1
	for n := 1; n <= len(run) && n <= maxObj; n++ {
		b, err := dataASDU(run[:n], run[0].Kind, ca, cause, opts.Timestamped).Encode(fl)
		if err != nil {
			return 0, err
		}
		if n > 1 && len(b) > opts.maxBytes() {
			break
		}
		best = n
	}
	return best, nil
}

// dataASDU wraps points of one kind into a monitor ASDU. A time-tagged answer
// stamps every object with the point timestamp.
func dataASDU(run []Point, kind ValueKind, ca uint16, cause iec.Cause, tagged bool) *iec.ASDU {
	objs := make([]iec.Object, len(run))
	for i := range run {
		v := run[i].Value
		if tagged {
			v = stampValue(v, run[i].TS)
		}
		objs[i] = v.(iec.Object)
	}
	// Every chunk carries consecutive addresses, so the sequence form is used
	// for single-object chunks as well; it costs nothing on the wire.
	return &iec.ASDU{
		Type:    kind.typeID(tagged),
		Cause:   cause,
		CA:      ca,
		SQ:      true,
		Objects: objs,
	}
}

// confirmASDU builds an ASDU answering one request: the request object is
// echoed so the master can correlate the answer. A nil object answers a request
// that carried none.
func confirmASDU(ca uint16, typ iec.TypeID, obj iec.Object, reason iec.COT, negative bool) *iec.ASDU {
	a := &iec.ASDU{
		Type:  typ,
		Cause: iec.Cause{Reason: reason, PN: negative},
		CA:    ca,
	}
	if obj != nil {
		a.Objects = []iec.Object{obj}
	}
	return a
}
