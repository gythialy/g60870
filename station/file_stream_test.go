package station

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/gythialy/g60870/iec"
)

// payload builds a file of n octets that is easy to compare and long enough to
// span many segments.
func payload(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i * 7)
	}
	return b
}

// TestDownloadFileToStreams asserts the writer sees the file one segment at a
// time, in order, and never the whole file.
func TestDownloadFileToStreams(t *testing.T) {
	data := payload(5 * fileSegment)
	m, _ := newLoopWith(t, OutstationOptions{CA: 1, Files: &fakeFiles{files: map[uint32][]byte{7: data}}})

	var (
		got     bytes.Buffer
		largest int
		calls   int
	)
	w := writerFunc(func(p []byte) (int, error) {
		calls++
		largest = max(largest, len(p))
		return got.Write(p)
	})
	if err := m.DownloadFileTo(t.Context(), 7, w); err != nil {
		t.Fatalf("download: %v", err)
	}
	if !bytes.Equal(got.Bytes(), data) {
		t.Fatalf("got %d octets, want %d", got.Len(), len(data))
	}
	if largest > fileSegment {
		t.Fatalf("one write carried %d octets, segment is %d", largest, fileSegment)
	}
	if calls != 5 {
		t.Fatalf("%d writes, want one per segment (5)", calls)
	}
}

// TestFileTransferRoundTrip drives a file several times the segment size in both
// directions through the real outstation state machine.
func TestFileTransferRoundTrip(t *testing.T) {
	files := &fakeFiles{files: map[uint32][]byte{}}
	m, _ := newLoopWith(t, OutstationOptions{CA: 1, Files: files})
	data := payload(8 * fileSegment)

	var progress int
	if err := m.UploadFileFrom(t.Context(), 7, uint32(len(data)), bytes.NewReader(data), func(sent int) {
		progress = sent
	}); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if progress != len(data) {
		t.Fatalf("progress ended at %d, want %d", progress, len(data))
	}
	if !bytes.Equal(files.files[7], data) {
		t.Fatalf("stored %d octets, want %d", len(files.files[7]), len(data))
	}

	got, err := m.DownloadFile(t.Context(), 7)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("round trip returned %d octets, want %d", len(got), len(data))
	}
}

// TestDownloadFileGap asserts a section that delivers fewer octets than the
// outstation announced is named a gap, not a checksum mismatch: that is how a
// dropped frame — a full queue at the far side — shows up here.
func TestDownloadFileGap(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	data := payload(2 * fileSegment)
	ready := &iec.ASDU{Type: iec.FSRNA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: 1,
		Objects: []iec.Object{&iec.FileSectionReady{IOA: 7, NOF: 1, NOS: 1, LOS: uint32(len(data))}}}
	var sum uint8
	for _, b := range data[:fileSegment] {
		sum += b
	}
	go func() {
		pushOnRequest(conn, m.opts.Fields, ready)
		time.Sleep(20 * time.Millisecond)
		pushNoT(conn, m.opts.Fields, &iec.ASDU{Type: iec.FSGNA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: 1,
			Objects: []iec.Object{&iec.FileSegment{IOA: 7, NOF: 1, NOS: 1, LOS: uint32(len(data)), Data: data[:fileSegment]}}})
		pushNoT(conn, m.opts.Fields, &iec.ASDU{Type: iec.FLSNA1, Cause: iec.Cause{Reason: iec.COTActivationTerminated}, CA: 1,
			Objects: []iec.Object{&iec.FileLastSection{IOA: 7, NOF: 1, NOS: 1, LSQ: 1, CHS: sum}}})
	}()
	var sink bytes.Buffer
	if err := m.DownloadFileTo(t.Context(), 7, &sink); !errors.Is(err, ErrFileGap) {
		t.Fatalf("err = %v, want ErrFileGap", err)
	}
}

// TestFileDirectoryReportsNOF asserts a listing carries the number the provider
// gave the entry instead of its position.
func TestFileDirectoryReportsNOF(t *testing.T) {
	files := &fakeFiles{files: map[uint32][]byte{7: payload(10)}, nofs: map[uint32]uint8{7: 3}}
	m, _ := newLoopWith(t, OutstationOptions{CA: 1, Files: files})
	dir, err := m.FileDirectory(t.Context(), 7)
	if err != nil {
		t.Fatalf("directory: %v", err)
	}
	if len(dir) != 1 || dir[0].NOF != 3 || dir[0].LOF != 10 {
		t.Fatalf("directory = %+v, want one entry NOF 3 LOF 10", dir)
	}
}

// TestQueueDefaultHoldsAFile asserts the outstation queue a file transfer needs:
// ten thousand segments is a 2 MB file at the default segment size.
func TestQueueDefaultHoldsAFile(t *testing.T) {
	q := NewQueue(0)
	for i := range 10000 {
		if !q.Push(Frame{ASDU: &iec.ASDU{Type: iec.MITNA1}, Prio: PrioInterrogation}) {
			t.Fatalf("push %d refused", i)
		}
	}
	if got := q.Dropped(); got != 0 {
		t.Fatalf("dropped %d frames", got)
	}
}

// writerFunc adapts a function to io.Writer.
type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
