package main

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer collects the output of a program that writes from several
// goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestRunOverTLS runs the shipped example end to end: a certificate generated
// in process, a TLS listener, a master that verifies that certificate, and a
// session that initialises, interrogates and commands.
func TestRunOverTLS(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var out syncBuffer
	if err := run(ctx, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	text := out.String()
	for _, want := range []string{
		"certificate for 127.0.0.1 generated in process",
		"tls outstation listening on 127.0.0.1:",
		"tls handshake verified by the client",
		"STARTDT completed",
		"station interrogation answered over tls",
		"point 6001 is now on",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output does not contain %q:\n%s", want, text)
		}
	}
}
