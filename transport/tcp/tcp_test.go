package tcp_test

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/gythialy/go60870/transport/tcp"
)

// TestSimCarriesOctetsBothWays checks that the pair delivers octets intact in
// each direction, which is all ft12 needs from a transport.
func TestSimCarriesOctetsBothWays(t *testing.T) {
	pair, err := tcp.Sim()
	if err != nil {
		t.Fatalf("Sim: %v", err)
	}
	defer func() { _ = pair.Close() }()
	if pair.Addr == nil {
		t.Fatal("Sim reported no address")
	}
	_ = pair.A.SetDeadline(time.Now().Add(5 * time.Second))
	_ = pair.B.SetDeadline(time.Now().Add(5 * time.Second))

	assertExchange(t, pair.A, pair.B, []byte{0x10, 0x49, 0x01, 0x4a, 0x16})
	assertExchange(t, pair.B, pair.A, []byte{0x68, 0x04, 0x07, 0x00, 0x00, 0x00})
}

// assertExchange writes want on from and reads it back from to.
func assertExchange(t *testing.T, from io.Writer, to io.Reader, want []byte) {
	t.Helper()
	if _, err := from.Write(want); err != nil {
		t.Fatalf("write %x: %v", want, err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(to, got); err != nil {
		t.Fatalf("read %x: %v", want, err)
	}
	if string(got) != string(want) {
		t.Fatalf("read %x, want %x", got, want)
	}
}

// TestPairCloseIsIdempotent checks that closing twice, or closing an end the
// caller already closed, is not an error.
func TestPairCloseIsIdempotent(t *testing.T) {
	pair, err := tcp.Sim()
	if err != nil {
		t.Fatalf("Sim: %v", err)
	}
	if err := pair.A.Close(); err != nil {
		t.Fatalf("close A: %v", err)
	}
	if err := pair.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := pair.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := pair.B.Write([]byte{0x16}); err == nil {
		t.Fatal("writing to a closed pair succeeded")
	} else if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("write to a closed pair = %v, want net.ErrClosed", err)
	}
}

// TestListenAndDial checks the explicit path a gateway uses: bind, dial,
// accept, and close the listener without disturbing the established
// connection.
func TestListenAndDial(t *testing.T) {
	l, err := tcp.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	if l.Addr() == nil {
		t.Fatal("Listen reported no address")
	}
	client, err := tcp.Dial(t.Context(), l.Addr().String())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	server, err := l.Accept()
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("listener close: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("second listener close: %v", err)
	}
	if _, err := l.Accept(); err == nil {
		t.Fatal("Accept on a closed listener succeeded")
	}

	defer func() { _ = client.Close() }()
	defer func() { _ = server.Close() }()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	_ = server.SetDeadline(time.Now().Add(5 * time.Second))
	assertExchange(t, client, server, []byte{0x68, 0x04, 0x43, 0x00, 0x00, 0x00})
}

// TestDialRefused checks that a closed port is reported as an error rather than
// a Conn.
func TestDialRefused(t *testing.T) {
	l, err := tcp.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if c, err := tcp.Dial(t.Context(), addr); err == nil {
		_ = c.Close()
		t.Fatal("dial to a closed port succeeded")
	}
}
