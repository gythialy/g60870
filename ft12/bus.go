package ft12

import (
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/gythialy/g60870/capture"
	"github.com/gythialy/g60870/iec"
	"github.com/gythialy/g60870/link"
	"github.com/gythialy/g60870/profile"
)

// Parity is a serial line parity setting, kept here so callers can describe a
// port without depending on an operating-system package.
type Parity uint8

// Serial parity settings.
const (
	ParityNone Parity = iota
	ParityEven
	ParityOdd
)

// Mode selects the link procedures used on a bus.
type Mode uint8

// Link modes.
const (
	// ModeUnbalanced is the polled mode: the primary initiates, the
	// secondary only answers.
	ModeUnbalanced Mode = iota
	// ModeBalanced lets both stations initiate.
	ModeBalanced
)

// String implements fmt.Stringer.
func (m Mode) String() string {
	if m == ModeBalanced {
		return "balanced"
	}
	return "unbalanced"
}

// DirectionController drives the DE/RE pins of an RS-485 transceiver. It is
// optional: when a bus has none, the line is assumed to turn around by itself.
type DirectionController interface {
	// SetDirection(true) enables the transmitter, false the receiver.
	SetDirection(transmit bool) error
}

// Defaults used when an Options field is left zero. Only the settings the
// profile does not own live here: the line parameters (baud, inter-frame gap)
// and the polling cadence. The exchange timeout and the retry budget come from
// profile.DL5101, so a guideline change is made in one place.
const (
	DefaultBaud            = 9600
	DefaultFrameGapBits    = 33
	DefaultPollInterval    = 10 * time.Millisecond
	DefaultQueueDepth      = 256
	DefaultClass1Burst     = 8
	DefaultDegradedBackoff = 2 * time.Second
	eventBuffer            = 1024
)

// Options configures a Bus and the link procedures built on it.
type Options struct {
	// Fields fixes the ASDU header widths. Zero resolves from Profile.
	Fields iec.FieldLengths
	// Profile supplies defaults for the field widths. Zero means
	// profile.IEC101.
	Profile profile.Profile
	// AddrLen is the link address width in octets. Zero takes the profile's
	// LinkAddrLen and, when that is zero too, one octet.
	AddrLen int

	// Baud is the line speed; it selects the frame gap and the maximum
	// frame length.
	Baud int
	// Parity is informational here; a port driver applies it.
	Parity Parity
	// Mode selects unbalanced (polled) or balanced procedures.
	Mode Mode
	// FrameGap overrides the inter-frame gap; zero derives it from
	// FrameGapBits and Baud.
	FrameGap time.Duration
	// FrameGapBits is the number of bit times of silence required between
	// two frames on the wire (default 33).
	FrameGapBits int
	// Timeout bounds one request/response exchange (the "t1" timer, default
	// profile.DL5101.T1).
	Timeout time.Duration
	// MaxRetries is the number of failed attempts before a station is
	// degraded to link-status polling (default profile.DL5101.MaxRetries).
	MaxRetries int
	// PollInterval is the pause after a poll cycle in which nothing was
	// transmitted.
	PollInterval time.Duration
	// QueueDepth bounds the outbound queue of a responding station and is
	// the point at which it reports DFC.
	QueueDepth int
	// Class1Burst caps how many class 1 frames one poll may pull, so a
	// chatty station cannot monopolise the bus.
	Class1Burst int
	// DegradedBackoff is the initial delay before a degraded station is
	// probed again; it doubles on repeated failures. Set it very small to
	// probe on every cycle.
	DegradedBackoff time.Duration
	// Direction controls an RS-485 driver, if any.
	Direction DirectionController
	// Recorder taps every protocol data unit at the wire boundary: DirOut
	// before the octets are written, DirIn after they have been read, with the
	// link address of the frame. Recording never blocks the bus; a sink that
	// falls behind costs dropped frames, which the recorder counts. A nil
	// Recorder disables the tap, and the bus then costs one comparison per
	// frame.
	Recorder *capture.Recorder
}

// normalize fills the zero fields and is the only place this package decides a
// default.
func (o Options) normalize() Options {
	if o.Profile == (profile.Profile{}) {
		o.Profile = profile.IEC101
	}
	if o.Fields == (iec.FieldLengths{}) {
		if err := o.Profile.Validate(); err == nil {
			o.Fields = o.Profile.Fields()
		} else {
			o.Fields = iec.IEC104Fields()
		}
	} else {
		if err := o.Fields.Validate(); err != nil {
			if err2 := o.Profile.Validate(); err2 == nil {
				o.Fields = o.Profile.Fields()
			}
		}
	}
	if o.AddrLen == 0 && o.Profile.LinkAddrLen != 0 {
		o.AddrLen = o.Profile.LinkAddrLen
	}
	if o.AddrLen == 0 {
		o.AddrLen = 1
	}
	if o.Baud <= 0 {
		o.Baud = DefaultBaud
	}
	if o.FrameGapBits <= 0 {
		o.FrameGapBits = DefaultFrameGapBits
	}
	if o.FrameGap <= 0 {
		o.FrameGap = time.Duration(o.FrameGapBits) * BitTime(o.Baud)
	}
	if o.Timeout <= 0 {
		o.Timeout = profile.DL5101.T1
	}
	if o.MaxRetries <= 0 {
		o.MaxRetries = profile.DL5101.MaxRetries
	}
	if o.PollInterval < 0 {
		o.PollInterval = 0
	}
	if o.QueueDepth <= 0 {
		o.QueueDepth = DefaultQueueDepth
	}
	if o.Class1Burst <= 0 {
		o.Class1Burst = DefaultClass1Burst
	}
	if o.DegradedBackoff == 0 {
		o.DegradedBackoff = DefaultDegradedBackoff
	}
	return o
}

// Validate reports whether the options can describe a working bus.
func (o Options) Validate() error {
	if o.Profile != (profile.Profile{}) {
		if err := o.Profile.Validate(); err != nil {
			return err
		}
	}
	if o.Fields != (iec.FieldLengths{}) {
		if err := o.Fields.Validate(); err != nil {
			return err
		}
	}
	if o.AddrLen != 0 && o.AddrLen != 1 && o.AddrLen != 2 {
		return fmt.Errorf("%w: %d", ErrAddrWidth, o.AddrLen)
	}
	return nil
}

// BitTime returns the duration of one bit at the given baud rate.
func BitTime(baud int) time.Duration {
	if baud <= 0 {
		baud = DefaultBaud
	}
	return time.Second / time.Duration(baud)
}

// writeDeadliner is implemented by transports that can bound a write, such as
// net.Conn and os.File.
type writeDeadliner interface {
	SetWriteDeadline(t time.Time) error
}

type txRequest struct {
	data []byte
	done chan error
}

// Bus is one physical FT1.2 channel shared by several link addresses. It owns
// framing, the inter-frame gap and half-duplex direction control, and it makes
// transmission exclusive: only one frame is on the wire at a time. Reads and
// writes run on separate goroutines so a station that is blocked writing can
// still receive, which plain net.Pipe and PTY channels need to avoid deadlock.
type Bus struct {
	rw     io.ReadWriter
	opt    Options
	rec    *capture.Recorder // nil disables the tap
	maxLen int

	mu      sync.Mutex // guards primary
	primary *Primary   // unbalanced scheduler, created by the first Addr call

	startOnce sync.Once
	closeOnce sync.Once
	done      chan struct{}

	txq chan txRequest
	rx  chan Frame

	errMu   sync.Mutex
	readErr error

	// Owned by the writer goroutine only.
	lastTx time.Time
}

// NewBus wraps a physical channel. The caller keeps ownership of rw; Close
// closes it when it implements io.Closer.
func NewBus(rw io.ReadWriter, opt Options) *Bus {
	o := opt.normalize()
	return &Bus{
		rw:     rw,
		opt:    o,
		rec:    o.Recorder,
		maxLen: MaxFrameLen(o.Baud),
		done:   make(chan struct{}),
		txq:    make(chan txRequest),
		rx:     make(chan Frame, 16),
	}
}

// Addr returns the link.Conn of one station address on this bus. Every address
// of one bus shares a single polling loop, which is what keeps multi-drop
// polling fair and gives each station its own event stream. Call Close on any
// of the returned links, or on the bus, to shut the loop down.
//
// Balanced mode needs a peer address for each station, so it uses NewBalanced
// instead of this method.
func (b *Bus) Addr(addr uint16) (link.Conn, error) {
	if b.opt.Mode == ModeBalanced {
		return nil, ErrBalancedNeedsPeer
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.primary == nil {
		p, err := NewPrimary(b, addr)
		if err != nil {
			return nil, err
		}
		b.primary = p
		return p, nil
	}
	return b.primary.Link(addr)
}

// Done returns a channel that is closed when the bus stops. Link procedures
// watch it so closing the channel also stops their goroutines.
func (b *Bus) Done() <-chan struct{} { return b.done }

// Options returns the normalised options in use.
func (b *Bus) Options() Options { return b.opt }

// AddrLen reports the link address width in octets.
func (b *Bus) AddrLen() int { return b.opt.AddrLen }

// FrameGap reports the inter-frame gap the bus enforces.
func (b *Bus) FrameGap() time.Duration { return b.opt.FrameGap }

// MaxFrameLen reports the longest frame the configured baud rate allows.
func (b *Bus) MaxFrameLen() int { return b.maxLen }

func (b *Bus) start() {
	go b.recvLoop()
	go b.txLoop()
}

// Recv returns the channel of frames read from the line. The channel is closed
// when reading stops; Err then reports why. Only one goroutine may consume it.
func (b *Bus) Recv() <-chan Frame {
	b.startOnce.Do(b.start)
	return b.rx
}

// Err reports the read error that stopped the receive loop, if any.
func (b *Bus) Err() error {
	b.errMu.Lock()
	defer b.errMu.Unlock()
	return b.readErr
}

// WriteFrame encodes and transmits one frame with the gap and direction rules
// applied.
func (b *Bus) WriteFrame(f Frame) error {
	if f.AddrLen == 0 {
		f.AddrLen = b.opt.AddrLen
	}
	data, err := f.Encode()
	if err != nil {
		return err
	}
	return b.WriteRaw(data)
}

// WriteRaw transmits pre-encoded octets with the same gap and direction rules
// as WriteFrame. A responding station uses it to repeat a previous response
// verbatim. The octets are on the wire before WriteRaw returns, so the caller
// may reuse the buffer.
func (b *Bus) WriteRaw(data []byte) error {
	if len(data) > b.maxLen {
		return fmt.Errorf("%w: %d octets at %d bps (max %d)", ErrFrameTooLong, len(data), b.opt.Baud, b.maxLen)
	}
	b.startOnce.Do(b.start)
	req := txRequest{data: data, done: make(chan error, 1)}
	select {
	case b.txq <- req:
	case <-b.done:
		return link.ErrClosed
	}
	select {
	case err := <-req.done:
		return err
	case <-b.done:
		return link.ErrClosed
	}
}

// Close stops the bus goroutines, stops every link built on the bus and closes
// the underlying channel when it is an io.Closer. It is idempotent. A transport
// that is not an io.Closer must be closed by its owner: until then the receive
// goroutine stays blocked in a read.
func (b *Bus) Close() error {
	var err error
	b.closeOnce.Do(func() {
		close(b.done)
		// Closing a pseudo-terminal does not interrupt a read that is already
		// blocked inside it on Linux, so fail the pending read first when the
		// transport can: otherwise Close returns while the reader stays parked
		// until the peer happens to send something.
		if dl, ok := b.rw.(interface{ SetReadDeadline(time.Time) error }); ok {
			_ = dl.SetReadDeadline(time.Now())
		}
		if c, ok := b.rw.(io.Closer); ok {
			err = c.Close()
		}
	})
	return err
}

func (b *Bus) recvLoop() {
	defer close(b.rx)
	// Recording wraps the transport in a reader that remembers each frame's
	// octets; with no recorder the loop reads the transport directly.
	var tap *recReader
	var src io.Reader = b.rw
	if b.rec != nil {
		tap = &recReader{r: b.rw}
		src = tap
	}
	for {
		if tap != nil {
			tap.reset()
		}
		f, err := ReadFrameWidth(src, b.opt.AddrLen)
		if tap != nil && len(tap.raw) > 0 {
			// Recorded after the octets were read and before the frame is
			// interpreted, so a frame this layer rejects is still evidence of
			// what the line carried.
			b.rec.RecordLink(capture.DirIn, recordAddr(tap.raw, b.opt.AddrLen), tap.raw)
		}
		if err != nil {
			b.errMu.Lock()
			b.readErr = err
			b.errMu.Unlock()
			return
		}
		select {
		case b.rx <- f:
		case <-b.done:
			return
		}
	}
}

func (b *Bus) txLoop() {
	for {
		select {
		case <-b.done:
			return
		case req := <-b.txq:
			req.done <- b.write(req.data)
		}
	}
}

// write sends one frame on the wire. It runs on the writer goroutine, so the
// gap bookkeeping needs no lock.
func (b *Bus) write(data []byte) error {
	if !b.lastTx.IsZero() {
		if wait := b.opt.FrameGap - time.Since(b.lastTx); wait > 0 {
			time.Sleep(wait)
		}
	}
	if err := b.setDirection(true); err != nil {
		return err
	}
	if b.rec != nil {
		// Recorded before the octets leave, on the writer goroutine, so the
		// recording is in wire order.
		b.rec.RecordLink(capture.DirOut, recordAddr(data, b.opt.AddrLen), data)
	}
	// A transport that supports deadlines must not be able to wedge the link
	// when the far end stops reading.
	if d, ok := b.rw.(writeDeadliner); ok {
		_ = d.SetWriteDeadline(time.Now().Add(b.opt.Timeout))
		defer func() { _ = d.SetWriteDeadline(time.Time{}) }()
	}
	n, werr := b.rw.Write(data)
	b.lastTx = time.Now()
	if derr := b.setDirection(false); werr == nil {
		werr = derr
	}
	if werr == nil && n < len(data) {
		werr = io.ErrShortWrite
	}
	return werr
}

func (b *Bus) setDirection(transmit bool) error {
	if b.opt.Direction == nil {
		return nil
	}
	return b.opt.Direction.SetDirection(transmit)
}

// newEvents makes the inbound event channel shared by the link procedures.
func newEvents() chan link.Event { return make(chan link.Event, eventBuffer) }
