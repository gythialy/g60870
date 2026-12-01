package tcp

import (
	"context"
	"errors"
	"net"
)

// Pair is one established TCP connection seen from both ends, so two ft12.Bus
// instances can talk to each other over the loopback interface with no serial
// port and no second process.
type Pair struct {
	// A is the dialing end and B the accepting end. Each is the io.ReadWriter
	// of its own bus.
	A, B *Conn
	// Addr is the loopback address the pair was established on. The listener
	// that accepted B is already closed: an established TCP connection
	// outlives it.
	Addr net.Addr

	closers []net.Conn
}

// Sim returns a connected pair on 127.0.0.1 with a kernel-assigned port. It
// fails only when the loopback interface is unusable, which is why an example
// or test needs no retry loop.
func Sim() (*Pair, error) {
	l, err := Listen("127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer func() { _ = l.Close() }()
	addr := l.Addr()
	a, err := Dial(context.Background(), addr.String())
	if err != nil {
		return nil, err
	}
	b, err := l.Accept()
	if err != nil {
		_ = a.Close()
		return nil, err
	}
	return &Pair{A: a, B: b, Addr: addr, closers: []net.Conn{a, b}}, nil
}

// Close closes both ends. It is idempotent and tolerates an end the caller
// already closed, for example through ft12.Bus.Close.
func (p *Pair) Close() error {
	var first error
	for _, c := range p.closers {
		if err := c.Close(); err != nil && first == nil && !errors.Is(err, net.ErrClosed) {
			first = err
		}
	}
	p.closers = nil
	return first
}
