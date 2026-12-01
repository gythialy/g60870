package ft12

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gythialy/go60870/link"
)

// Balanced is a balanced-mode FT1.2 station. Both ends may initiate, each
// direction keeps its own frame count bit, and contention is resolved by the
// inter-frame gap: a station that has just transmitted yields the line for one
// gap (its own writes are spaced by the bus, and the run loop prefers received
// frames over starting a new exchange).
type Balanced struct {
	bus  *Bus
	opt  Options
	addr uint16 // our own link address: frames we accept
	peer uint16 // destination address of the frames we send

	// Station goroutine state.
	txFCB    bool // frame count bit of the frames we initiate
	rxKnown  bool // we have seen a frame in this direction
	rxFCB    bool
	lastResp []byte

	tx      chan *job
	cmds    chan func()
	events  chan link.Event
	stats   *link.Stats
	state   atomic.Uint32
	done    chan struct{} // closed by Close
	stopped chan struct{} // closed when Close or the bus shuts down

	wg        sync.WaitGroup
	closeOnce sync.Once
}

// NewBalanced starts a balanced station that answers on addr and addresses its
// own frames to peer, the only other station on the line. It listens
// immediately.
func NewBalanced(bus *Bus, addr, peer uint16) (*Balanced, error) {
	if err := checkStationAddr(addr); err != nil {
		return nil, err
	}
	if err := checkStationAddr(peer); err != nil {
		return nil, err
	}
	b := &Balanced{
		bus:     bus,
		opt:     bus.Options(),
		addr:    addr,
		peer:    peer,
		tx:      make(chan *job, 64),
		cmds:    make(chan func(), 16),
		events:  newEvents(),
		stats:   &link.Stats{},
		done:    make(chan struct{}),
		stopped: make(chan struct{}),
	}
	b.wg.Add(2)
	go b.watch()
	go b.run()
	return b, nil
}

// watch closes the aggregate stop channel when either this station or the bus
// shuts down.
func (b *Balanced) watch() {
	defer b.wg.Done()
	select {
	case <-b.done:
	case <-b.bus.Done():
	}
	close(b.stopped)
}

// Addr reports the station address.
func (b *Balanced) Addr() uint16 { return b.addr }

// Peer reports the address of the other station.
func (b *Balanced) Peer() uint16 { return b.peer }

// Start performs a link reset and waits for the peer's acknowledgement.
func (b *Balanced) Start(ctx context.Context) error {
	return b.call(ctx, func() error {
		if err := b.reset(); err != nil {
			return err
		}
		b.state.Store(uint32(link.StateTransfer))
		return nil
	})
}

// Send transmits one PDU and waits for the confirmation (or for the frame to
// reach the wire when NoReply is set).
func (b *Balanced) Send(ctx context.Context, pdu []byte, opts link.SendOptions) error {
	if len(pdu) == 0 {
		return ErrEmptyVariableFrame
	}
	if opts.Addr != 0 && opts.Addr != b.peer {
		return fmt.Errorf("%w: %d is not the peer of this link", ErrAddrOutOfRange, opts.Addr)
	}
	j := &job{pdu: append([]byte(nil), pdu...), noReply: opts.NoReply, done: make(chan error, 1)}
	select {
	case b.tx <- j:
		b.stats.QueueDepth.Add(1)
	case <-b.stopped:
		return link.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-j.done:
		b.stats.QueueDepth.Add(-1)
		return err
	case <-b.stopped:
		return link.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Recv delivers the user data received from the peer.
func (b *Balanced) Recv() <-chan link.Event { return b.events }

// State reports the coarse link state.
func (b *Balanced) State() link.State { return stateOf(&b.state) }

// Stats exposes the counters.
func (b *Balanced) Stats() *link.Stats { return b.stats }

// Close stops the station and closes the bus. It is idempotent.
func (b *Balanced) Close() error {
	b.closeOnce.Do(func() { close(b.done) })
	b.wg.Wait()
	return b.bus.Close()
}

func (b *Balanced) call(ctx context.Context, fn func() error) error {
	done := make(chan error, 1)
	select {
	case b.cmds <- func() { done <- fn() }:
	case <-b.stopped:
		return link.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-done:
		return err
	case <-b.stopped:
		return link.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *Balanced) run() {
	defer b.wg.Done()
	defer close(b.events)
	for {
		// Yield: a frame that is already on the line wins over a new exchange.
		select {
		case <-b.stopped:
			return
		case fn := <-b.cmds:
			fn()
			continue
		case f, ok := <-b.bus.Recv():
			if !ok {
				return
			}
			b.handleRequest(f)
			continue
		case j := <-b.tx:
			j.finish(b.transmit(j))
			continue
		default:
		}
		select {
		case <-b.stopped:
			return
		case fn := <-b.cmds:
			fn()
		case f, ok := <-b.bus.Recv():
			if !ok {
				return
			}
			b.handleRequest(f)
		case j := <-b.tx:
			j.finish(b.transmit(j))
		}
	}
}

// handleRequest answers a frame the peer initiated.
func (b *Balanced) handleRequest(f Frame) {
	if f.Kind == KindSingle || !f.Ctrl.Primary() {
		return // a stray acknowledgement, or an answer nobody is waiting for
	}
	if f.Addr != frameAddr(b.addr) {
		return
	}
	b.stats.RecvFrames.Add(1)
	b.stats.Touch(time.Now())

	switch f.Ctrl.Func() {
	case FuncSendConfirm:
		if b.duplicate(f) {
			b.repeat()
			return
		}
		if len(f.ASDU) > 0 {
			b.publish(f.ASDU)
		}
		b.emitSingle()
	case FuncSendNoReply:
		if b.duplicate(f) {
			return // nothing was answered last time, so nothing to repeat
		}
		if len(f.ASDU) > 0 {
			b.publish(f.ASDU)
		}
	case FuncResetLink:
		b.rxKnown = false
		b.rxFCB = false
		b.state.Store(uint32(link.StateTransfer))
		b.emitSingle()
	case FuncResetUserProcess:
		b.emitSingle()
	case FuncRequestStatus:
		b.emit(Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncStatus, false, false), Addr: frameAddr(b.addr)})
	default:
		b.emit(Frame{Kind: KindFixed, Ctrl: SecondaryCtrl(FuncNack, false, false), Addr: frameAddr(b.addr)})
	}
}

// duplicate applies the per-direction frame count check.
func (b *Balanced) duplicate(f Frame) bool {
	if !f.Ctrl.FCV() {
		return false
	}
	if b.rxKnown && b.rxFCB == f.Ctrl.FCB() {
		return true
	}
	b.rxKnown = true
	b.rxFCB = f.Ctrl.FCB()
	return false
}

// reset sends a link reset and waits for the acknowledgement.
func (b *Balanced) reset() error {
	f := Frame{Kind: KindFixed, Ctrl: PrimaryCtrl(FuncResetLink, false, false), Addr: frameAddr(b.peer)}
	for attempt := 1; attempt <= b.opt.MaxRetries; attempt++ {
		if attempt > 1 {
			b.stats.Retransmits.Add(1)
		}
		if err := b.write(f); err != nil {
			return err
		}
		acked, got := b.await()
		if !got {
			b.stats.Timeouts.Add(1)
			continue
		}
		if acked {
			return nil
		}
	}
	return link.ErrTimeout
}

// transmit sends one queued PDU, retrying with unchanged FCB.
func (b *Balanced) transmit(j *job) error {
	if j.noReply {
		f := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendNoReply, false, false), Addr: frameAddr(b.peer), ASDU: j.pdu}
		return b.write(f)
	}
	b.txFCB = !b.txFCB
	f := Frame{Kind: KindVariable, Ctrl: PrimaryCtrl(FuncSendConfirm, b.txFCB, true), Addr: frameAddr(b.peer), ASDU: j.pdu}
	lastErr := link.ErrTimeout
	for attempt := 1; attempt <= b.opt.MaxRetries; attempt++ {
		if attempt > 1 {
			b.stats.Retransmits.Add(1)
		}
		if err := b.write(f); err != nil {
			return err
		}
		acked, got := b.await()
		if !got {
			b.stats.Timeouts.Add(1)
			lastErr = link.ErrTimeout
			continue
		}
		if acked {
			return nil
		}
		lastErr = link.ErrBusy
		break
	}
	return lastErr
}

// await waits for the answer to our own frame while still serving the peer's
// frames, so neither side can block the other.
func (b *Balanced) await() (acked, got bool) {
	t := time.NewTimer(b.opt.Timeout)
	defer t.Stop()
	for {
		select {
		case <-b.done:
			return false, false
		case f, ok := <-b.bus.Recv():
			if !ok {
				return false, false
			}
			if f.Ctrl.Primary() {
				b.handleRequest(f)
				continue
			}
			b.stats.RecvFrames.Add(1)
			switch f.Ctrl.Func() {
			case FuncAck, FuncNoData, FuncStatus:
				return true, true
			case FuncData:
				if len(f.ASDU) > 0 {
					b.publish(f.ASDU)
				}
				return true, true
			default:
				return false, true // nack
			}
		case <-t.C:
			return false, false
		}
	}
}

func (b *Balanced) write(f Frame) error {
	if err := b.bus.WriteFrame(f); err != nil {
		return err
	}
	b.stats.SentFrames.Add(1)
	b.stats.Touch(time.Now())
	return nil
}

func (b *Balanced) emitSingle() { b.emitRaw([]byte{SingleOctet}) }

func (b *Balanced) emit(f Frame) {
	data, err := f.Encode()
	if err != nil {
		return
	}
	b.emitRaw(data)
}

func (b *Balanced) emitRaw(data []byte) {
	if err := b.bus.WriteRaw(data); err != nil {
		return
	}
	b.stats.SentFrames.Add(1)
	b.stats.Touch(time.Now())
	b.lastResp = data
}

func (b *Balanced) repeat() {
	if len(b.lastResp) == 0 {
		b.emitSingle()
		return
	}
	b.emitRaw(b.lastResp)
}

func (b *Balanced) publish(asdu []byte) {
	select {
	case b.events <- link.Event{Kind: link.EventData, PDU: asdu}:
	case <-b.stopped:
	}
}

var (
	_ link.Conn = (*Balanced)(nil)
	_ link.Conn = (*Primary)(nil)
	_ link.Conn = (*AddrLink)(nil)
)
