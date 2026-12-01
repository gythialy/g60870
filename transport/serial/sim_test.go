package serial

import (
	"bytes"
	"io"
	"testing"
	"time"
)

// TestSimCarriesOctets checks that bytes written to one endpoint arrive intact
// at the other. The payload is deliberately binary, not text, so a terminal in
// canonical mode or with echo would corrupt it.
func TestSimCarriesOctets(t *testing.T) {
	p := Sim()
	defer func() { _ = p.Close() }()
	if !p.PTY && p.FallbackErr == nil {
		t.Fatal("net.Pipe fallback used without reporting why")
	}
	if p.PTY && p.FallbackErr != nil {
		t.Fatalf("PTY used but FallbackErr = %v", p.FallbackErr)
	}
	if !p.PTY {
		t.Logf("no pseudo-terminal on this platform: %v", p.FallbackErr)
	}

	payload := []byte{0x68, 0x05, 0x05, 0x68, 0x53, 0x01, 0xAA, 0x02, 0x16, 0xE5, 0x0A, 0x0D}
	done := make(chan error, 1)
	go func() {
		_, err := p.A.Write(payload)
		done <- err
	}()

	got := make([]byte, len(payload))
	if err := readFullDeadline(p.B, got, 5*time.Second); err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("write: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("received % X, want % X", got, payload)
	}

	// The reverse direction must work as well, with no echo in between.
	if _, err := p.B.Write([]byte{0xE5}); err != nil {
		t.Fatalf("reverse write: %v", err)
	}
	one := make([]byte, 1)
	if err := readFullDeadline(p.A, one, 5*time.Second); err != nil {
		t.Fatalf("reverse read: %v", err)
	}
	if one[0] != 0xE5 {
		t.Fatalf("reverse read %#02x, want 0xe5", one[0])
	}
}

// TestSimPipeIsTheDeclaredFallback checks the explicit fallback path.
func TestSimPipeIsTheDeclaredFallback(t *testing.T) {
	p := SimPipe()
	defer func() { _ = p.Close() }()
	if p.PTY {
		t.Fatal("SimPipe reported a pseudo-terminal")
	}
	if p.FallbackErr != nil {
		t.Fatalf("SimPipe FallbackErr = %v, want nil", p.FallbackErr)
	}
	go func() { _, _ = p.A.Write([]byte{0x01}) }()
	one := make([]byte, 1)
	if err := readFullDeadline(p.B, one, 5*time.Second); err != nil {
		t.Fatalf("read: %v", err)
	}
	if one[0] != 0x01 {
		t.Fatalf("read %#02x, want 0x01", one[0])
	}
}

// TestSimCloseIsIdempotent checks that closing twice does not panic.
func TestSimCloseIsIdempotent(t *testing.T) {
	p := Sim()
	if err := p.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

// readFullDeadline reads len(buf) octets, failing after d.
func readFullDeadline(r io.Reader, buf []byte, d time.Duration) error {
	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1)
	go func() {
		n, err := io.ReadFull(r, buf)
		done <- result{n, err}
	}()
	select {
	case res := <-done:
		if res.err != nil {
			return res.err
		}
		if res.n != len(buf) {
			return io.ErrUnexpectedEOF
		}
		return nil
	case <-time.After(d):
		return io.ErrNoProgress
	}
}
