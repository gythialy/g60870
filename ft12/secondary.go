package ft12

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gythialy/go60870/link"
)

// Secondary is the responding station of an unbalanced FT1.2 link. It never
// initiates: it answers the primary's polls, acknowledges user data and holds
// two queues, class 1 (events, command responses) and class 2 (background
// data). ACD is set while class 1 is non-empty, DFC while the queues are full.
type Secondary struct {
	bus  *Bus
	opt  Options
	addr uint16

	mu     sync.Mutex // guards the queues and closed
	q1     [][]byte
	q2     [][]byte
	closed bool

	// Responder goroutine state.
	fcbKnown bool
	lastFCB  bool
	lastResp []byte

	events    chan link.Event
	stats     *link.Stats
	state     atomic.Uint32
	done      chan struct{} // closed by Close
	stopped   chan struct{} // closed when Close or the bus shuts down
	wg        sync.WaitGroup
	closeOnce sync.Once
}

// NewSecondary starts the responding side for addr and begins listening
// immediately, so a primary may reset the link as soon as it is created.
func NewSecondary(bus *Bus, addr uint16) (*Secondary, error) {
	if err := checkStationAddr(addr); err != nil {
		return nil, err
	}
	s := &Secondary{
		bus:     bus,
		opt:     bus.Options(),
		addr:    addr,
		events:  newEvents(),
		stats:   &link.Stats{},
		done:    make(chan struct{}),
		stopped: make(chan struct{}),
	}
	s.wg.Go(s.watch)
	s.wg.Go(s.run)
	return s, nil
}

// watch closes the aggregate stop channel when either this station or the bus
// shuts down.
func (s *Secondary) watch() {
	select {
	case <-s.done:
	case <-s.bus.Done():
	}
	close(s.stopped)
}

// Addr reports the station address.
func (s *Secondary) Addr() uint16 { return s.addr }

// Start reports success without transmitting: the responding side does not
// initiate, so its link becomes usable when the primary resets it.
func (s *Secondary) Start(context.Context) error {
	if s.isClosed() {
		return link.ErrClosed
	}
	return nil
}

// Send queues one PDU for the next poll. It does not block on the wire: the
// data leaves when the primary asks for the queue it was put in. Class 1 goes
// to the event queue, anything else to the class 2 queue. NoReply is ignored:
// a responding station never decides who has to confirm a frame.
func (s *Secondary) Send(ctx context.Context, pdu []byte, opts link.SendOptions) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if len(pdu) == 0 {
		return ErrEmptyVariableFrame
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return link.ErrClosed
	}
	if len(s.q1)+len(s.q2) >= s.opt.QueueDepth {
		return link.ErrBusy
	}
	cp := append([]byte(nil), pdu...)
	if opts.Class == link.Class1 {
		s.q1 = append(s.q1, cp)
	} else {
		s.q2 = append(s.q2, cp)
	}
	s.stats.QueueDepth.Store(int64(len(s.q1) + len(s.q2)))
	return nil
}

// Recv delivers the user data received from the primary.
func (s *Secondary) Recv() <-chan link.Event { return s.events }

// State reports the coarse link state.
func (s *Secondary) State() link.State { return stateOf(&s.state) }

// Stats exposes the counters. QueueDepth is the number of queued PDUs.
func (s *Secondary) Stats() *link.Stats { return s.stats }

// Close stops the responder and closes the bus.
func (s *Secondary) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		// Set before unlocking so a Send racing with Close sees the link as
		// closed instead of queueing a frame that can never leave.
		s.closed = true
		s.mu.Unlock()
		close(s.done)
	})
	s.wg.Wait()
	return s.bus.Close()
}

func (s *Secondary) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *Secondary) run() {
	defer close(s.events)
	for {
		select {
		case <-s.stopped:
			return
		case f, ok := <-s.bus.Recv():
			if !ok {
				return
			}
			s.handle(f)
		}
	}
}

// handle answers one frame from the primary.
func (s *Secondary) handle(f Frame) {
	if f.Kind == KindSingle {
		return // the primary never acknowledges; ignore a stray E5H
	}
	broadcast := uint16(f.Addr) == AddrBroadcast
	if f.Addr != frameAddr(s.addr) && !broadcast {
		return
	}
	if !f.Ctrl.Primary() {
		return // a responding frame on a responding station: ignore
	}
	s.stats.RecvFrames.Add(1)
	s.stats.Touch(time.Now())

	if s.duplicate(f) {
		// An unchanged FCB with FCV set means the primary missed the answer:
		// repeat it instead of processing the frame twice. A repeated
		// send/no-reply frame is simply dropped, because it was never
		// answered in the first place.
		if f.Ctrl.Func() == FuncSendConfirm {
			s.repeat()
		}
		return
	}

	switch f.Ctrl.Func() {
	case FuncSendConfirm, FuncSendNoReply:
		if len(f.ASDU) > 0 {
			s.deliver(f.ASDU)
		}
		if f.Ctrl.Func() == FuncSendConfirm && !broadcast {
			s.ack()
		}
	case FuncResetLink:
		s.reset()
		if !broadcast {
			s.ack()
		}
	case FuncResetUserProcess:
		s.ack()
	case FuncRequestStatus:
		s.status()
	case FuncRequestClass1:
		s.respond(link.Class1)
	case FuncRequestClass2:
		s.respond(link.Class2)
	default:
		s.nack()
	}
}

// duplicate reports whether f repeats the previous send frame. A repeat is
// recognised by an unchanged FCB while FCV is set, which means the primary did
// not receive the answer and wants it again.
func (s *Secondary) duplicate(f Frame) bool {
	fn := f.Ctrl.Func()
	if fn != FuncSendConfirm && fn != FuncSendNoReply {
		return false
	}
	if !f.Ctrl.FCV() {
		return false // FCB is not valid, so every frame is new
	}
	if s.fcbKnown && s.lastFCB == f.Ctrl.FCB() {
		return true
	}
	s.fcbKnown = true
	s.lastFCB = f.Ctrl.FCB()
	return false
}

// reset clears the queues and the frame count state, as a link reset demands.
func (s *Secondary) reset() {
	s.mu.Lock()
	s.q1, s.q2 = nil, nil
	s.mu.Unlock()
	s.stats.QueueDepth.Store(0)
	s.fcbKnown = false
	s.lastFCB = false
	s.state.Store(uint32(link.StateTransfer))
	s.publish(link.Event{Kind: link.EventLinkUp})
}

// respond answers a class 1 or class 2 poll with at most one frame. Class 1
// wins when both queues hold data. DFC reports the buffer state the frame
// arrived in, so the primary learns it should stop pushing user data.
func (s *Secondary) respond(class link.Class) {
	s.mu.Lock()
	dfc := len(s.q1)+len(s.q2) >= s.opt.QueueDepth
	if class == link.Class2 && len(s.q1) > 0 {
		class = link.Class1
	}
	var asdu []byte
	switch class {
	case link.Class1:
		if len(s.q1) > 0 {
			asdu = s.q1[0]
			s.q1 = s.q1[1:]
		}
	case link.Class2:
		if len(s.q2) > 0 {
			asdu = s.q2[0]
			s.q2 = s.q2[1:]
		}
	}
	acd := len(s.q1) > 0
	depth := len(s.q1) + len(s.q2)
	s.mu.Unlock()

	s.stats.QueueDepth.Store(int64(depth))
	if asdu == nil {
		s.noData(acd, dfc)
		return
	}
	s.emit(Frame{Kind: KindVariable, Ctrl: SecondaryCtrl(FuncData, acd, dfc), Addr: frameAddr(s.addr), ASDU: asdu})
}

// ack acknowledges a received frame without data.
func (s *Secondary) ack() {
	acd, dfc := s.flags()
	if !acd && !dfc {
		s.emitSingle() // E5H: short acknowledgement, nothing pending
		return
	}
	s.emit(Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncAck, acd, dfc), Addr: frameAddr(s.addr)})
}

// noData answers a poll that found nothing to send.
func (s *Secondary) noData(acd, dfc bool) {
	if !acd && !dfc {
		s.emitSingle()
		return
	}
	s.emit(Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncNoData, acd, dfc), Addr: frameAddr(s.addr)})
}

// status answers a link-status request.
func (s *Secondary) status() {
	acd, dfc := s.flags()
	s.emit(Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncStatus, acd, dfc), Addr: frameAddr(s.addr)})
}

// nack rejects a frame the station cannot serve.
func (s *Secondary) nack() {
	s.emit(Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncNack, false, false), Addr: frameAddr(s.addr)})
}

// repeat re-sends the previous response, as a repeated frame requires.
func (s *Secondary) repeat() {
	if len(s.lastResp) == 0 {
		s.ack()
		return
	}
	s.emitRaw(s.lastResp)
}

// flags reports the ACD and DFC bits for the next control field.
func (s *Secondary) flags() (acd, dfc bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.q1) > 0, len(s.q1)+len(s.q2) >= s.opt.QueueDepth
}

func (s *Secondary) emitSingle() { s.emitRaw([]byte{SingleOctet}) }

func (s *Secondary) emit(f Frame) {
	data, err := f.Encode()
	if err != nil {
		return
	}
	s.emitRaw(data)
}

// emitRaw writes pre-encoded octets and remembers them for a repeat.
func (s *Secondary) emitRaw(data []byte) {
	if err := s.bus.WriteRaw(data); err != nil {
		return
	}
	s.stats.SentFrames.Add(1)
	s.stats.Touch(time.Now())
	s.lastResp = data
}

func (s *Secondary) deliver(asdu []byte) {
	s.publish(link.Event{Kind: link.EventData, PDU: asdu})
}

func (s *Secondary) publish(ev link.Event) {
	select {
	case s.events <- ev:
	case <-s.stopped:
	}
}
