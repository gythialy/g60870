package serial

import (
	"errors"
	"io"
	"net"
	"testing"
)

// closeFunc adapts a function to io.Closer so a test can pick the error a
// closer reports.
type closeFunc func() error

func (f closeFunc) Close() error { return f() }

// TestPairCloseReportsFirstRealError checks that Close releases every endpoint
// and reports the first failure that is not just an already-closed endpoint.
func TestPairCloseReportsFirstRealError(t *testing.T) {
	a, b := net.Pipe()
	boom := errors.New("boom")
	later := errors.New("later")
	p := &Pair{A: a, B: b, closers: []io.Closer{
		a,
		b,
		closeFunc(func() error { return io.ErrClosedPipe }), // harmless, ignored
		closeFunc(func() error { return boom }),             // reported
		closeFunc(func() error { return later }),            // masked by boom
	}}

	if err := p.Close(); !errors.Is(err, boom) {
		t.Fatalf("Close = %v, want %v", err, boom)
	}
	if p.closers != nil {
		t.Fatalf("Close kept %d closers, want them released", len(p.closers))
	}
	if _, err := a.Write([]byte{0x01}); err == nil {
		t.Fatal("endpoint A still writable after Close")
	}
	if _, err := b.Write([]byte{0x01}); err == nil {
		t.Fatal("endpoint B still writable after Close")
	}
	if err := p.Close(); err != nil {
		t.Fatalf("second Close = %v, want nil", err)
	}
}

// TestPairCloseWithoutClosers checks the empty case: a Pair built by hand with
// nothing to release must not panic.
func TestPairCloseWithoutClosers(t *testing.T) {
	p := &Pair{}
	if err := p.Close(); err != nil {
		t.Fatalf("Close = %v, want nil", err)
	}
}
