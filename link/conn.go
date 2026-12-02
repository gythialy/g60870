// Package link defines the transport-agnostic contract shared by the IEC
// 60870-5-101 and -104 link implementations. The link moves opaque protocol
// data units; it never decodes application layer frames.
package link

import (
	"context"
	"errors"
	"sync/atomic"
	"time"
)

// Sentinel errors returned by a Conn implementation.
var (
	ErrClosed  = errors.New("link: closed")
	ErrStopped = errors.New("link: data transfer stopped")
	ErrTimeout = errors.New("link: timeout")
	ErrStandby = errors.New("link: plane is standby")
	ErrBusy    = errors.New("link: busy")
)

// EventKind classifies an inbound event.
type EventKind uint8

const (
	// EventData carries one protocol data unit in PDU.
	EventData EventKind = iota
	// EventLinkUp reports a usable link.
	EventLinkUp
	// EventLinkDown reports a lost link; Err carries the reason.
	EventLinkDown
	// EventTransferStarted reports STARTDT confirmation (104) or an
	// established link (101).
	EventTransferStarted
	// EventTransferStopped reports STOPDT.
	EventTransferStopped
)

// Event is what Recv delivers.
type Event struct {
	Kind EventKind
	PDU  []byte
	Err  error
}

// State is the coarse link state.
type State uint8

// Link states.
const (
	StateDown State = iota
	StateLinkUp
	StateTransfer
)

// Class is the IEC 60870-5-101 data class. IEC 104 ignores it.
type Class uint8

// Data classes used by unbalanced 101 links.
const (
	Class1 Class = iota + 1
	Class2
)

// SendOptions carries the 101-specific send semantics. IEC 104 ignores every
// field.
type SendOptions struct {
	Class   Class
	NoReply bool
	Addr    uint16
}

// Stats are monotonically increasing counters. A zero Stats is valid.
type Stats struct {
	SentFrames  atomic.Uint64
	RecvFrames  atomic.Uint64
	Retransmits atomic.Uint64
	Timeouts    atomic.Uint64
	// Acks counts acknowledgements the link applied. It is the only
	// observable that separates "the peer acked" from "the ack landed".
	Acks         atomic.Uint64
	Resync       atomic.Uint64
	QueueDepth   atomic.Int64
	LastActivity atomic.Int64 // unix nanoseconds
}

// Conn is a duplex ASDU channel. Implementations are safe for concurrent use:
// Send may be called from several goroutines, Recv has one consumer.
type Conn interface {
	// Start establishes the link: STARTDT for 104, link reset for 101. On a
	// passive 104 link it returns once the transport is up; data transfer
	// begins when the peer sends STARTDT act.
	Start(ctx context.Context) error
	// Send transmits one protocol data unit.
	Send(ctx context.Context, pdu []byte, opts SendOptions) error
	// Recv delivers inbound events in order.
	Recv() <-chan Event
	// State reports the coarse link state.
	State() State
	// Stats exposes counters.
	Stats() *Stats
	// Close releases resources; it is idempotent.
	Close() error
}

// Touch records activity for idle detection.
func (s *Stats) Touch(now time.Time) { s.LastActivity.Store(now.UnixNano()) }

// Idle reports how long ago the last activity happened.
func (s *Stats) Idle(now time.Time) time.Duration {
	last := s.LastActivity.Load()
	if last == 0 {
		return 0
	}
	return now.Sub(time.Unix(0, last))
}
