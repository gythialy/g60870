package ft12

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gythialy/g60870/link"
)

// maxBackoff caps the delay between probes of a station that does not answer.
const maxBackoff = 60 * time.Second

// job is one outbound protocol data unit waiting for its turn on the bus.
type job struct {
	pdu     []byte
	noReply bool
	done    chan error
}

func (j *job) finish(err error) {
	select {
	case j.done <- err:
	default:
	}
}

// Primary is the initiating station of an unbalanced FT1.2 link. It owns the
// polling scheduler for every address on its bus: the constructor's address is
// reachable through Primary itself, other addresses through Link or through
// Bus.Addr. Every link satisfies link.Conn, and one goroutine owns all protocol
// state, so the structures below need no lock beyond the address table.
type Primary struct {
	bus *Bus
	opt Options

	mu     sync.Mutex // guards links and byAddr only
	links  []*AddrLink
	byAddr map[uint16]*AddrLink
	rr     int // round-robin cursor, scheduler goroutine only

	defaultLink *AddrLink

	cmds      chan func()
	done      chan struct{} // closed by Close
	stopped   chan struct{} // closed when Close or the bus shuts down
	wg        sync.WaitGroup
	closeOnce sync.Once
}

// AddrLink is the link.Conn view of one station address on a primary's bus.
// All AddrLink values of one Primary share its scheduler goroutine, which is
// what makes the polling fair across addresses.
type AddrLink struct {
	p    *Primary
	addr uint16

	jobs    chan *job
	events  chan link.Event
	stats   *link.Stats
	state   atomic.Uint32
	closed  atomic.Bool
	enabled atomic.Bool // set once the link is started or used

	// Everything below belongs to the scheduler goroutine.
	fcb      bool
	up       bool
	degraded bool
	dfc      bool
	failures int
	backoff  time.Duration
	retryAt  time.Time
	removed  bool
}

// NewPrimary starts the initiating side of an unbalanced link for addr.
func NewPrimary(bus *Bus, addr uint16) (*Primary, error) {
	if err := checkStationAddr(addr, bus.AddrLen()); err != nil {
		return nil, err
	}
	p := &Primary{
		bus:     bus,
		opt:     bus.Options(),
		byAddr:  make(map[uint16]*AddrLink),
		cmds:    make(chan func(), 16),
		done:    make(chan struct{}),
		stopped: make(chan struct{}),
	}
	l := p.newLink(addr)
	p.defaultLink = l
	p.wg.Go(p.watch)
	p.wg.Go(p.run)
	return p, nil
}

// watch closes the aggregate stop channel when either this link or the bus
// shuts down, so every goroutine of the primary can wait on one channel.
func (p *Primary) watch() {
	select {
	case <-p.done:
	case <-p.bus.Done():
	}
	close(p.stopped)
}

// checkStationAddr rejects an address the bus width cannot name: the broadcast
// address itself and, at one octet, everything above 255.
func checkStationAddr(addr uint16, addrLen int) error {
	if addr == BroadcastAddr(addrLen) || addr > BroadcastAddr(addrLen) {
		return fmt.Errorf("%w: station address %d at %d octet(s)", ErrAddrOutOfRange, addr, addrLen)
	}
	return nil
}

// newLink registers a new address. Callers hold no lock.
func (p *Primary) newLink(addr uint16) *AddrLink {
	l := &AddrLink{
		p:      p,
		addr:   addr,
		jobs:   make(chan *job, 64),
		events: newEvents(),
		stats:  &link.Stats{},
	}
	p.mu.Lock()
	p.links = append(p.links, l)
	p.byAddr[addr] = l
	p.mu.Unlock()
	return l
}

// Link returns the link for one station address, creating it on first use.
func (p *Primary) Link(addr uint16) (*AddrLink, error) {
	if err := checkStationAddr(addr, p.bus.AddrLen()); err != nil {
		return nil, err
	}
	p.mu.Lock()
	l, ok := p.byAddr[addr]
	p.mu.Unlock()
	if ok {
		return l, nil
	}
	return p.newLink(addr), nil
}

// Addr reports the station address of the link.
func (l *AddrLink) Addr() uint16 { return l.addr }

// Start performs a link reset for this address and reports whether it
// succeeded. A failed reset leaves the link degraded; the scheduler keeps
// probing it in the background.
func (l *AddrLink) Start(ctx context.Context) error {
	if l.closed.Load() {
		return link.ErrClosed
	}
	return l.p.call(ctx, func() error {
		l.enabled.Store(true)
		return l.p.establish(l)
	})
}

// Send transmits one protocol data unit. Confirmed sends wait for the
// secondary's acknowledgement; a send/no-reply returns once it is on the wire.
func (l *AddrLink) Send(ctx context.Context, pdu []byte, opts link.SendOptions) error {
	if l.closed.Load() {
		return link.ErrClosed
	}
	if opts.Addr != 0 && opts.Addr != l.addr {
		return fmt.Errorf("ft12: address %d does not belong to link %d", opts.Addr, l.addr)
	}
	if len(pdu) == 0 {
		return ErrEmptyVariableFrame
	}
	l.enabled.Store(true)
	j := &job{pdu: append([]byte(nil), pdu...), noReply: opts.NoReply, done: make(chan error, 1)}
	select {
	case l.jobs <- j:
		l.stats.QueueDepth.Add(1)
	case <-l.p.stopped:
		return link.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-j.done:
		return err
	case <-l.p.stopped:
		return link.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Recv delivers inbound events for this address.
func (l *AddrLink) Recv() <-chan link.Event { return l.events }

// State reports the coarse link state.
func (l *AddrLink) State() link.State { return stateOf(&l.state) }

// Stats exposes the counters of this address.
func (l *AddrLink) Stats() *link.Stats { return l.stats }

// Close detaches the address from the scheduler and closes its event channel.
func (l *AddrLink) Close() error {
	if l.closed.CompareAndSwap(false, true) {
		l.setState(link.StateDown)
	}
	return nil
}

func (l *AddrLink) setState(s link.State) { l.state.Store(uint32(s)) }

// Start mirrors AddrLink.Start for the primary's own address.
func (p *Primary) Start(ctx context.Context) error { return p.defaultLink.Start(ctx) }

// Send transmits through the primary's own address unless opts.Addr names
// another station address on the same bus.
func (p *Primary) Send(ctx context.Context, pdu []byte, opts link.SendOptions) error {
	if opts.Addr != 0 && opts.Addr != p.defaultLink.addr {
		l, err := p.Link(opts.Addr)
		if err != nil {
			return err
		}
		return l.Send(ctx, pdu, opts)
	}
	return p.defaultLink.Send(ctx, pdu, opts)
}

// Recv delivers inbound events for the primary's own address.
func (p *Primary) Recv() <-chan link.Event { return p.defaultLink.Recv() }

// State reports the coarse link state of the primary's own address.
func (p *Primary) State() link.State { return p.defaultLink.State() }

// Stats exposes the counters of the primary's own address.
func (p *Primary) Stats() *link.Stats { return p.defaultLink.Stats() }

// Close stops the scheduler, closes every event channel and closes the bus. It
// is idempotent, and closing the bus first already stops the scheduler.
func (p *Primary) Close() error {
	p.closeOnce.Do(func() { close(p.done) })
	p.wg.Wait()
	return p.bus.Close()
}

// call runs fn on the scheduler goroutine, so the caller never touches state
// the polling loop owns.
func (p *Primary) call(ctx context.Context, fn func() error) error {
	done := make(chan error, 1)
	select {
	case p.cmds <- func() { done <- fn() }:
	case <-p.stopped:
		return link.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-done:
		return err
	case <-p.stopped:
		return link.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Primary) run() {
	defer p.shutdown()
	for {
		if !p.drainCommands() {
			return
		}
		if p.round() {
			continue
		}
		select {
		case <-p.stopped:
			return
		case fn := <-p.cmds:
			fn()
		case <-time.After(p.opt.PollInterval):
		}
	}
}

func (p *Primary) drainCommands() bool {
	for {
		select {
		case <-p.stopped:
			return false
		case fn := <-p.cmds:
			fn()
		default:
			return true
		}
	}
}

// round runs one poll cycle over every live address, starting at a rotating
// cursor so no address can starve the others. It reports whether any address
// used the bus.
func (p *Primary) round() bool {
	p.mu.Lock()
	live := p.links[:0]
	for _, l := range p.links {
		if l.closed.Load() && !l.removed {
			l.removed = true
			close(l.events)
			delete(p.byAddr, l.addr)
			continue
		}
		if l.removed {
			continue
		}
		live = append(live, l)
	}
	p.links = live
	n := len(live)
	if n > 0 {
		p.rr = (p.rr + 1) % n
	}
	p.mu.Unlock()

	busy := false
	for i := range n {
		if p.step(live[(p.rr+i)%n]) {
			busy = true
		}
	}
	return busy
}

// step gives one address its turn. It returns true when the bus was used. An
// address that was never started costs nothing, so a bus with many configured
// but unused stations stays quiet.
func (p *Primary) step(l *AddrLink) bool {
	if !l.enabled.Load() {
		return false
	}
	if l.degraded && time.Now().Before(l.retryAt) {
		return false // backing off a station that does not answer
	}
	if !l.up {
		p.recover(l) // user data waits until the link is established
		return true
	}
	if l.dfc {
		p.poll(l) // the secondary's buffer is full: only drain it
		return true
	}
	select {
	case j := <-l.jobs:
		l.stats.QueueDepth.Add(-1)
		p.sendData(l, j)
		return true
	default:
	}
	p.poll(l)
	return true
}

// sendData transmits one queued PDU. A confirmed frame is retried with
// unchanged FCB so the secondary can recognise the duplicate and repeat its
// previous answer; after MaxRetries failures the station is degraded.
func (p *Primary) sendData(l *AddrLink, j *job) {
	if j.noReply {
		f := Frame{Kind: KindVariable, Addr: l.addr, Ctrl: PrimaryCtrl(FuncSendNoReply, false, false), ASDU: j.pdu}
		if err := p.write(l, f); err != nil {
			j.finish(err)
			p.degrade(l)
			return
		}
		l.failures = 0
		j.finish(nil)
		return
	}

	l.fcb = !l.fcb // one toggle per new frame; retries reuse the same octets
	f := Frame{Kind: KindVariable, Addr: l.addr, Ctrl: PrimaryCtrl(FuncSendConfirm, l.fcb, true), ASDU: j.pdu}

	lastErr := link.ErrTimeout
	for attempt := 1; attempt <= p.opt.MaxRetries; attempt++ {
		if attempt > 1 {
			l.stats.Retransmits.Add(1)
		}
		if err := p.write(l, f); err != nil {
			j.finish(err)
			return
		}
		resp, ok := p.await(l)
		if !ok {
			l.stats.Timeouts.Add(1)
			lastErr = link.ErrTimeout
			continue
		}
		l.stats.RecvFrames.Add(1)
		if p.acknowledged(l, resp) {
			l.failures = 0
			j.finish(nil)
			return
		}
		lastErr = link.ErrBusy // nack: the exchange failed, do not blind-retry
		break
	}
	p.degrade(l)
	j.finish(lastErr)
}

// poll requests class 2 data and follows the access-demand bit into class 1.
func (p *Primary) poll(l *AddrLink) {
	resp, ok := p.request(l, FuncRequestClass2)
	if !ok {
		p.noteFailure(l)
		return
	}
	l.failures = 0
	for burst := 0; ; burst++ {
		if !p.acknowledged(l, resp) {
			return
		}
		if !resp.Ctrl.ACD() || burst >= p.opt.Class1Burst {
			return
		}
		resp, ok = p.request(l, FuncRequestClass1)
		if !ok {
			p.noteFailure(l)
			return
		}
		l.failures = 0
	}
}

// recover probes a station that is not established: a link-status request
// first, because it cannot be confused with data, then a link reset.
func (p *Primary) recover(l *AddrLink) {
	if _, ok := p.request(l, FuncRequestStatus); !ok {
		p.noteFailure(l)
		return
	}
	_ = p.establish(l)
}

// establish resets the remote link and marks the address usable.
func (p *Primary) establish(l *AddrLink) error {
	if err := p.resetLink(l); err != nil {
		p.degrade(l)
		return err
	}
	l.up = true
	l.degraded = false
	l.failures = 0
	l.backoff = 0
	l.retryAt = time.Time{}
	l.setState(link.StateTransfer)
	p.publish(l, link.Event{Kind: link.EventLinkUp})
	return nil
}

// resetLink sends a link reset and waits for the acknowledgement.
func (p *Primary) resetLink(l *AddrLink) error {
	f := Frame{Kind: KindFixed, Addr: l.addr, Ctrl: PrimaryCtrl(FuncResetLink, false, false)}
	for attempt := 1; attempt <= p.opt.MaxRetries; attempt++ {
		if attempt > 1 {
			l.stats.Retransmits.Add(1)
		}
		if err := p.write(l, f); err != nil {
			return err
		}
		resp, ok := p.await(l)
		if !ok {
			l.stats.Timeouts.Add(1)
			continue
		}
		l.stats.RecvFrames.Add(1)
		if p.acknowledged(l, resp) {
			l.fcb = false // the first frame after a reset starts at FCB=1
			return nil
		}
	}
	return link.ErrTimeout
}

// request sends one link control frame and waits for the answer.
func (p *Primary) request(l *AddrLink, fn Func) (Frame, bool) {
	f := Frame{Kind: KindFixed, Addr: l.addr, Ctrl: PrimaryCtrl(fn, false, false)}
	if err := p.write(l, f); err != nil {
		return Frame{}, false
	}
	resp, ok := p.await(l)
	if !ok {
		l.stats.Timeouts.Add(1)
		return Frame{}, false
	}
	l.stats.RecvFrames.Add(1)
	return resp, true
}

func (p *Primary) write(l *AddrLink, f Frame) error {
	if err := p.bus.WriteFrame(f); err != nil {
		return err
	}
	l.stats.SentFrames.Add(1)
	l.stats.Touch(time.Now())
	return nil
}

// await waits for the answer to the frame just written, ignoring traffic that
// belongs to another address on the same bus.
func (p *Primary) await(l *AddrLink) (Frame, bool) {
	t := time.NewTimer(p.opt.Timeout)
	defer t.Stop()
	for {
		select {
		case <-p.done:
			return Frame{}, false
		case f, ok := <-p.bus.Recv():
			if !ok {
				return Frame{}, false
			}
			if f.Kind == KindSingle {
				return f, true // E5H carries no address; only one exchange is open
			}
			if f.Addr != l.addr {
				p.elide(f)
				continue
			}
			return f, true
		case <-t.C:
			return Frame{}, false
		}
	}
}

// elide handles a frame that arrived while another address was expecting an
// answer: data for a known station is still delivered, everything else drops.
func (p *Primary) elide(f Frame) {
	if f.Kind != KindVariable {
		return
	}
	p.mu.Lock()
	l := p.byAddr[uint16(f.Addr)]
	p.mu.Unlock()
	if l == nil {
		return
	}
	l.stats.RecvFrames.Add(1)
	p.deliver(l, f)
}

// acknowledged interprets a response frame, delivering any user data.
func (p *Primary) acknowledged(l *AddrLink, resp Frame) bool {
	if resp.Kind == KindSingle {
		l.dfc = false
		return true
	}
	if resp.Ctrl.Primary() {
		return false // the responding station must clear the primary bit
	}
	l.dfc = resp.Ctrl.DFC()
	switch resp.Ctrl.Func() {
	case FuncAck, FuncNoData, FuncStatus:
		return true
	case FuncData:
		p.deliver(l, resp)
		return true
	default:
		return false // nack or an unexpected function
	}
}

// noteFailure counts one failed exchange and degrades the address once the
// retry budget is exhausted.
func (p *Primary) noteFailure(l *AddrLink) {
	l.failures++
	if l.failures >= p.opt.MaxRetries {
		p.degrade(l)
	}
}

// degrade takes an address out of the data transfer state and arms the
// status-probe backoff, so a dead station cannot consume the polling budget.
func (p *Primary) degrade(l *AddrLink) {
	wasUp := l.up
	l.up = false
	l.failures = 0
	l.dfc = false
	l.stats.Resync.Add(1)
	if l.backoff == 0 {
		l.backoff = p.opt.DegradedBackoff
	} else if l.backoff *= 2; l.backoff > maxBackoff {
		l.backoff = maxBackoff
	}
	l.retryAt = time.Now().Add(l.backoff)
	l.degraded = true
	l.setState(link.StateDown)
	if wasUp {
		p.publish(l, link.Event{Kind: link.EventLinkDown, Err: link.ErrTimeout})
	}
}

func (p *Primary) deliver(l *AddrLink, f Frame) {
	if len(f.ASDU) == 0 {
		return
	}
	p.publish(l, link.Event{Kind: link.EventData, PDU: f.ASDU})
}

// publish hands an event to the consumer. It blocks when the consumer falls
// behind, which is the intended back-pressure.
func (p *Primary) publish(l *AddrLink, ev link.Event) {
	select {
	case l.events <- ev:
	case <-p.stopped:
	}
}

func (p *Primary) shutdown() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, l := range p.links {
		if l.removed {
			continue
		}
		l.removed = true
		close(l.events)
	}
}
