package capture

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

// recordToDisk writes frames through a recorder into a rotated file set and
// returns the directory.
func recordToDisk(t *testing.T, frames int, opts FileOptions) string {
	t.Helper()
	if opts.Dir == "" {
		opts.Dir = t.TempDir()
	}
	fw, err := NewFileWriter(opts)
	if err != nil {
		t.Fatalf("NewFileWriter: %v", err)
	}
	rec, err := NewRecorder(Options{Capacity: 64, Metadata: testMetadata()}, fw)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	for i := range frames {
		rec.Record(Direction(i%2+1), []byte{0x68, 0x04, byte(i), 0x00, 0x00, 0x00})
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := rec.Dropped(); got != 0 {
		t.Fatalf("dropped %d frames while recording", got)
	}
	return opts.Dir
}

func TestPlayerOrderingAcrossRotatedFiles(t *testing.T) {
	const frames = 60
	dir := recordToDisk(t, frames, FileOptions{MaxBytes: 300})

	p, err := OpenPlayer(PlayerOptions{Path: dir})
	if err != nil {
		t.Fatalf("OpenPlayer: %v", err)
	}
	defer func() {
		if err := p.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}()
	if got := len(p.Files()); got < 2 {
		t.Fatalf("replayed %d files, want a rotated set", got)
	}
	if p.Header().Proto != "iec104" {
		t.Fatalf("header protocol = %q", p.Header().Proto)
	}

	var last uint64
	count := 0
	for {
		e, err := p.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		if e.Seq != last+1 {
			t.Fatalf("replay jumped from seq %d to %d", last, e.Seq)
		}
		last = e.Seq
		count++
	}
	if count != frames {
		t.Fatalf("replayed %d records, want %d", count, frames)
	}
	if last != frames {
		t.Fatalf("last seq = %d, want %d", last, frames)
	}
}

func TestPlayerRejectsOutOfOrderRecords(t *testing.T) {
	dir := recordToDisk(t, 3, FileOptions{})
	files, err := listRecords(dir, "")
	if err != nil {
		t.Fatalf("listRecords: %v", err)
	}
	// Feed the same file twice: the second copy restarts at seq 1.
	p := &Player{opts: PlayerOptions{Buffer: 1}, files: []string{files[0], files[0]}}
	for range 3 {
		if _, err := p.Next(); err != nil {
			t.Fatalf("Next: %v", err)
		}
	}
	if _, err := p.Next(); !errors.Is(err, ErrOutOfOrder) {
		t.Fatalf("Next = %v, want ErrOutOfOrder", err)
	}
}

func TestPlayerStreamCancel(t *testing.T) {
	dir := recordToDisk(t, 50, FileOptions{})

	p, err := OpenPlayer(PlayerOptions{Path: dir, Buffer: 1})
	if err != nil {
		t.Fatalf("OpenPlayer: %v", err)
	}
	defer func() { _ = p.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := p.Stream(ctx)

	for range 3 {
		select {
		case _, ok := <-stream:
			if !ok {
				t.Fatal("stream closed before the requested records arrived")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("stream produced nothing")
		}
	}
	cancel()
	// The producer must stop promptly instead of blocking on the full channel.
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for range stream {
		}
	}()
	select {
	case <-drained:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not stop after cancellation")
	}
	if err := p.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err = %v, want context.Canceled", err)
	}
}

func TestPlayerStreamComplete(t *testing.T) {
	const frames = 5
	dir := recordToDisk(t, frames, FileOptions{})
	p, err := OpenPlayer(PlayerOptions{Path: dir})
	if err != nil {
		t.Fatalf("OpenPlayer: %v", err)
	}
	defer func() { _ = p.Close() }()

	n := 0
	for e := range p.Stream(context.Background()) {
		n++
		if e.Seq != uint64(n) {
			t.Fatalf("record %d has seq %d", n, e.Seq)
		}
	}
	if n != frames {
		t.Fatalf("streamed %d records, want %d", n, frames)
	}
	if err := p.Err(); err != nil {
		t.Fatalf("Err = %v, want nil", err)
	}
}

func TestPlayerStreamReportsCorruption(t *testing.T) {
	dir := recordToDisk(t, 10, FileOptions{})
	files, err := listRecords(dir, "")
	if err != nil {
		t.Fatalf("listRecords: %v", err)
	}
	// Damage the checksum of the last record in the file.
	damageRecordFile(t, files[0], func(raw []byte) []byte {
		raw[len(raw)-1] ^= 0xff
		return raw
	})

	p, err := OpenPlayer(PlayerOptions{Path: dir})
	if err != nil {
		t.Fatalf("OpenPlayer: %v", err)
	}
	defer func() { _ = p.Close() }()
	for range p.Stream(context.Background()) {
	}
	if err := p.Err(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Err = %v, want ErrCorrupt", err)
	}
}

func TestPlayerRejectsMetadataMismatch(t *testing.T) {
	dir := t.TempDir()
	first := newTestFileWriter(t, FileOptions{Dir: dir, Prefix: "a"})
	writeFrames(t, first, 2, []byte{1})

	md := testMetadata()
	md.Profile = "DL/T 634.5101"
	second, err := NewFileWriter(FileOptions{Dir: dir, Prefix: "b"})
	if err != nil {
		t.Fatalf("NewFileWriter: %v", err)
	}
	if err := second.Start(md); err != nil {
		t.Fatalf("Start: %v", err)
	}
	writeFrames(t, second, 2, []byte{2})

	// The first file establishes the recording; the second is checked when the
	// replay reaches it.
	p, err := OpenPlayer(PlayerOptions{Path: dir})
	if err != nil {
		t.Fatalf("OpenPlayer: %v", err)
	}
	defer func() { _ = p.Close() }()
	for range 2 {
		if _, err := p.Next(); err != nil {
			t.Fatalf("Next: %v", err)
		}
	}
	if _, err := p.Next(); !errors.Is(err, ErrMetadata) {
		t.Fatalf("Next = %v, want ErrMetadata", err)
	}
}

func TestPlayerRejectsEmptyPath(t *testing.T) {
	if _, err := OpenPlayer(PlayerOptions{Path: t.TempDir()}); !errors.Is(err, ErrNoRecords) {
		t.Fatalf("empty directory = %v, want ErrNoRecords", err)
	}
	if _, err := OpenPlayer(PlayerOptions{Path: t.TempDir() + "/missing.cap"}); err == nil {
		t.Fatal("OpenPlayer accepted a missing path")
	}
}
