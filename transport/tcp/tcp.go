package tcp

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"
)

// dialTimeout bounds Dial when the caller passes a context without a deadline.
const dialTimeout = 5 * time.Second

// Conn is one end of a TCP connection used as an FT1.2 line. It embeds the
// net.Conn, so it satisfies io.ReadWriter, io.Closer and the write-deadline
// interface ft12 uses to keep a stalled peer from wedging the bus.
type Conn struct {
	net.Conn
}

// Dial connects to addr and returns the end the caller owns. The connection is
// tuned for small frames: no Nagle delay, since an FT1.2 frame is a few octets
// and waiting for a full segment would add tens of milliseconds per exchange.
//
// The caller closes the returned Conn; passing it to ft12.NewBus hands that
// ownership to the bus, which closes it on Bus.Close.
func Dial(ctx context.Context, addr string) (*Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("tcp: dial %s: %w", addr, err)
	}
	tune(c)
	return &Conn{Conn: c}, nil
}

// Listener accepts the connections a station opens.
type Listener struct {
	ln   net.Listener
	once sync.Once
}

// Listen binds addr. Port 0 asks the kernel for a free port, which is what an
// in-process pair uses; Listener.Addr then reports the bound address.
func Listen(addr string) (*Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("tcp: listen %s: %w", addr, err)
	}
	return &Listener{ln: ln}, nil
}

// Addr reports the address the listener bound to.
func (l *Listener) Addr() net.Addr { return l.ln.Addr() }

// Accept waits for one connection and returns the end the caller owns.
func (l *Listener) Accept() (*Conn, error) {
	c, err := l.ln.Accept()
	if err != nil {
		return nil, fmt.Errorf("tcp: accept on %s: %w", l.ln.Addr(), err)
	}
	tune(c)
	return &Conn{Conn: c}, nil
}

// Close stops accepting. Connections already accepted are not affected. It is
// idempotent.
func (l *Listener) Close() error {
	var err error
	l.once.Do(func() { err = l.ln.Close() })
	return err
}

// tune disables the Nagle algorithm on a TCP connection.
func tune(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
}
