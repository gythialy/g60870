package serial

import (
	"errors"
	"io"
	"net"
)

// ErrNoPTY reports that the platform provides no pseudo-terminal, so a
// simulated connection can only be built on net.Pipe.
var ErrNoPTY = errors.New("serial: pseudo-terminals are not available on this platform")

// Pair is a simulated serial connection: two endpoints sharing one channel, so
// every octet written to one end is read from the other. Pair never returns
// nil from Sim, and it always says which implementation is behind it.
type Pair struct {
	// A is the primary side, B the responding side. Over a pseudo-terminal A
	// is the master and B the slave; over net.Pipe they are a symmetric pair.
	A, B io.ReadWriter
	// PTY reports whether a kernel pseudo-terminal carries the pair. When it
	// is false the pair is a net.Pipe: bytes arrive intact but the kernel
	// adds no timing, so frame-gap assertions must be skipped.
	PTY bool
	// FallbackErr records why the pseudo-terminal path was not used. It is
	// nil when PTY is true.
	FallbackErr error

	closers []io.Closer
}

// Sim returns a connected pair of endpoints, using a pseudo-terminal when the
// platform has one and falling back to net.Pipe otherwise. The fallback is
// always reported through Pair.PTY and Pair.FallbackErr; it is never silent.
func Sim() *Pair {
	a, b, err := openPTY()
	if err != nil {
		p := SimPipe()
		p.FallbackErr = err
		return p
	}
	return &Pair{A: a, B: b, PTY: true, closers: []io.Closer{a, b}}
}

// SimPipe returns a net.Pipe pair. It is the explicit fallback Sim uses when no
// pseudo-terminal can be opened, and it is handy in tests that must not depend
// on a PTY. net.Pipe is unbuffered, so each write waits for the matching read.
func SimPipe() *Pair {
	a, b := net.Pipe()
	return &Pair{A: a, B: b, PTY: false, closers: []io.Closer{a, b}}
}

// Close releases both endpoints. It is idempotent.
func (p *Pair) Close() error {
	var first error
	for _, c := range p.closers {
		if err := c.Close(); err != nil && first == nil && !errors.Is(err, io.ErrClosedPipe) {
			first = err
		}
	}
	p.closers = nil
	return first
}
