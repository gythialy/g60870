//go:build darwin || linux

package serial

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fdExhaustLimit is the descriptor limit the fault tests impose on themselves.
// It has to stay above the descriptors the test binary already holds and low
// enough that filling the table costs only a few hundred syscalls.
const fdExhaustLimit = 64

// TestSimFallsBackWhenNoDescriptorsRemain drives Sim through its fallback
// branch. With every descriptor slot taken, opening /dev/ptmx fails with EMFILE
// and the pair must come back as a net.Pipe that reports why.
func TestSimFallsBackWhenNoDescriptorsRemain(t *testing.T) {
	var p *Pair
	withExhaustedFDs(t, 0, func() { p = Sim() })
	assertDescriptorsUsable(t)
	defer func() { _ = p.Close() }()

	if p.PTY {
		t.Fatal("Sim reported a pseudo-terminal with no free descriptor")
	}
	if !errors.Is(p.FallbackErr, syscall.EMFILE) {
		t.Fatalf("FallbackErr = %v, want EMFILE", p.FallbackErr)
	}
	if !strings.Contains(p.FallbackErr.Error(), "ptmx") {
		t.Fatalf("FallbackErr = %v, want the /dev/ptmx open to fail", p.FallbackErr)
	}
	// The fallback must still be a working connection, not just a report.
	payload := []byte{0x68, 0x02, 0x02, 0x68}
	done := make(chan error, 1)
	go func() {
		_, err := p.A.Write(payload)
		done <- err
	}()
	got := make([]byte, len(payload))
	if err := readFullDeadline(p.B, got, 5*time.Second); err != nil {
		t.Fatalf("read on fallback pair: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("write on fallback pair: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("received % X, want % X", got, payload)
	}
}

// TestSimFallsBackWhenSlaveCannotOpen leaves a single descriptor slot: the
// master is allocated, the slave cannot be opened, and openPTY must release
// the master before Sim falls back.
func TestSimFallsBackWhenSlaveCannotOpen(t *testing.T) {
	var p *Pair
	withExhaustedFDs(t, 1, func() { p = Sim() })
	assertDescriptorsUsable(t)
	defer func() { _ = p.Close() }()

	if p.PTY {
		t.Fatal("Sim reported a pseudo-terminal whose slave could not open")
	}
	if !errors.Is(p.FallbackErr, syscall.EMFILE) {
		t.Fatalf("FallbackErr = %v, want EMFILE", p.FallbackErr)
	}
	if strings.Contains(p.FallbackErr.Error(), "ptmx") {
		t.Fatalf("FallbackErr = %v, want the slave open to fail", p.FallbackErr)
	}
}

// assertDescriptorsUsable checks that a test left the descriptor table and the
// limit as it found them, so the next test is not starved.
func assertDescriptorsUsable(t *testing.T) {
	t.Helper()
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("descriptor table not restored: %v", err)
	}
	_ = f.Close()
}

// TestSetRawRejectsNonTerminal covers the raw-mode error returns: a descriptor
// that is not a terminal and a descriptor that is not open at all.
func TestSetRawRejectsNonTerminal(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	defer func() { _ = f.Close() }()

	// /dev/null is not a terminal: Linux answers ENOTTY, macOS ENODEV.
	err = setRaw(int(f.Fd()))
	if !errors.Is(err, syscall.ENOTTY) && !errors.Is(err, syscall.ENODEV) {
		t.Fatalf("setRaw(%s) = %v, want ENOTTY or ENODEV", os.DevNull, err)
	}
	if err := setRaw(-1); !errors.Is(err, syscall.EBADF) {
		t.Fatalf("setRaw(-1) = %v, want EBADF", err)
	}
}

// TestIoctlReportsErrno checks the raw ioctl wrapper on a descriptor that is
// not open. The request number does not matter: the kernel rejects the
// descriptor before it looks at the request.
func TestIoctlReportsErrno(t *testing.T) {
	if err := ioctl(-1, 0, 0); !errors.Is(err, syscall.EBADF) {
		t.Fatalf("ioctl(-1) = %v, want EBADF", err)
	}
}

// withExhaustedFDs runs fn with exactly free descriptor slots left, then
// restores the limit and releases the padding descriptors. Lowering the limit
// is process wide, so fn must neither start goroutines nor open files; the
// package runs its tests sequentially, so nothing else competes for the slots.
func withExhaustedFDs(t *testing.T, free int, fn func()) {
	t.Helper()
	var orig syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &orig); err != nil {
		t.Fatalf("getrlimit: %v", err)
	}
	base := syscall.Rlimit{Cur: fdExhaustLimit, Max: orig.Max}
	if orig.Cur < fdExhaustLimit {
		base.Cur = orig.Cur
	}
	if base.Max < base.Cur {
		base.Max = base.Cur
	}

	held := make([]int, 0, fdExhaustLimit)
	defer func() {
		for _, fd := range held {
			_ = syscall.Close(fd)
		}
		if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &orig); err != nil {
			t.Errorf("restore RLIMIT_NOFILE: %v", err)
		}
	}()

	// Try progressively larger limits: a test binary that already holds more
	// descriptors than the first limit allows would fill nothing.
	for _, want := range []uint64{fdExhaustLimit, 4 * fdExhaustLimit, 16 * fdExhaustLimit} {
		limit := base
		if want < limit.Cur {
			limit.Cur = want
		}
		if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
			t.Skipf("cannot set RLIMIT_NOFILE to %d: %v", limit.Cur, err)
		}
		// Each "/dev/null" past this point counts: the loop stops when the
		// descriptor table is full, which proves no slot below the limit is free.
		for {
			fd, err := syscall.Open(os.DevNull, syscall.O_RDONLY, 0)
			if err != nil {
				break
			}
			held = append(held, fd)
		}
		if len(held) > 0 {
			break
		}
	}
	if len(held) == 0 {
		t.Skip("descriptor table was already full, cannot control the free slots")
	}
	for i := 0; i < free && len(held) > 0; i++ {
		_ = syscall.Close(held[len(held)-1])
		held = held[:len(held)-1]
	}

	fn()
}
