package apci

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gythialy/g60870/capture"
	"github.com/gythialy/g60870/iec"
	"github.com/gythialy/g60870/link"
	"github.com/gythialy/g60870/profile"
)

// Sizing of the internal channels. Protocol defaults are not repeated here: a
// zero option field takes its value from profile.IEC104.
const (
	// recvBuffer bounds the inbound event channel.
	recvBuffer = 1024
	// frameBuffer and outBuffer decouple the reader and the writer from the
	// state machine without allowing unbounded buffering.
	frameBuffer = 8
	outBuffer   = 64
)

// Options configures a session. Every field is optional: a zero window or timer
// takes the profile.IEC104 value and the result is validated, so a session
// either gets a consistent set of parameters or is rejected at construction.
// OptionsFromProfile is the explicit way to supply the profile values.
type Options struct {
	// Fields fixes the ASDU header widths. Zero resolves from Profile.
	Fields iec.FieldLengths
	// Profile supplies defaults for the field widths and timers. Zero means
	// profile.IEC104.
	Profile profile.Profile

	// K is the send window: how many I frames may be unacknowledged before
	// Send blocks.
	K int
	// W is the receive window: how many received I frames may be
	// unconfirmed before an S frame is sent.
	W int
	// T1 covers unacknowledged I frames, an outstanding TESTFR and a pending
	// STARTDT request.
	T1 time.Duration
	// T2 bounds the delay before received I frames are acknowledged.
	T2 time.Duration
	// T3 is the idle period after which TESTFR act is sent.
	T3 time.Duration
	// Passive makes the session wait for the peer's STARTDT act instead of
	// sending one: Start returns once the transport is up, and data transfer
	// begins when the controlling station asks for it. A controlled station
	// sets it (IEC 60870-5-104 §5.5, issue #84). A controlling station never
	// does.
	Passive bool
	// Strict closes the link on a sequence gap or on an acknowledgement
	// outside the window. When false the anomaly is logged and the session
	// continues.
	Strict bool
	// DropUnknown drops an ASDU whose type identifier is not a standard type
	// instead of answering it with a negative confirmation (cause 44).
	DropUnknown bool
	// Clock drives t1/t2/t3. Default SystemClock().
	Clock Clock
	// Logger receives protocol anomalies. May be nil.
	Logger *slog.Logger
	// TLS wraps the transport created by Dial or accepted by Listen. NewConn
	// ignores it: that transport is already established.
	TLS *tls.Config
	// Recorder taps every protocol data unit at the wire boundary: DirOut
	// before the frame is written, DirIn after it has been read. Recording
	// never blocks the link; a sink that falls behind costs dropped frames,
	// which the recorder counts. A nil Recorder disables the tap, and the
	// session then costs one comparison per frame.
	Recorder *capture.Recorder
}

// normalize applies defaults and rejects combinations that cannot describe a
// working session.
func (o Options) normalize() (Options, error) {
	if o.Profile == (profile.Profile{}) {
		o.Profile = profile.IEC104
	}
	if err := o.Profile.Validate(); err != nil {
		return o, err
	}
	if o.Fields == (iec.FieldLengths{}) {
		o.Fields = o.Profile.Fields()
	} else {
		if err := o.Fields.Validate(); err != nil {
			return o, err
		}
	}
	if o.K == 0 {
		o.K = profile.IEC104.K
	}
	if o.W == 0 {
		o.W = profile.IEC104.W
	}
	if o.T1 == 0 {
		o.T1 = profile.IEC104.T1
	}
	if o.T2 == 0 {
		o.T2 = profile.IEC104.T2
	}
	if o.T3 == 0 {
		o.T3 = profile.IEC104.T3
	}
	if o.Clock == nil {
		o.Clock = SystemClock()
	}
	switch {
	case o.K < 1:
		return o, &ConfigError{Field: "K", Detail: fmt.Sprintf("%d, want at least 1", o.K)}
	case o.W < 1:
		return o, &ConfigError{Field: "W", Detail: fmt.Sprintf("%d, want at least 1", o.W)}
	case o.W > o.K:
		return o, &ConfigError{Field: "W", Detail: fmt.Sprintf("W=%d exceeds K=%d", o.W, o.K)}
	case o.T1 <= 0 || o.T2 <= 0 || o.T3 <= 0:
		return o, &ConfigError{Field: "T1/T2/T3", Detail: "must be positive"}
	case o.T2 >= o.T1:
		return o, &ConfigError{Field: "T2", Detail: fmt.Sprintf("T2=%s must be shorter than T1=%s", o.T2, o.T1)}
	case o.T3 <= o.T1:
		return o, &ConfigError{Field: "T3", Detail: fmt.Sprintf("T3=%s must be longer than T1=%s", o.T3, o.T1)}
	}
	return o, nil
}

// Conn is the link layer of IEC 60870-5-104 and nothing else.
var _ link.Conn = (*Conn)(nil)

// sendReq is one Send waiting for window space. Send returns as soon as the
// frame is handed to the writer, so a held request is always still unsent.
type sendReq struct {
	pdu   []byte
	ctx   context.Context
	reply chan error
}

// command is posted by Start, Send and Close.
type command struct {
	kind  cmdKind
	pdu   []byte
	ctx   context.Context
	reply chan error
}

// cmdKind enumerates the commands the owner goroutine accepts.
type cmdKind uint8

const (
	cmdStart cmdKind = iota
	cmdSend
	cmdClose
)

// Conn is one IEC 60870-5-104 link session; it implements link.Conn.
//
// Protocol state is owned by a single goroutine: Start, Send and Close post
// commands to it and wait for the answer, the reader goroutine only parses
// frames and the writer goroutine only writes bytes. Fields under the "owner"
// marker below are read and written by that goroutine alone, so no lock
// protects them.
type Conn struct {
	opts  Options
	log   *slog.Logger
	clock Clock
	tr    io.ReadWriteCloser
	rec   *capture.Recorder // nil disables the tap
	stats link.Stats

	recv   chan link.Event
	cmd    chan command
	frames chan Frame
	fail   chan error
	out    chan []byte

	stop       chan struct{} // closed when the owner goroutine starts stopping
	done       chan struct{} // closed after shutdown completed
	readerDone chan struct{}
	writerDone chan struct{}

	closeOnce sync.Once
	st        atomic.Uint32
	passive   atomic.Bool
	errMu     sync.Mutex
	err       error

	// owner state: only the loop goroutine touches what follows.
	t1, t2, t3 timer
	state      link.State
	vs, vr     uint16 // next send and receive sequence numbers
	unacked    int    // I frames sent and unacknowledged (k window)
	pendI      int    // I frames received and unconfirmed (w window)
	pending    []*sendReq
	starters   []chan error
	awaitTest  bool
	awaitStart bool
}

// NewConn starts a session over tr, which it takes ownership of. The returned
// Conn is in link.StateLinkUp (STOPDT): data transfer begins only after STARTDT
// is confirmed.
func NewConn(tr io.ReadWriteCloser, opts Options) (*Conn, error) {
	if tr == nil {
		return nil, &ConfigError{Field: "transport", Detail: "nil"}
	}
	o, err := opts.normalize()
	if err != nil {
		return nil, err
	}
	log := o.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	c := &Conn{
		opts:   o,
		log:    log.With("proto", "104"),
		clock:  o.Clock,
		tr:     tr,
		rec:    o.Recorder,
		recv:   make(chan link.Event, recvBuffer),
		cmd:    make(chan command),
		frames: make(chan Frame, frameBuffer),
		fail:   make(chan error, 2),
		out:    make(chan []byte, outBuffer),

		stop:       make(chan struct{}),
		done:       make(chan struct{}),
		readerDone: make(chan struct{}),
		writerDone: make(chan struct{}),
		pending:    make([]*sendReq, 0, o.K),
	}
	c.t1.clock, c.t2.clock, c.t3.clock = o.Clock, o.Clock, o.Clock
	c.st.Store(uint32(link.StateLinkUp))
	c.passive.Store(o.Passive)
	go c.readLoop()
	go c.writeLoop()
	go c.run()
	return c, nil
}

// SetPassive marks the session as the controlled station: it never sends
// STARTDT act, and data transfer begins when the peer asks for it. Call it
// before Start. station.NewOutstation does this for a link it is given.
func (c *Conn) SetPassive() { c.passive.Store(true) }

// Start asks the peer to begin data transfer (STARTDT act) and returns once the
// request is confirmed. It is a no-op when the session is already transferring
// or when the session is passive: there the peer asks, not this side.
func (c *Conn) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	reply := make(chan error, 1)
	select {
	case c.cmd <- command{kind: cmdStart, reply: reply}:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.exitError()
	}
	select {
	case err := <-reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return replyOrExit(reply, c.exitError())
	}
}

// Send transmits one protocol data unit. It blocks while k unacknowledged I
// frames are outstanding and returns once the frame has been handed to the
// writer, so a nil error means it will be written in order.
//
// Before STARTDT is confirmed it returns link.ErrStopped without writing
// anything. The caller may reuse pdu as soon as Send returns. IEC 104 ignores
// every field of link.SendOptions, which exist for the 101 link.
func (c *Conn) Send(ctx context.Context, pdu []byte, _ link.SendOptions) error {
	if len(pdu) > MaxASDU {
		return &ProtocolError{Fault: faultBadLength, Detail: fmt.Sprintf("asdu of %d bytes", len(pdu))}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	buf := make([]byte, len(pdu))
	copy(buf, pdu)
	reply := make(chan error, 1)
	select {
	case c.cmd <- command{kind: cmdSend, pdu: buf, ctx: ctx, reply: reply}:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.exitError()
	}
	select {
	case err := <-reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return replyOrExit(reply, c.exitError())
	}
}

// Recv returns the inbound event stream. The channel is closed when the session
// ends; a consumer that stops reading stalls the link, which is the intended
// back-pressure towards TCP.
func (c *Conn) Recv() <-chan link.Event { return c.recv }

// State reports the coarse link state.
func (c *Conn) State() link.State {
	switch c.st.Load() {
	case uint32(link.StateLinkUp):
		return link.StateLinkUp
	case uint32(link.StateTransfer):
		return link.StateTransfer
	default:
		return link.StateDown
	}
}

// Stats exposes the counters; they are read without locking.
func (c *Conn) Stats() *link.Stats { return &c.stats }

// Close stops the session and releases the transport. It is idempotent and safe
// for concurrent use. Frames already handed to the writer may be dropped.
func (c *Conn) Close() error {
	c.closeOnce.Do(func() {
		select {
		case c.cmd <- command{kind: cmdClose}:
		case <-c.done:
		}
		<-c.done
	})
	return nil
}

// exitError is the error reported to callers that race with the end of the
// session.
func (c *Conn) exitError() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	if c.err != nil {
		return c.err
	}
	return link.ErrClosed
}

// replyOrExit prefers an answer that was already posted over the generic exit
// error, so a successful Send is never reported as a failure.
func replyOrExit(reply <-chan error, exit error) error {
	select {
	case err := <-reply:
		return err
	default:
		return exit
	}
}

// readLoop parses frames and hands them to the owner. The ASDU of a parsed frame
// aliases the reader buffer, so it is copied before crossing the channel.
func (c *Conn) readLoop() {
	defer close(c.readerDone)
	r := NewReader(c.tr)
	var reported uint64
	for {
		f, err := r.Read()
		if c.rec != nil {
			// The octets are recorded after they were read and before the
			// frame is interpreted, so a frame this layer rejects is still
			// evidence of what the peer sent.
			if raw := r.Raw(); len(raw) > 0 {
				c.rec.Record(capture.DirIn, raw)
			}
		}
		if n := r.Skips(); n != reported {
			c.stats.Resync.Add(n - reported)
			reported = n
		}
		if err != nil {
			c.failWith(err)
			return
		}
		if len(f.ASDU) > 0 {
			f.ASDU = append([]byte(nil), f.ASDU...)
		}
		select {
		case c.frames <- f:
		case <-c.stop:
			return
		}
	}
}

// writeLoop owns the write side of the transport, so frames leave in the order
// the owner produced them and a partial write cannot be interleaved.
func (c *Conn) writeLoop() {
	defer close(c.writerDone)
	for {
		select {
		case <-c.stop:
			return
		default:
		}
		select {
		case b := <-c.out:
			if c.rec != nil {
				// Recorded before the octets leave, in writer order, so the
				// recording matches the wire.
				c.rec.Record(capture.DirOut, b)
			}
			if _, err := c.tr.Write(b); err != nil {
				c.failWith(err)
				return
			}
		case <-c.stop:
			return
		}
	}
}

// failWith reports a transport failure to the owner without blocking a
// goroutine that may outlive it.
func (c *Conn) failWith(err error) {
	select {
	case c.fail <- err:
	default:
	}
}

// run is the owner goroutine: it starts the session, runs the state machine and
// performs the shutdown exactly once.
func (c *Conn) run() {
	defer close(c.done)
	c.emit(link.Event{Kind: link.EventLinkUp})
	c.t3.arm(c.opts.T3)
	c.shutdown(c.loop())
}

// loop is the state machine. It returns the reason the session ended: nil for a
// caller Close, link.ErrTimeout for a t1 expiry, a transport or protocol error
// otherwise.
func (c *Conn) loop() error {
	for {
		select {
		case cmd := <-c.cmd:
			if stop, err := c.onCommand(cmd); stop {
				return err
			}
		case f := <-c.frames:
			if err := c.onFrame(f); err != nil {
				return err
			}
		case err := <-c.fail:
			return err
		case <-c.t1.C():
			c.t1.clear()
			if c.t1Needed() {
				c.stats.Timeouts.Add(1)
				return link.ErrTimeout
			}
		case <-c.t2.C():
			c.t2.clear()
			c.sendS()
		case <-c.t3.C():
			c.t3.clear()
			c.sendTest()
		}
	}
}

// shutdown stops the timers, fails everything still waiting, releases the
// transport, reports the loss and joins the reader and writer goroutines.
func (c *Conn) shutdown(cause error) {
	c.t1.stop()
	c.t2.stop()
	c.t3.stop()
	c.setState(link.StateDown)
	c.errMu.Lock()
	c.err = cause
	c.errMu.Unlock()

	// A caller Close has no cause; waiters still need an error to classify.
	reason := cause
	if reason == nil {
		reason = link.ErrClosed
	}
	c.rejectPending(reason)
	for _, w := range c.starters {
		w <- reason
	}
	c.starters = nil

	_ = c.tr.Close()
	// Emitted before stop is closed so it is never dropped by the guard in
	// emit: a consumer must see the link go down before Recv is closed.
	c.emit(link.Event{Kind: link.EventLinkDown, Err: cause})
	close(c.stop)
	<-c.readerDone
	<-c.writerDone
	close(c.recv)
}

// onCommand applies one posted command.
func (c *Conn) onCommand(cmd command) (stop bool, err error) {
	switch cmd.kind {
	case cmdClose:
		return true, nil
	case cmdStart:
		// A passive session never initiates: the peer's act starts the
		// transfer, and Start only reports the transport as usable.
		if c.state == link.StateTransfer || c.passive.Load() {
			cmd.reply <- nil
			return false, nil
		}
		c.write(UFrame(StartDTAct))
		c.awaitStart = true
		c.starters = append(c.starters, cmd.reply)
		c.syncT1()
	case cmdSend:
		c.pending = append(c.pending, &sendReq{pdu: cmd.pdu, ctx: cmd.ctx, reply: cmd.reply})
		c.flush()
	}
	return false, nil
}

// flush sends as many held ASDUs as the k window allows. A request is never
// dropped to make room, so Send blocks instead of losing data.
func (c *Conn) flush() {
	for len(c.pending) > 0 {
		req := c.pending[0]
		switch {
		case req.ctx.Err() != nil:
			c.pending = c.pending[1:]
			req.reply <- req.ctx.Err()
		case c.state != link.StateTransfer:
			c.pending = c.pending[1:]
			req.reply <- link.ErrStopped
		case c.unacked >= c.opts.K:
			c.stats.QueueDepth.Store(int64(len(c.pending)))
			return
		default:
			c.pending = c.pending[1:]
			c.sendI(req.pdu)
			req.reply <- nil
		}
	}
	c.stats.QueueDepth.Store(0)
}

// rejectPending fails every held request with err.
func (c *Conn) rejectPending(err error) {
	for _, req := range c.pending {
		req.reply <- err
	}
	c.pending = c.pending[:0]
	c.stats.QueueDepth.Store(0)
}

// onFrame applies one inbound frame.
func (c *Conn) onFrame(f Frame) error {
	c.stats.RecvFrames.Add(1)
	c.stats.Touch(c.clock.Now())
	c.t3.arm(c.opts.T3)

	switch f.Format {
	case FormatI:
		if c.state != link.StateTransfer {
			return &ProtocolError{Fault: faultFormat, Detail: "I frame while data transfer is stopped"}
		}
		if err := c.onAck(f.Recv); err != nil {
			return err
		}
		if f.Send != c.vr {
			pe := &ProtocolError{Fault: faultSequence,
				Detail: fmt.Sprintf("expected N(S)=%d, got %d", c.vr, f.Send)}
			if c.opts.Strict {
				return pe
			}
			c.log.Warn("apci: sequence gap, continuing", "want", c.vr, "got", f.Send)
		}
		c.vr = seqNext(f.Send)
		c.pendI++
		switch {
		case c.pendI >= c.opts.W:
			c.sendS()
		case !c.t2.armed():
			// t2 measures from the first unconfirmed reception, so it is not
			// restarted by every further frame.
			c.t2.arm(c.opts.T2)
		}
		c.answerUnknown(f.ASDU)
		c.deliver(f.ASDU)
	case FormatS:
		if c.state != link.StateTransfer {
			return &ProtocolError{Fault: faultFormat, Detail: "S frame while data transfer is stopped"}
		}
		return c.onAck(f.Recv)
	case FormatU:
		return c.onU(f)
	}
	return nil
}

// onAck applies an acknowledgement from the peer and resumes held sends.
func (c *Conn) onAck(nr uint16) error {
	// N(R) counts every I frame the peer has received, so the distance to the
	// next send sequence number is the number of frames still unacknowledged.
	diff := seqDiff(nr, c.vs) // nr - vs: zero or negative for a legal ack
	if diff > 0 || -diff > c.unacked {
		pe := &ProtocolError{Fault: faultSequence,
			Detail: fmt.Sprintf("N(R)=%d outside %d unacknowledged frames", nr, c.unacked)}
		if c.opts.Strict {
			return pe
		}
		c.log.Warn("apci: acknowledgement outside the window, ignoring", "nr", nr)
		return nil
	}
	c.stats.Acks.Add(1)
	c.unacked = -diff
	c.syncT1()
	c.flush()
	return nil
}

// onU applies an unnumbered control function.
func (c *Conn) onU(f Frame) error {
	switch f.U {
	case StartDTAct:
		c.write(UFrame(StartDTCon))
		c.setTransfer()
	case StartDTCon:
		c.awaitStart = false
		c.syncT1()
		c.setTransfer()
		for _, w := range c.starters {
			w <- nil
		}
		c.starters = nil
	case StopDTAct:
		c.write(UFrame(StopDTCon))
		c.clearTransfer()
	case StopDTCon:
		c.clearTransfer()
	case TestFRAct:
		c.write(UFrame(TestFRCon))
	case TestFRCon:
		c.awaitTest = false
		c.syncT1()
	}
	return nil
}

// setTransfer enters data transfer and announces it once.
func (c *Conn) setTransfer() {
	if c.state == link.StateTransfer {
		return
	}
	c.setState(link.StateTransfer)
	c.emit(link.Event{Kind: link.EventTransferStarted})
}

// clearTransfer leaves data transfer and fails everything that can no longer be
// sent.
func (c *Conn) clearTransfer() {
	if c.state != link.StateTransfer {
		return
	}
	c.setState(link.StateLinkUp)
	c.rejectPending(link.ErrStopped)
	for _, w := range c.starters {
		w <- link.ErrStopped
	}
	c.starters = nil
	c.emit(link.Event{Kind: link.EventTransferStopped})
}

// setState stores the state for readers outside the owner goroutine.
func (c *Conn) setState(s link.State) {
	c.state = s
	c.st.Store(uint32(s))
}

// write encodes and queues one frame, and restarts the idle timer.
func (c *Conn) write(f Frame) {
	b, err := f.Encode()
	if err != nil {
		// Frames built by the session are always valid; a failure here is a
		// programming error, not a peer error.
		c.log.Error("apci: cannot encode frame", "frame", f, "err", err)
		return
	}
	c.stats.SentFrames.Add(1)
	c.stats.Touch(c.clock.Now())
	c.t3.arm(c.opts.T3)
	select {
	case c.out <- b:
	case <-c.stop:
	}
}

// emit delivers one event to the consumer.
func (c *Conn) emit(ev link.Event) {
	select {
	case c.recv <- ev:
	case <-c.stop:
	}
}

// deliver hands one received ASDU to the consumer.
func (c *Conn) deliver(asdu []byte) {
	if len(asdu) == 0 {
		return
	}
	c.emit(link.Event{Kind: link.EventData, PDU: asdu})
}

// answerUnknown replies to an ASDU whose type identifier this layer does not
// know with a negative confirmation, or drops it.
//
// The link layer never decodes ASDUs: it looks at the type octet, then echoes
// the original bytes with the cause of transmission replaced, which keeps the
// ASDU intact for a peer that logs it. Octet 2 is the cause for both one and two
// octet cause fields, so no profile is needed.
func (c *Conn) answerUnknown(asdu []byte) {
	if len(asdu) < 3 {
		c.log.Warn("apci: ASDU too short for a type identifier", "len", len(asdu))
		return
	}
	if KnownType(asdu[0]) {
		return
	}
	if c.opts.DropUnknown {
		c.log.Debug("apci: dropping ASDU with unknown type", "type", asdu[0])
		return
	}
	echo := make([]byte, len(asdu))
	copy(echo, asdu)
	echo[2] = cotUnknownType | 0x40 // cause 44 with the negative confirm flag
	c.sendI(echo)
}

// sendI writes an I frame that carries pdu and advances the send state. Its
// N(R) acknowledges every I frame received so far, so the S frame and t2 are no
// longer pending.
func (c *Conn) sendI(pdu []byte) {
	c.write(IFrame(c.vs, c.vr, pdu))
	c.vs = seqNext(c.vs)
	c.unacked++
	if c.pendI > 0 {
		c.pendI = 0
		c.t2.stop()
	}
	c.syncT1()
}

// sendS acknowledges received I frames.
func (c *Conn) sendS() {
	c.t2.stop()
	if c.pendI == 0 {
		return
	}
	c.write(SFrame(c.vr))
	c.pendI = 0
}

// sendTest starts a TESTFR exchange.
func (c *Conn) sendTest() {
	c.write(UFrame(TestFRAct))
	c.awaitTest = true
	c.syncT1()
}

// t1Needed reports whether t1 has something to supervise.
func (c *Conn) t1Needed() bool {
	return c.unacked > 0 || c.awaitTest || c.awaitStart
}

// syncT1 arms t1 for the oldest outstanding item and disarms it when nothing is
// outstanding, so the timer measures from the first unanswered send.
func (c *Conn) syncT1() {
	if c.t1Needed() {
		if !c.t1.armed() {
			c.t1.arm(c.opts.T1)
		}
		return
	}
	c.t1.stop()
}
