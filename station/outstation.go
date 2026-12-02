package station

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gythialy/g60870/iec"
	"github.com/gythialy/g60870/link"
	"github.com/gythialy/g60870/profile"
)

// DefaultSendTimeout bounds one outbound link write.
const DefaultSendTimeout = 5 * time.Second

// OutstationOptions configures a controlled station.
type OutstationOptions struct {
	// CA is the common address this station answers.
	CA uint16
	// Fields fixes the ASDU header widths. Zero resolves from Profile.
	Fields iec.FieldLengths
	// Encode picks the wire choices this station makes. Zero is the standard
	// form: no information object address on a system element. A peer built on
	// go-iecp5 needs EncodeOptions.SystemIOA.
	Encode iec.EncodeOptions
	// Profile supplies defaults for the field widths. Zero means
	// profile.IEC104.
	Profile profile.Profile
	// QueueSize bounds the outbound priority queue. Zero uses 16384, which is
	// what a file transfer needs: a 2 MB file is ten thousand segments, and a
	// queue that drops them mid-transfer is a transfer that fails.
	QueueSize int
	// FeedSize bounds the point store change feed. Zero uses 256.
	FeedSize int
	// SendTimeout bounds one link write. Zero uses DefaultSendTimeout.
	SendTimeout time.Duration
	// LinkAddr is the 101 link address used for every outbound frame.
	LinkAddr uint16
	// Interrogation tunes the automatic interrogation answer.
	Interrogation InterrogationOptions
	// Command tunes the telecontrol state machine.
	Command CommandOptions
	// Clock fixes the clock synchronisation policy.
	Clock ClockOptions
	// OnASDU observes every successfully decoded inbound ASDU.
	OnASDU func(*iec.ASDU)
	// Files backs the file transfer types 120-127. Nil answers NO_DATA.
	Files FileProvider
}

// Stats are outstation counters, read without locking.
type Stats struct {
	Recv      uint64
	Sent      uint64
	Decode    uint64 // undecodable frames
	Send      uint64 // failed writes
	Unhandled uint64 // ASDUs the station does not answer
	OtherCA   uint64 // ASDUs for another common address
	Changes   uint64 // change events emitted
	Rejected  uint64 // requests answered with a negative confirmation
	Dropped   uint64 // frames dropped by the priority queue
}

// Outstation is a controlled station: it owns a point table, answers
// interrogation, executes telecontrol and emits change events.
type Outstation struct {
	link  link.Conn
	store *Store
	queue *Queue
	opts  OutstationOptions

	interrogation *interrogator
	commands      *Controller
	clock         *clockSync

	mu        sync.Mutex
	lastClock ClockResult
	eoInit    bool // M_EI_NA_1 sent for the current session

	recv      atomic.Uint64
	sent      atomic.Uint64
	decodeErr atomic.Uint64
	sendErr   atomic.Uint64
	unhandled atomic.Uint64
	otherCA   atomic.Uint64
	changes   atomic.Uint64
	rejected  atomic.Uint64

	cancel  context.CancelFunc
	done    chan struct{}
	once    sync.Once
	started bool

	fileMu     sync.Mutex
	uploadIOA  uint32
	uploadNOF  uint8
	uploadData []byte

	paramMu    sync.RWMutex
	parameters map[uint32]*iec.Parameter

	frozen *frozenCounters
}

// passiveLink is implemented by a link that can wait for the controlling
// station to start data transfer. IEC 60870-5-104 §5.5 makes STARTDT act the
// controlling station's job, and a conforming master ignores an act it did not
// ask for, so a controlled station must not send one (issue #84).
type passiveLink interface{ SetPassive() }

// NewOutstation wires a controlled station to a link. The point table starts
// empty: call Add on Store before Start. A link that can wait for STARTDT is
// told it is the controlled station here, so call NewOutstation before Start.
func NewOutstation(l link.Conn, o OutstationOptions) (*Outstation, error) {
	if l == nil {
		return nil, errors.New("station: outstation needs a link")
	}
	if pl, ok := l.(passiveLink); ok {
		pl.SetPassive()
	}
	if o.Profile == (profile.Profile{}) {
		o.Profile = profile.IEC104
	}
	if err := o.Profile.Validate(); err != nil {
		return nil, err
	}
	if o.Fields == (iec.FieldLengths{}) {
		o.Fields = o.Profile.Fields()
	} else {
		if err := o.Fields.Validate(); err != nil {
			return nil, err
		}
	}
	if o.SendTimeout <= 0 {
		o.SendTimeout = DefaultSendTimeout
	}
	store := NewStore(o.FeedSize)
	out := &Outstation{
		link:          l,
		store:         store,
		queue:         NewQueue(o.QueueSize),
		opts:          o,
		interrogation: &interrogator{},
		clock:         newClockSync(o.Clock),
		done:          make(chan struct{}),
		parameters:    make(map[uint32]*iec.Parameter),
		frozen:        newFrozenCounters(),
	}
	out.commands = NewController(o.Command, store.Get)
	return out, nil
}

// Store exposes the point table the device model writes to.
func (o *Outstation) Store() *Store { return o.store }

// Stats returns a snapshot of the counters.
func (o *Outstation) Stats() Stats {
	return Stats{
		Recv:      o.recv.Load(),
		Sent:      o.sent.Load(),
		Decode:    o.decodeErr.Load(),
		Send:      o.sendErr.Load(),
		Unhandled: o.unhandled.Load(),
		OtherCA:   o.otherCA.Load(),
		Changes:   o.changes.Load(),
		Rejected:  o.rejected.Load(),
		Dropped:   o.queue.Dropped(),
	}
}

// LastClock reports the outcome of the last clock synchronisation request.
func (o *Outstation) LastClock() ClockResult {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.lastClock
}

// InterrogationInProgress reports whether an answer is still being delivered.
func (o *Outstation) InterrogationInProgress() bool { return o.interrogation.inProgress() }

// Start brings the link up and runs the dispatcher until Close or ctx ends.
func (o *Outstation) Start(ctx context.Context) error {
	if err := o.link.Start(ctx); err != nil {
		return fmt.Errorf("station: outstation start: %w", err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	o.mu.Lock()
	o.started = true
	o.cancel = cancel
	o.mu.Unlock()
	go o.run(runCtx)
	return nil
}

// Run brings the link up and runs the dispatcher until ctx is cancelled. It
// blocks for the lifetime of ctx, draining events and applying changes.
func (o *Outstation) Run(ctx context.Context) error {
	o.mu.Lock()
	already := o.started
	o.mu.Unlock()
	if !already {
		if err := o.link.Start(ctx); err != nil {
			return fmt.Errorf("station: outstation start: %w", err)
		}
		runCtx, cancel := context.WithCancel(ctx)
		o.mu.Lock()
		o.started = true
		o.cancel = cancel
		o.mu.Unlock()
		o.run(runCtx)
		return ctx.Err()
	}
	select {
	case <-o.done:
	case <-ctx.Done():
		_ = o.Close()
	}
	return ctx.Err()
}

// Close stops the dispatcher and closes the link. It is idempotent.
func (o *Outstation) Close() error {
	o.once.Do(func() {
		o.mu.Lock()
		cancel := o.cancel
		o.mu.Unlock()
		if cancel == nil {
			return // Start never succeeded, so no dispatcher runs
		}
		cancel()
		<-o.done
	})
	return o.link.Close()
}

// Handle answers one inbound ASDU and returns the frames to send, in order. It
// is the whole station semantics without a link: the caller queues the frames
// and runs their Release hooks. A confirmed command is applied to the point
// table here and reaches the wire as an ordinary change event.
func (o *Outstation) Handle(a *iec.ASDU) []Frame {
	switch {
	case a.Type == iec.CICNA1:
		return o.answerInterrogation(a)
	case a.Type == iec.CCSNA1:
		return o.answerClockSync(a)
	case a.Type == iec.CRDNA1:
		return o.answerRead(a)
	case a.Type == iec.FSCNA1:
		return o.answerFileCall(a)
	case a.Type == iec.FFRNA1:
		return o.beginUpload(a)
	case a.Type == iec.FDRTA1:
		return o.appendUpload(a)
	case a.Type == iec.FAFNA1:
		return o.finishUpload(a)
	case a.Type == iec.CCINA1:
		return o.answerCounterInterrogation(a)
	case a.Type == iec.PMENA1 || a.Type == iec.PMENB1 || a.Type == iec.PMENC1:
		return o.answerParameter(a)
	case a.Type == iec.PACNA1:
		return o.answerParameterActivation(a)
	case a.Type.IsCommand():
		return o.answerCommand(a)
	default:
		o.unhandled.Add(1)
		return nil
	}
}

// answerInterrogation builds the interrogation answer and holds the guard until
// the termination frame leaves the queue.
func (o *Outstation) answerInterrogation(a *iec.ASDU) []Frame {
	qoi, err := interrogationQOI(a)
	if err != nil {
		return o.rejectInterrogation(a, qoi)
	}
	if !o.interrogation.begin() {
		return o.rejectInterrogation(a, qoi)
	}
	frames, err := BuildInterrogationAnswer(o.store.Snapshot(), qoi, o.opts.CA,
		o.opts.Fields, o.opts.Interrogation, o.interrogation.end)
	if err != nil {
		o.interrogation.end()
		return o.rejectInterrogation(a, qoi)
	}
	return frames
}

// rejectInterrogation answers an interrogation negatively, which is what an
// in-progress answer, an unknown qualifier or an encoding failure get.
func (o *Outstation) rejectInterrogation(a *iec.ASDU, qoi uint8) []Frame {
	o.rejected.Add(1)
	obj := iec.Object(&iec.Interrogation{IOA: 0, QOI: qoi})
	if len(a.Objects) == 1 {
		obj = a.Objects[0]
	}
	return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.CICNA1, obj, iec.COTActivationConfirm, true),
		Prio: PrioInterrogation}}
}

// answerClockSync applies the configured clock policy.
func (o *Outstation) answerClockSync(a *iec.ASDU) []Frame {
	obj, requested, err := clockSyncObject(a)
	if err != nil {
		o.unhandled.Add(1)
		return nil
	}
	res, err := o.clock.handle(requested)
	o.mu.Lock()
	o.lastClock = res
	o.mu.Unlock()
	return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.CCSNA1, obj, iec.COTActivationConfirm, err != nil),
		Prio: PrioClock}}
}

// answerRead returns the current value of one information object. An address
// the point table does not know is answered with COT 47, not ignored.
func (o *Outstation) answerRead(a *iec.ASDU) []Frame {
	if len(a.Objects) != 1 {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.CRDNA1, nil, iec.COTUnknownObjectAddress, true),
			Prio: PrioInterrogation}}
	}
	requested := a.Objects[0]
	if p, ok := o.parameter(requested.Addr()); ok {
		return []Frame{{ASDU: &iec.ASDU{Type: parameterType(p.Kind), Cause: iec.Cause{Reason: iec.COTRequest}, CA: o.opts.CA,
			Objects: []iec.Object{p}}, Prio: PrioInterrogation}}
	}
	p, ok := o.store.Get(requested.Addr())
	if !ok {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.CRDNA1, requested, iec.COTUnknownObjectAddress, true),
			Prio: PrioInterrogation}}
	}
	if p.Kind == KindCounter {
		// A frozen counter answers with the snapshot: the running value keeps
		// counting and would otherwise hide what the freeze captured.
		if f, frozen := o.frozen.get(p.IOA); frozen {
			p.Value = &f
		}
	}
	return []Frame{{ASDU: dataASDU([]Point{p}, p.Kind, o.opts.CA, iec.Cause{Reason: iec.COTRequest}, false),
		Prio: PrioInterrogation}}
}

// answerCommand runs the telecontrol state machine and applies a confirmed
// command to the point table.
func (o *Outstation) answerCommand(a *iec.ASDU) []Frame {
	frames, applied, _ := o.commands.Handle(a)
	if applied != nil {
		// A rejected command never reaches this branch, so the point is
		// untouched exactly when the confirmation is negative.
		_ = o.store.Set(*applied)
	}
	return frames
}

// run is the dispatcher: it reads link events, answers, and drains the queue.
func (o *Outstation) run(ctx context.Context) {
	defer close(o.done)
	o.enqueueInitialised()
	o.flush(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-o.link.Recv():
			if !ok {
				return
			}
			o.onEvent(ev)
			o.flush(ctx)
		case change, ok := <-o.store.Changes():
			if !ok {
				return
			}
			o.enqueueChange(change)
			o.flush(ctx)
		}
	}
}

// onEvent handles one link event.
func (o *Outstation) onEvent(ev link.Event) {
	switch ev.Kind {
	case link.EventData:
		o.onPDU(ev.PDU)
	case link.EventLinkUp, link.EventTransferStarted:
		o.enqueueInitialised()
	case link.EventLinkDown:
		o.mu.Lock()
		o.eoInit = false
		o.mu.Unlock()
	}
}

// onPDU decodes one application data unit and queues the answer.
func (o *Outstation) onPDU(pdu []byte) {
	a, err := iec.Decode(pdu, o.opts.Fields)
	if err != nil {
		o.decodeErr.Add(1)
		return
	}
	o.recv.Add(1)
	if o.opts.OnASDU != nil {
		o.opts.OnASDU(a)
	}
	if o.opts.CA != 0 && a.CA != o.opts.CA {
		o.otherCA.Add(1)
		return
	}
	for _, f := range o.Handle(a) {
		o.queue.Push(f)
	}
}

// enqueueInitialised sends M_EI_NA_1 once per session.
func (o *Outstation) enqueueInitialised() {
	o.mu.Lock()
	if o.eoInit {
		o.mu.Unlock()
		return
	}
	o.eoInit = true
	o.mu.Unlock()
	o.queue.Push(Frame{
		ASDU: &iec.ASDU{
			Type: iec.MEINA1,
			Cause: iec.Cause{
				Reason: iec.COTInitialized,
			},
			CA:      o.opts.CA,
			Objects: []iec.Object{&iec.EndOfInit{IOA: 0, Cause: 0}},
		},
		Prio: PrioEndOfInit,
	})
}

// enqueueChange turns one store change into a spontaneous data frame. The
// sequence bit marks a change-of-state block; the cause is spontaneous.
func (o *Outstation) enqueueChange(c Change) {
	o.changes.Add(1)
	tagged := o.opts.Interrogation.Timestamped
	value := c.Point.Value
	if tagged {
		value = stampValue(value, c.Point.TS)
	}
	a := &iec.ASDU{
		Type: c.Point.Kind.typeID(tagged),
		Cause: iec.Cause{
			Reason: iec.COTSpontaneous,
		},
		CA:      o.opts.CA,
		SQ:      true,
		Objects: []iec.Object{value.(iec.Object)},
	}
	o.queue.Push(Frame{ASDU: a, Prio: PrioChange})
}

// flush sends everything queued, most important first.
func (o *Outstation) flush(ctx context.Context) {
	// A link that is up but not yet transferring refuses I frames: a passive
	// 104 link waits for the master's STARTDT act. Hold the queue until the
	// transfer event instead of draining it into failed sends, which would
	// lose M_EI_NA_1 and any change that happened before the act.
	if o.link.State() != link.StateTransfer {
		return
	}
	for {
		f, ok := o.queue.Pop()
		if !ok {
			return
		}
		o.send(ctx, f)
	}
}

// send encodes and writes one frame, then runs its release hook.
func (o *Outstation) send(ctx context.Context, f Frame) {
	defer func() {
		if f.Release != nil {
			f.Release()
		}
	}()
	pdu, err := f.ASDU.EncodeWith(o.opts.Fields, o.opts.Encode)
	if err != nil {
		o.sendErr.Add(1)
		return
	}
	wctx, cancel := context.WithTimeout(ctx, o.opts.SendTimeout)
	defer cancel()
	if err := o.link.Send(wctx, pdu, o.sendOptions(f.Prio)); err != nil {
		o.sendErr.Add(1)
		return
	}
	o.sent.Add(1)
}

// sendOptions maps the priority to the 101 send class.
func (o *Outstation) sendOptions(p Priority) link.SendOptions {
	return link.SendOptions{Class: p.Class(), Addr: o.opts.LinkAddr}
}

// interrogationQOI extracts the qualifier of interrogation from a request.
func interrogationQOI(a *iec.ASDU) (uint8, error) {
	if len(a.Objects) != 1 {
		return 0, fmt.Errorf("%w: %d objects", ErrBadCommand, len(a.Objects))
	}
	obj, ok := a.Objects[0].(*iec.Interrogation)
	if !ok {
		return 0, fmt.Errorf("%w: %T", ErrBadCommand, a.Objects[0])
	}
	return obj.QOI, nil
}
