package apci

import (
	"context"
	"crypto/tls"
	"net"
	"sync"
)

// Dial opens a TCP connection to addr and returns a running session. When
// Options.TLS is set the TLS handshake is completed before the session starts.
// The caller owns the returned Conn and must Close it.
func Dial(ctx context.Context, addr string, opts Options) (*Conn, error) {
	o, err := opts.normalize()
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	tr, err := clientTransport(ctx, raw, addr, o.TLS)
	if err != nil {
		return nil, err
	}
	c, err := NewConn(tr, o)
	if err != nil {
		_ = tr.Close()
		return nil, err
	}
	return c, nil
}

// clientTransport completes a TLS handshake when cfg is set. The server name
// defaults to the host of addr, which is what tls.Dial does, so a caller does
// not have to repeat the address it just passed to Dial.
func clientTransport(ctx context.Context, raw net.Conn, addr string, cfg *tls.Config) (net.Conn, error) {
	if cfg == nil {
		return raw, nil
	}
	if cfg.ServerName == "" {
		if host, _, err := net.SplitHostPort(addr); err == nil {
			cfg = cfg.Clone()
			cfg.ServerName = host
		}
	}
	tc := tls.Client(raw, cfg)
	if err := tc.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return tc, nil
}

// Listener accepts IEC 60870-5-104 sessions and hands each one to a callback.
type Listener struct {
	ln     net.Listener
	opts   Options
	handle func(*Conn)
	done   chan struct{}
	once   sync.Once
}

// Listen accepts connections on addr, wraps each in a session and calls handle
// from a new goroutine. The callback owns the session and must close it. The
// accept loop stops on ctx cancellation or Listener.Close.
func Listen(ctx context.Context, addr string, opts Options, handle func(*Conn)) (*Listener, error) {
	if handle == nil {
		return nil, &ConfigError{Field: "handle", Detail: "nil callback"}
	}
	o, err := opts.normalize()
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	l := &Listener{ln: ln, opts: o, handle: handle, done: make(chan struct{})}
	go func() {
		select {
		case <-ctx.Done():
			_ = ln.Close()
		case <-l.done:
		}
	}()
	go l.serve()
	return l, nil
}

// serve accepts until the listener is closed.
func (l *Listener) serve() {
	defer close(l.done)
	for {
		raw, err := l.ln.Accept()
		if err != nil {
			return
		}
		go l.from(raw)
	}
}

// from establishes one accepted session.
func (l *Listener) from(raw net.Conn) {
	tr := raw
	if l.opts.TLS != nil {
		tc := tls.Server(raw, l.opts.TLS)
		if err := tc.HandshakeContext(context.Background()); err != nil {
			_ = raw.Close()
			return
		}
		tr = tc
	}
	c, err := NewConn(tr, l.opts)
	if err != nil {
		_ = tr.Close()
		return
	}
	l.handle(c)
}

// Addr reports the address the listener bound to.
func (l *Listener) Addr() net.Addr { return l.ln.Addr() }

// Close stops accepting. Sessions already handed to the callback are not
// affected. It is idempotent.
func (l *Listener) Close() error {
	l.once.Do(func() {
		_ = l.ln.Close()
		<-l.done
	})
	return nil
}
