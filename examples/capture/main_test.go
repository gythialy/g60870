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

// TestRunRecordsAndReplays records a session against an in-process loopback
// outstation and replays the file it wrote through the trace renderer.
func TestRunRecordsAndReplays(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var out syncBuffer
	if err := run(ctx, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	text := out.String()
	for _, want := range []string{
		"recording into",
		"recording flushed",
		"STARTDT act",
		"C_IC_NA_1",
		"records of iec104/IEC 60870-5-104",
		"record and replay completed",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output does not contain %q:\n%s", want, text)
		}
	}
	// The replay count must be greater than zero: a recording without records
	// means the tap, the file writer or the player is broken.
	if strings.Contains(text, "replayed 0 records") {
		t.Errorf("replay counted no records:\n%s", text)
	}
}
