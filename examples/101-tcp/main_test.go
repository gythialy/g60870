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

// TestRunOverTCP runs the shipped example against an in-process outstation on
// the loopback interface: a 101 session that initialises, interrogates and
// commands over a socket.
func TestRunOverTCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var out syncBuffer
	if err := run(ctx, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	text := out.String()
	for _, want := range []string{
		"ft1.2 line over tcp on 127.0.0.1:",
		"outstation ready on link address 1",
		"link reset completed over tcp",
		"station interrogation answered",
		"ASDUs crossed the socket",
		"point 600 is now on",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output does not contain %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "answered: 0 ASDUs") {
		t.Errorf("interrogation returned no ASDU over tcp:\n%s", text)
	}
}
