package station

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/gythialy/g60870/iec"
	"github.com/gythialy/g60870/link"
	"github.com/gythialy/g60870/profile"
)

// Initialisation step names carried by InitError.
const (
	// StepStartDT is the IEC 104 STARTDT handshake.
	StepStartDT = "startdt"
	// StepLinkReset is the IEC 101 link reset.
	StepLinkReset = "link reset"
	// StepInterrogation is the station interrogation.
	StepInterrogation = "interrogation"
	// StepClockSync is the clock synchronisation.
	StepClockSync = "clock sync"
)

// Master errors.
var (
	// ErrInitTimeout reports a step that ran out of time.
	ErrInitTimeout = errors.New("station: initialisation timeout")
	// ErrRefused reports a negative activation confirmation.
	ErrRefused = errors.New("station: request refused")
	// ErrNotStarted reports a send before Start established the link.
	ErrNotStarted = errors.New("station: master not started")
	// ErrNilASDU reports Send or Exchange called without an ASDU.
	ErrNilASDU = errors.New("station: nil ASDU")
	// ErrFieldMismatch reports an ASDU the master cannot encode with its
	// configured field lengths.
	ErrFieldMismatch = errors.New("station: ASDU field lengths do not match master")
	// ErrNoAnswer reports an exchange that completed without an answer.
	ErrNoAnswer = errors.New("station: exchange completed without an answer")
	// ErrReadTerminated reports ACT_TERM in answer to a read request.
	ErrReadTerminated = errors.New("station: read terminated without data")
	// ErrUnknownObject reports COT 47: the peer does not know the address.
	ErrUnknownObject = errors.New("station: unknown information object address")
	// ErrBadQCC reports a counter interrogation qualifier with reserved bits set.
	ErrBadQCC = errors.New("station: qualifier of counter interrogation out of range")
	// ErrNotParameter reports an answer that is not a P_ME_* object.
	ErrNotParameter = errors.New("station: answer is not a parameter")
)

// InitError names the initialisation step that failed.
type InitError struct {
	Step string
	Err  error
}

// Error renders the failing step.
func (e *InitError) Error() string {
	return fmt.Sprintf("station: initialisation step %q: %v", e.Step, e.Err)
}

// Unwrap exposes the step error for errors.Is.
func (e *InitError) Unwrap() error { return e.Err }

// Protocol selects the initialisation sequence.
type Protocol uint8

// Protocols.
const (
	// Proto104 starts with STARTDT and finishes with a clock synchronisation.
	Proto104 Protocol = iota
	// Proto101 starts with a link reset and stops after the interrogation.
	Proto101
)

// InitStep names one step of Master.Start's initialisation sequence. It is a
// string so the existing Step* constants can be used directly and InitError.Step
// stays comparable.
type InitStep string

// MasterOptions configures a controlling station.
type MasterOptions struct {
	// CA is the common address of the controlled station.
	CA uint16
	// Fields fixes the ASDU header widths. Zero resolves from Profile.
	Fields iec.FieldLengths
	// Encode picks the wire choices this master makes. Zero is the standard
	// form: no information object address on a system element. A peer built on
	// go-iecp5 needs EncodeOptions.SystemIOA.
	Encode iec.EncodeOptions
	// Profile supplies defaults for the field widths and timers. Zero means
	// profile.IEC104.
	Profile profile.Profile
	// Protocol selects the initialisation sequence.
	Protocol Protocol
	// InitSteps overrides the initialisation sequence. Zero uses the
	// protocol's default sequence.
	InitSteps []InitStep
	// Timeout bounds each exchanged request. Zero uses DefaultMasterTimeout.
	Timeout time.Duration
	// QOI is the interrogation qualifier used during initialisation.
	QOI uint8
	// SkipClockSync omits the clock synchronisation step of a 104 start.
	SkipClockSync bool
	// OnASDU observes every successfully decoded inbound ASDU.
	OnASDU func(*iec.ASDU)
}

// DefaultMasterTimeout bounds one request when MasterOptions.Timeout is zero.
const DefaultMasterTimeout = 10 * time.Second

func (o MasterOptions) timeout() time.Duration {
	if o.Timeout <= 0 {
		return DefaultMasterTimeout
	}
	return o.Timeout
}

// Master is a controlling station: a thin coordinator over a link. It owns one
// dispatcher goroutine so the initialisation handshake and the request helpers
// can share the single consumer of Recv.
type Master struct {
	l    link.Conn
	opts MasterOptions

	mu      sync.Mutex
	waiters []*waiter
	started bool

	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

// waiter is one outstanding request waiting for a matching answer.
type waiter struct {
	typ     iec.TypeID
	ioa     uint32
	any     bool
	collect bool
	seen    int // answers matched, tracked even when they are not kept
	filter  func(*iec.ASDU) bool
	match   func(*iec.ASDU) (bool, error)
	once    sync.Once
	ch      chan error
	got     *iec.ASDU
	all     []*iec.ASDU
}

// NewMaster returns a coordinator for l.
func NewMaster(l link.Conn, o MasterOptions) (*Master, error) {
	if l == nil {
		return nil, errors.New("station: master needs a link")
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
	if o.QOI == 0 {
		o.QOI = QOIStation
	}
	return &Master{l: l, opts: o, done: make(chan struct{})}, nil
}

// Start runs the initialisation sequence: STARTDT, interrogation and clock sync
// for 104; link reset and interrogation for 101. The failing step is named.
func (m *Master) Start(ctx context.Context) error {
	m.begin(ctx)
	steps := m.opts.InitSteps
	if len(steps) == 0 {
		if m.opts.Protocol == Proto101 {
			steps = []InitStep{StepLinkReset, StepInterrogation}
		} else {
			steps = []InitStep{StepStartDT, StepInterrogation}
			if !m.opts.SkipClockSync {
				steps = append(steps, StepClockSync)
			}
		}
	}
	for _, step := range steps {
		stepCtx := ctx
		var cancel context.CancelFunc
		if m.opts.Timeout > 0 {
			stepCtx, cancel = context.WithTimeout(ctx, m.opts.Timeout)
		}
		var err error
		switch InitStep(step) {
		case StepStartDT, StepLinkReset:
			err = m.l.Start(stepCtx)
		case StepInterrogation:
			err = m.Interrogate(stepCtx, m.opts.QOI)
		case StepClockSync:
			err = m.ClockSync(stepCtx, time.Now())
		default:
			// Unknown step: skip, so callers can compose custom markers.
		}
		if cancel != nil {
			cancel()
		}
		if err != nil {
			return &InitError{Step: string(step), Err: err}
		}
	}
	return nil
}

// Send transmits one ASDU as class 1 data without waiting for an answer. It is
// the fire-and-forget path for user-defined types, manual frames and reverse
// monitoring data.
func (m *Master) Send(ctx context.Context, a *iec.ASDU) error {
	if err := m.ready(a); err != nil {
		return err
	}
	return m.request(ctx, a)
}

// Exchange transmits one ASDU and waits for the first inbound ASDU for which
// match reports true. The returned ASDU is the matched answer, not a copy of
// the request. A nil match is rejected: an exchange with no predicate would
// accept any inbound frame.
func (m *Master) Exchange(ctx context.Context, a *iec.ASDU, match func(*iec.ASDU) bool) (*iec.ASDU, error) {
	if err := m.ready(a); err != nil {
		return nil, err
	}
	if match == nil {
		return nil, fmt.Errorf("%w: nil match function", ErrBadCommand)
	}
	w := m.expectAny(func(x *iec.ASDU) (bool, error) {
		return match(x), nil
	})
	defer m.forget(w)
	if err := m.request(ctx, a); err != nil {
		return nil, err
	}
	if err := w.wait(ctx, m.opts.timeout()); err != nil {
		return nil, err
	}
	if w.got == nil {
		return nil, ErrNoAnswer
	}
	return w.got, nil
}

// Read sends C_RD_NA_1 for one information object and returns the answer that
// carries it. ACT_TERM and COT 47 are reported as named errors.
func (m *Master) Read(ctx context.Context, ioa uint32) (*iec.ASDU, error) {
	req := &iec.ASDU{
		Type:    iec.CRDNA1,
		Cause:   iec.Cause{Reason: iec.COTRequest},
		CA:      m.opts.CA,
		Objects: []iec.Object{&iec.Read{IOA: ioa}},
	}
	got, err := m.Exchange(ctx, req, func(a *iec.ASDU) bool {
		if a.Cause.Reason == iec.COTActivationTerminated || isRefusal(a.Cause.Reason) {
			return true
		}
		for _, o := range a.Objects {
			if o.Addr() == ioa {
				return true
			}
		}
		return false
	})
	if err != nil {
		return nil, err
	}
	switch got.Cause.Reason {
	case iec.COTActivationTerminated:
		return nil, ErrReadTerminated
	case iec.COTUnknownObjectAddress:
		return nil, fmt.Errorf("%w: IOA %d", ErrUnknownObject, ioa)
	}
	if isRefusal(got.Cause.Reason) {
		return nil, refusalErr(got)
	}
	return got, nil
}

// CounterInterrogate sends C_CI_NA_1 and collects the counter answers until
// ACT_TERM. The QCC is sent unchanged, so a freeze or a reset qualifier reaches
// the far side as written; those two requests are confirmed on their own and
// the call then returns at the confirmation, while a read also waits for the
// termination frame. The returned ASDUs are in arrival order, including the
// activation confirmation and, for a read, the termination frame.
func (m *Master) CounterInterrogate(ctx context.Context, qcc uint8) ([]*iec.ASDU, error) {
	if rqt := CounterRequest(qcc); rqt > qccMaxRqt {
		return nil, fmt.Errorf("%w: RQT %d", ErrBadQCC, rqt)
	}
	freeze := CounterFreezeQualifier(qcc) != CounterRead
	req := &iec.ASDU{
		Type:    iec.CCINA1,
		Cause:   iec.Cause{Reason: iec.COTActivation},
		CA:      m.opts.CA,
		Objects: []iec.Object{&iec.CounterInterrogation{IOA: 0, QCC: qcc}},
	}
	if err := m.ready(req); err != nil {
		return nil, err
	}
	w := m.expectAll(isCounterAnswer, func(a *iec.ASDU) (bool, error) {
		if !isCounterAnswer(a) {
			return false, nil
		}
		switch {
		case a.Cause.Reason == iec.COTActivationTerminated:
			return true, nil
		case isRefusal(a.Cause.Reason):
			return true, refusalErr(a)
		case a.Cause.Reason == iec.COTActivationConfirm && a.Cause.PN:
			return true, refusalErr(a)
		case a.Cause.Reason == iec.COTActivationConfirm:
			// A freeze or a reset is confirmed and nothing follows it; waiting
			// for a termination frame there would only burn the timeout.
			return freeze, nil
		}
		return false, nil
	})
	defer m.forget(w)
	if err := m.request(ctx, req); err != nil {
		return nil, err
	}
	if err := w.wait(ctx, m.opts.timeout()); err != nil {
		return nil, err
	}
	if len(w.all) == 0 {
		return nil, ErrNoAnswer
	}
	return w.all, nil
}

// isCounterAnswer reports whether a belongs to the counter interrogation that is
// in flight: the C_CI confirmation, termination or refusal, or an M_IT_* whose
// cause is one of the request-counter ones. A spontaneous counter is a separate
// event — a freeze and reset emits one while the answer is still coming — and
// collecting it would put a running value next to the frozen one (issue #93).
func isCounterAnswer(a *iec.ASDU) bool {
	switch a.Type {
	case iec.CCINA1, iec.MITNA1, iec.MITTA1, iec.MITTBB1:
	default:
		return false
	}
	switch {
	case a.Cause.Reason == iec.COTActivationConfirm, a.Cause.Reason == iec.COTActivationTerminated:
		return true
	case a.Cause.Reason >= iec.COTRequestCounter && a.Cause.Reason <= iec.COTRequestCounter+15:
		return true
	case isRefusal(a.Cause.Reason):
		return true
	}
	return false
}

// SetParameter writes one parameter set-point (P_ME_NA_1, P_ME_NB_1 or
// P_ME_NC_1) and waits for its activation confirmation.
func (m *Master) SetParameter(ctx context.Context, ioa uint32, v iec.ParameterValue) error {
	typ, err := v.Type()
	if err != nil {
		return err
	}
	obj, err := v.Object(ioa)
	if err != nil {
		return err
	}
	req := &iec.ASDU{Type: typ, Cause: iec.Cause{Reason: iec.COTActivation}, CA: m.opts.CA, Objects: []iec.Object{obj}}
	return m.activation(ctx, req)
}

// activation sends req and reports a refusal as ErrRefused. A station that does
// not know the request answers with an error cause instead of a confirmation, so
// the wait also ends there; watching COT 7 alone would spend the whole timeout
// on an answer that already arrived.
func (m *Master) activation(ctx context.Context, req *iec.ASDU) error {
	got, err := m.Exchange(ctx, req, activationEnd)
	if err != nil {
		return err
	}
	if isRefusal(got.Cause.Reason) || got.Cause.PN {
		return refusalErr(got)
	}
	return nil
}

// ReadParameter reads one parameter object through C_RD_NA_1. A non-parameter
// answer is rejected by name.
func (m *Master) ReadParameter(ctx context.Context, ioa uint32) (*iec.ASDU, error) {
	got, err := m.Read(ctx, ioa)
	if err != nil {
		return nil, err
	}
	if got.Type.Category() != iec.CatParameter {
		return nil, fmt.Errorf("%w: %s", ErrNotParameter, got.Type)
	}
	return got, nil
}

// ActivateParameter sends P_AC_NA_1 to persist or activate a parameter set.
func (m *Master) ActivateParameter(ctx context.Context, ioa uint32, qpa uint8) error {
	req := &iec.ASDU{Type: iec.PACNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: m.opts.CA,
		Objects: []iec.Object{&iec.ParameterActivation{IOA: ioa, QPA: qpa}}}
	return m.activation(ctx, req)
}

// ready validates a caller-supplied ASDU and the master state before a send.
func (m *Master) ready(a *iec.ASDU) error {
	if a == nil {
		return ErrNilASDU
	}
	m.mu.Lock()
	started := m.started
	m.mu.Unlock()
	if !started {
		return ErrNotStarted
	}
	if err := fieldsFit(a, m.opts.Fields); err != nil {
		return err
	}
	if _, err := a.EncodeWith(m.opts.Fields, m.opts.Encode); err != nil {
		return fmt.Errorf("%w: %v", ErrFieldMismatch, err)
	}
	return nil
}

// fieldsFit rejects an ASDU whose common address or object address does not fit
// the configured header widths. The encoder narrows silently by design, so this
// check is the master's guard against a frame the peer would misread.
func fieldsFit(a *iec.ASDU, fl iec.FieldLengths) error {
	if fl.CA < 2 && a.CA > 0xFF {
		return fmt.Errorf("%w: CA %d does not fit %d octet(s)", ErrFieldMismatch, a.CA, fl.CA)
	}
	maxIOA := uint32(1)<<(8*fl.IOA) - 1
	for _, o := range a.Objects {
		if o.Addr() > maxIOA {
			return fmt.Errorf("%w: IOA %d does not fit %d octet(s)", ErrFieldMismatch, o.Addr(), fl.IOA)
		}
	}
	return nil
}

// Close stops the dispatcher and closes the link. It is idempotent.
func (m *Master) Close() error {
	m.once.Do(func() {
		m.mu.Lock()
		cancel := m.cancel
		m.mu.Unlock()
		if cancel == nil {
			return // never started
		}
		cancel()
		<-m.done
	})
	return m.l.Close()
}

// Interrogate sends C_IC_NA_1 and waits for the activation termination.
func (m *Master) Interrogate(ctx context.Context, qoi uint8) error {
	w := m.expect(iec.CICNA1, 0, interrogationAnswer)
	defer m.forget(w)
	a := &iec.ASDU{
		Type:    iec.CICNA1,
		Cause:   iec.Cause{Reason: iec.COTActivation},
		CA:      m.opts.CA,
		Objects: []iec.Object{&iec.Interrogation{IOA: 0, QOI: qoi}},
	}
	if err := m.request(ctx, a); err != nil {
		return err
	}
	return w.wait(ctx, m.opts.timeout())
}

// ClockSync sends C_CS_NA_1 with t and waits for the confirmation.
func (m *Master) ClockSync(ctx context.Context, t time.Time) error {
	w := m.expect(iec.CCSNA1, 0, activationAnswer)
	defer m.forget(w)
	a := &iec.ASDU{
		Type:    iec.CCSNA1,
		Cause:   iec.Cause{Reason: iec.COTActivation},
		CA:      m.opts.CA,
		Objects: []iec.Object{&iec.ClockSync{IOA: 0, T: iec.CP56From(t)}},
	}
	return m.exchange(ctx, a, w)
}

// Select sends a select request and waits for the confirmation. The select
// qualifier is set on the wire whatever the caller passed in.
func (m *Master) Select(ctx context.Context, obj iec.Object) error {
	return m.command(ctx, obj, true)
}

// Execute sends an execute request and waits for the confirmations.
func (m *Master) Execute(ctx context.Context, obj iec.Object) error {
	return m.command(ctx, obj, false)
}

// command sends one control ASDU with the wanted select qualifier.
func (m *Master) command(ctx context.Context, obj iec.Object, sel bool) error {
	typ, err := commandType(obj)
	if err != nil {
		return err
	}
	w := m.expect(typ, obj.Addr(), activationAnswer)
	defer m.forget(w)
	a := &iec.ASDU{
		Type:    typ,
		Cause:   iec.Cause{Reason: iec.COTActivation},
		CA:      m.opts.CA,
		Objects: []iec.Object{withSelect(obj, sel)},
	}
	return m.exchange(ctx, a, w)
}

// exchange sends one request and waits for its answer.
func (m *Master) exchange(ctx context.Context, a *iec.ASDU, w *waiter) error {
	if err := m.request(ctx, a); err != nil {
		return err
	}
	return w.wait(ctx, m.opts.timeout())
}

// request encodes and sends one ASDU as class 1 data.
func (m *Master) request(ctx context.Context, a *iec.ASDU) error {
	pdu, err := a.EncodeWith(m.opts.Fields, m.opts.Encode)
	if err != nil {
		return err
	}
	return m.l.Send(ctx, pdu, link.SendOptions{Class: link.Class1})
}

// begin starts the dispatcher exactly once.
func (m *Master) begin(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.started {
		return
	}
	m.started = true
	runCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	go m.run(runCtx)
}

// run is the single consumer of Recv.
func (m *Master) run(ctx context.Context) {
	defer close(m.done)
	for {
		select {
		case <-ctx.Done():
			m.failAll(ctx.Err())
			return
		case ev, ok := <-m.l.Recv():
			if !ok {
				m.failAll(link.ErrClosed)
				return
			}
			m.onEvent(ev)
		}
	}
}

// onEvent decodes one link event and hands ASDUs to the observers.
func (m *Master) onEvent(ev link.Event) {
	switch ev.Kind {
	case link.EventData:
		a, err := iec.Decode(ev.PDU, m.opts.Fields)
		if err != nil {
			return
		}
		if m.opts.OnASDU != nil {
			m.opts.OnASDU(a)
		}
		m.deliver(a)
	case link.EventLinkDown:
		err := ev.Err
		if err == nil {
			err = link.ErrClosed
		}
		m.failAll(err)
	case link.EventTransferStopped:
		m.failAll(link.ErrStopped)
	}
}

// expect registers a waiter for the next matching ASDU.
func (m *Master) expect(typ iec.TypeID, ioa uint32, match func(*iec.ASDU) (bool, error)) *waiter {
	w := &waiter{typ: typ, ioa: ioa, match: match, ch: make(chan error, 1)}
	m.mu.Lock()
	m.waiters = append(m.waiters, w)
	m.mu.Unlock()
	return w
}

// expectAny registers a waiter that is offered every inbound ASDU. The match
// function decides completion; the type and IOA filters are skipped.
func (m *Master) expectAny(match func(*iec.ASDU) (bool, error)) *waiter {
	w := &waiter{any: true, match: match, ch: make(chan error, 1)}
	m.mu.Lock()
	m.waiters = append(m.waiters, w)
	m.mu.Unlock()
	return w
}

// expectAll registers a waiter that collects every matching ASDU until the
// match function reports completion.
func (m *Master) expectAll(filter func(*iec.ASDU) bool, match func(*iec.ASDU) (bool, error)) *waiter {
	w := &waiter{any: true, collect: true, filter: filter, match: match, ch: make(chan error, 1)}
	m.mu.Lock()
	m.waiters = append(m.waiters, w)
	m.mu.Unlock()
	return w
}

// expectStream registers a waiter that hands every matching ASDU to the match
// function and keeps none of them, which is what a multi-frame answer has to do
// when its frames carry the payload.
func (m *Master) expectStream(filter func(*iec.ASDU) bool, match func(*iec.ASDU) (bool, error)) *waiter {
	w := &waiter{any: true, filter: filter, match: match, ch: make(chan error, 1)}
	m.mu.Lock()
	m.waiters = append(m.waiters, w)
	m.mu.Unlock()
	return w
}

// forget unregisters a waiter that is no longer interesting.
func (m *Master) forget(w *waiter) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.waiters[:0]
	for _, cur := range m.waiters {
		if cur != w {
			out = append(out, cur)
		}
	}
	m.waiters = out
}

// deliver matches one inbound ASDU against the waiters.
func (m *Master) deliver(a *iec.ASDU) {
	type hit struct {
		w   *waiter
		err error
	}
	var hits []hit
	m.mu.Lock()
	out := m.waiters[:0]
	for _, w := range m.waiters {
		if w.matches(a) {
			w.seen++
			if w.collect {
				w.all = append(w.all, a)
			}
			done, err := w.match(a)
			if done {
				w.got = a
				hits = append(hits, hit{w: w, err: err})
				continue
			}
		}
		out = append(out, w)
	}
	m.waiters = out
	m.mu.Unlock()
	for _, h := range hits {
		h.w.finish(h.err)
	}
}

// failAll completes every waiter with err.
func (m *Master) failAll(err error) {
	m.mu.Lock()
	waiters := m.waiters
	m.waiters = nil
	m.mu.Unlock()
	for _, w := range waiters {
		w.finish(err)
	}
}

// matches reports whether the ASDU belongs to this waiter.
func (w *waiter) matches(a *iec.ASDU) bool {
	if w.filter != nil && !w.filter(a) {
		return false
	}
	if w.any {
		return true
	}
	if a.Type != w.typ {
		return false
	}
	if w.ioa == 0 {
		return true
	}
	for _, o := range a.Objects {
		if o.Addr() == w.ioa {
			return true
		}
	}
	return false
}

// finish completes the waiter exactly once.
func (w *waiter) finish(err error) {
	w.once.Do(func() { w.ch <- err })
}

// wait blocks until the waiter completes or the deadline passes.
func (w *waiter) wait(ctx context.Context, d time.Duration) error {
	if d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	select {
	case err := <-w.ch:
		return err
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ErrInitTimeout
		}
		return ctx.Err()
	}
}

// isRefusal reports the causes a station answers with when it will not perform
// the request at all: 44-47 name the part it did not understand.
func isRefusal(c iec.COT) bool {
	switch c {
	case iec.COTUnknownType, iec.COTUnknownCause, iec.COTUnknownCommonAddress, iec.COTUnknownObjectAddress:
		return true
	}
	return false
}

// refusalErr wraps ErrRefused around a refusal answer and names the cause.
func refusalErr(a *iec.ASDU) error {
	return fmt.Errorf("%w: cause %s", ErrRefused, a.Cause)
}

// activationEnd reports whether a ends an activation wait: a confirmation, a
// termination, or one of the refusal causes.
func activationEnd(a *iec.ASDU) bool {
	return a.Cause.Reason == iec.COTActivationConfirm ||
		a.Cause.Reason == iec.COTActivationTerminated ||
		isRefusal(a.Cause.Reason)
}

// interrogationAnswer treats ACTTERM as completion and a negative confirmation
// as refusal.
func interrogationAnswer(a *iec.ASDU) (bool, error) {
	switch {
	case a.Cause.Reason == iec.COTActivationTerminated:
		return true, nil
	case isRefusal(a.Cause.Reason), a.Cause.Reason == iec.COTActivationConfirm && a.Cause.PN:
		return true, refusalErr(a)
	}
	return false, nil
}

// activationAnswer treats any activation confirmation, termination or refusal
// as completion.
func activationAnswer(a *iec.ASDU) (bool, error) {
	if !activationEnd(a) {
		return false, nil
	}
	if isRefusal(a.Cause.Reason) || a.Cause.PN {
		return true, refusalErr(a)
	}
	return true, nil
}

// commandType reports the control type matching an information element.
func commandType(obj iec.Object) (iec.TypeID, error) {
	switch x := obj.(type) {
	case *iec.SingleCommand:
		return iec.CSCNA1, nil
	case *iec.DoubleCommand:
		return iec.CDCNA1, nil
	case *iec.RegulatingStep:
		return iec.CRCNA1, nil
	case *iec.Setpoint:
		return setpointType(x.Kind)
	case *iec.BitstringCommand:
		return iec.CBONA1, nil
	default:
		return 0, fmt.Errorf("%w: %T", ErrBadCommand, obj)
	}
}

// setpointType maps a setpoint encoding to its command type.
func setpointType(k iec.ValueKind) (iec.TypeID, error) {
	switch k {
	case iec.KindNormalized:
		return iec.CSENA1, nil
	case iec.KindScaled:
		return iec.CSENB1, nil
	case iec.KindFloat:
		return iec.CSENC1, nil
	default:
		return 0, fmt.Errorf("%w: setpoint kind %d", ErrBadCommand, k)
	}
}

// withSelect returns a copy of the command with the select qualifier applied.
// C_BO_NA_1 carries no qualifier octet, so a bitstring command stays a direct
// execute whatever the caller asks for.
func withSelect(obj iec.Object, sel bool) iec.Object {
	switch x := obj.(type) {
	case *iec.SingleCommand:
		c := *x
		c.Qual.Select = sel
		return &c
	case *iec.DoubleCommand:
		c := *x
		c.Qual.Select = sel
		return &c
	case *iec.RegulatingStep:
		c := *x
		c.Qual.Select = sel
		return &c
	case *iec.Setpoint:
		c := *x
		c.Qual.Select = sel
		return &c
	default:
		return obj
	}
}
