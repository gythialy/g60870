package capture

import (
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/gythialy/go60870/iec"
)

// testBase is a fixed time so file assertions do not depend on the clock.
var testBase = time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)

// newTestFileWriter returns a writer in a fresh directory, already started with
// the shared metadata.
func newTestFileWriter(t *testing.T, opts FileOptions) *FileWriter {
	t.Helper()
	if opts.Dir == "" {
		opts.Dir = t.TempDir()
	}
	fw, err := NewFileWriter(opts)
	if err != nil {
		t.Fatalf("NewFileWriter: %v", err)
	}
	if err := fw.Start(testMetadata()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	return fw
}

// writeFrames appends n frames one millisecond apart and stops the writer.
func writeFrames(t *testing.T, fw *FileWriter, n int, payload []byte) {
	t.Helper()
	for i := range n {
		e := Entry{
			Seq:      uint64(i + 1),
			Time:     testBase.Add(time.Duration(i) * time.Millisecond),
			Dir:      DirIn,
			LinkAddr: 7,
			PDU:      payload,
		}
		if err := fw.Write(e); err != nil {
			t.Fatalf("Write %d: %v", i, err)
		}
	}
	if err := fw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// damageRecordFile rewrites a record file after passing its bytes through
// mutate, the way a bit flip or a partial write would.
func damageRecordFile(t *testing.T, path string, mutate func([]byte) []byte) {
	t.Helper()
	raw, err := os.ReadFile(path) //nolint:gosec // path belongs to t.TempDir()
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if err := os.WriteFile(path, mutate(raw), 0o600); err != nil { //nolint:gosec // path belongs to t.TempDir()
		t.Fatalf("WriteFile: %v", err)
	}
}

// readRecords reads one record file to its end.
func readRecords(t *testing.T, path string) (Header, []Entry) {
	t.Helper()
	fr, err := OpenFile(path)
	if err != nil {
		t.Fatalf("OpenFile(%s): %v", path, err)
	}
	defer func() {
		if err := fr.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}()
	var out []Entry
	for {
		e, err := fr.Next()
		if errors.Is(err, io.EOF) {
			return fr.Header(), out
		}
		if err != nil {
			t.Fatalf("Next(%s): %v", path, err)
		}
		out = append(out, e)
	}
}

func TestFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	fw := newTestFileWriter(t, FileOptions{Dir: dir})

	payloads := [][]byte{{0x68, 0x04}, {0x68}, {0x01, 0x02, 0x03, 0x04, 0x05}}
	for i, payload := range payloads {
		e := Entry{
			Seq:      uint64(i + 1),
			Time:     testBase.Add(time.Duration(i) * time.Second),
			Dir:      Direction(i%2 + 1),
			LinkAddr: uint16(10 + i),
			PDU:      payload,
		}
		if err := fw.Write(e); err != nil {
			t.Fatalf("Write %d: %v", i, err)
		}
	}
	if err := fw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	files, err := listRecords(dir, "")
	if err != nil {
		t.Fatalf("listRecords: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("wrote %d files, want 1", len(files))
	}

	hdr, got := readRecords(t, files[0])
	if hdr.Version != fileVersion {
		t.Fatalf("version = %d, want %d", hdr.Version, fileVersion)
	}
	if !hdr.Epoch.Equal(testBase) {
		t.Fatalf("epoch = %s, want %s", hdr.Epoch, testBase)
	}
	if hdr.Proto != "iec104" || hdr.Profile != "IEC 60870-5-104" || hdr.LinkName != "test-link" {
		t.Fatalf("header metadata = %+v", hdr.Metadata)
	}
	if hdr.Fields != iec.IEC104Fields() {
		t.Fatalf("header fields = %+v, want %+v", hdr.Fields, iec.IEC104Fields())
	}
	if len(got) != len(payloads) {
		t.Fatalf("read %d records, want %d", len(got), len(payloads))
	}
	for i, e := range got {
		if e.Seq != uint64(i+1) {
			t.Fatalf("record %d seq = %d", i, e.Seq)
		}
		if !e.Time.Equal(testBase.Add(time.Duration(i) * time.Second)) {
			t.Fatalf("record %d time = %s", i, e.Time)
		}
		if e.Dir != Direction(i%2+1) {
			t.Fatalf("record %d direction = %s", i, e.Dir)
		}
		if e.LinkAddr != uint16(10+i) {
			t.Fatalf("record %d link address = %d", i, e.LinkAddr)
		}
		if string(e.PDU) != string(payloads[i]) {
			t.Fatalf("record %d payload = %v, want %v", i, e.PDU, payloads[i])
		}
	}
}

func TestFileRotationBySize(t *testing.T) {
	const frames = 20
	const maxBytes = 300
	dir := t.TempDir()
	fw := newTestFileWriter(t, FileOptions{Dir: dir, MaxBytes: maxBytes})
	writeFrames(t, fw, frames, []byte{1, 2, 3, 4, 5, 6, 7, 8})

	files, err := listRecords(dir, "")
	if err != nil {
		t.Fatalf("listRecords: %v", err)
	}
	if len(files) < 2 {
		t.Fatalf("size rotation produced %d files, want more than one", len(files))
	}

	var all []Entry
	for _, path := range files {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		_, entries := readRecords(t, path)
		if len(entries) == 0 {
			t.Fatalf("%s holds no record", path)
		}
		// A record is never split, so a file may only exceed the limit when it
		// holds the single record that could not fit anywhere else.
		if info.Size() > maxBytes && len(entries) != 1 {
			t.Fatalf("%s is %d bytes with %d records, limit %d", path, info.Size(), len(entries), maxBytes)
		}
		all = append(all, entries...)
	}
	if len(all) != frames {
		t.Fatalf("rotation lost records: %d of %d readable", len(all), frames)
	}
	for i, e := range all {
		if e.Seq != uint64(i+1) {
			t.Fatalf("record %d has seq %d: rotation reordered the recording", i, e.Seq)
		}
		if len(e.PDU) != 8 {
			t.Fatalf("record %d payload was split across files: %v", i, e.PDU)
		}
	}
}

func TestFileRotationByAge(t *testing.T) {
	dir := t.TempDir()
	fw := newTestFileWriter(t, FileOptions{Dir: dir, MaxAge: time.Second})
	offsets := []time.Duration{0, 500 * time.Millisecond, 1500 * time.Millisecond, 2100 * time.Millisecond}
	for i, offset := range offsets {
		e := Entry{Seq: uint64(i + 1), Time: testBase.Add(offset), Dir: DirOut, PDU: []byte{byte(i)}}
		if err := fw.Write(e); err != nil {
			t.Fatalf("Write %d: %v", i, err)
		}
	}
	if err := fw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	files, err := listRecords(dir, "")
	if err != nil {
		t.Fatalf("listRecords: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("age rotation produced %d files, want 2", len(files))
	}
	hdr, entries := readRecords(t, files[0])
	if len(entries) != 2 || !hdr.Epoch.Equal(testBase) {
		t.Fatalf("first file: %d records, epoch %s", len(entries), hdr.Epoch)
	}
	hdr, entries = readRecords(t, files[1])
	if len(entries) != 2 || !hdr.Epoch.Equal(testBase.Add(1500*time.Millisecond)) {
		t.Fatalf("second file: %d records, epoch %s", len(entries), hdr.Epoch)
	}
	if entries[0].Seq != 3 || entries[1].Seq != 4 {
		t.Fatalf("second file sequences = %d, %d", entries[0].Seq, entries[1].Seq)
	}
}

func TestFileMaxFilesPrunesOldest(t *testing.T) {
	const frames = 40
	dir := t.TempDir()
	fw := newTestFileWriter(t, FileOptions{Dir: dir, MaxBytes: 300, MaxFiles: 2})
	writeFrames(t, fw, frames, []byte{1, 2, 3, 4, 5, 6, 7, 8})

	files, err := listRecords(dir, "")
	if err != nil {
		t.Fatalf("listRecords: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("%d files kept, want 2", len(files))
	}
	_, first := readRecords(t, files[0])
	_, second := readRecords(t, files[1])
	if len(first) == 0 || len(second) == 0 {
		t.Fatal("a kept file holds no record")
	}
	// The retained pair must be the tail of the recording, contiguous.
	if first[len(first)-1].Seq+1 != second[0].Seq {
		t.Fatalf("kept files are not adjacent: %d then %d", first[len(first)-1].Seq, second[0].Seq)
	}
	if second[len(second)-1].Seq != frames {
		t.Fatalf("newest record is %d, want %d", second[len(second)-1].Seq, frames)
	}
}

func TestFileDetectsCorruptRecord(t *testing.T) {
	dir := t.TempDir()
	fw := newTestFileWriter(t, FileOptions{Dir: dir})
	writeFrames(t, fw, 5, []byte{0xaa, 0xbb, 0xcc, 0xdd})

	files, err := listRecords(dir, "")
	if err != nil {
		t.Fatalf("listRecords: %v", err)
	}
	fr, err := OpenFile(files[0])
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	hdrSize := fr.hdr.size
	if err := fr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Flip the second payload octet of the third record.
	at := hdrSize + 2*recordLen(4) + recordHeadLen + 1
	damageRecordFile(t, files[0], func(raw []byte) []byte {
		raw[at] ^= 0xff
		return raw
	})

	fr, err = OpenFile(files[0])
	if err != nil {
		t.Fatalf("OpenFile after damage: %v", err)
	}
	defer func() { _ = fr.Close() }()
	for range 2 {
		if _, err := fr.Next(); err != nil {
			t.Fatalf("Next on a healthy record: %v", err)
		}
	}
	if _, err := fr.Next(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Next = %v, want ErrCorrupt", err)
	}
}

func TestFileDetectsTruncatedTail(t *testing.T) {
	dir := t.TempDir()
	fw := newTestFileWriter(t, FileOptions{Dir: dir})
	writeFrames(t, fw, 3, []byte{0x01, 0x02, 0x03, 0x04})

	files, err := listRecords(dir, "")
	if err != nil {
		t.Fatalf("listRecords: %v", err)
	}
	info, err := os.Stat(files[0])
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if err := os.Truncate(files[0], info.Size()-3); err != nil {
		t.Fatalf("Truncate: %v", err)
	}

	fr, err := OpenFile(files[0])
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	defer func() { _ = fr.Close() }()
	for range 2 {
		if _, err := fr.Next(); err != nil {
			t.Fatalf("Next on a complete record: %v", err)
		}
	}
	if _, err := fr.Next(); !errors.Is(err, ErrTruncated) {
		t.Fatalf("Next = %v, want ErrTruncated", err)
	}
}

func TestFileRejectsForeignFile(t *testing.T) {
	path := t.TempDir() + "/notes.cap"
	if err := os.WriteFile(path, []byte("this is not a capture, it is a note"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := OpenFile(path); !errors.Is(err, ErrNotRecord) {
		t.Fatalf("OpenFile = %v, want ErrNotRecord", err)
	}
}

// TestFileRejectsShortFile covers a file that does not even hold a header, which
// is what a failed creation or a stray temp file looks like.
func TestFileRejectsShortFile(t *testing.T) {
	path := t.TempDir() + "/short.cap"
	if err := os.WriteFile(path, []byte(fileMagic), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := OpenFile(path); !errors.Is(err, ErrNotRecord) {
		t.Fatalf("OpenFile = %v, want ErrNotRecord", err)
	}
}

func TestFileRejectsUnknownVersion(t *testing.T) {
	dir := t.TempDir()
	fw := newTestFileWriter(t, FileOptions{Dir: dir})
	writeFrames(t, fw, 1, []byte{1})

	files, err := listRecords(dir, "")
	if err != nil {
		t.Fatalf("listRecords: %v", err)
	}
	damageRecordFile(t, files[0], func(raw []byte) []byte {
		raw[8] = 99
		return raw
	})
	if _, err := OpenFile(files[0]); !errors.Is(err, ErrVersion) {
		t.Fatalf("OpenFile = %v, want ErrVersion", err)
	}
}

func TestFileIsPrivate(t *testing.T) {
	dir := t.TempDir()
	fw := newTestFileWriter(t, FileOptions{Dir: dir})
	writeFrames(t, fw, 1, []byte{1})
	files, err := listRecords(dir, "")
	if err != nil {
		t.Fatalf("listRecords: %v", err)
	}
	info, err := os.Stat(files[0])
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("file mode = %o, want 600: a record holds control commands", got)
	}
}

func TestFileWriterRejectsBadOptions(t *testing.T) {
	if _, err := NewFileWriter(FileOptions{}); !errors.Is(err, ErrMetadata) {
		t.Fatalf("empty directory = %v, want ErrMetadata", err)
	}
	if _, err := NewFileWriter(FileOptions{Dir: t.TempDir(), Prefix: "../escape"}); !errors.Is(err, ErrMetadata) {
		t.Fatalf("path-like prefix = %v, want ErrMetadata", err)
	}
	fw, err := NewFileWriter(FileOptions{Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewFileWriter: %v", err)
	}
	if err := fw.Start(Metadata{Proto: "iec104"}); err == nil {
		t.Fatal("Start accepted empty field lengths")
	}
	if err := fw.Write(Entry{PDU: make([]byte, MaxPDU+1)}); err == nil {
		t.Fatal("Write accepted an oversize payload")
	}
}

// TestFileWriterOpensNoFileBeforeTheFirstRecord keeps an idle recorder from
// littering the directory with headers.
func TestFileWriterOpensNoFileBeforeTheFirstRecord(t *testing.T) {
	dir := t.TempDir()
	fw := newTestFileWriter(t, FileOptions{Dir: dir})
	files, err := listRecords(dir, "")
	if err != nil {
		t.Fatalf("listRecords: %v", err)
	}
	if len(files) != 0 {
		t.Fatalf("%d files before the first record, want 0", len(files))
	}
	if err := fw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// TestFileMultipleWritersShareADirectory proves the prefix keeps two recordings
// from pruning each other's files.
func TestFileMultipleWritersShareADirectory(t *testing.T) {
	dir := t.TempDir()
	first := newTestFileWriter(t, FileOptions{Dir: dir, Prefix: "a", MaxBytes: 300, MaxFiles: 1})
	second := newTestFileWriter(t, FileOptions{Dir: dir, Prefix: "b", MaxBytes: 300, MaxFiles: 1})
	writeFrames(t, first, 20, []byte{1, 2, 3, 4, 5, 6, 7, 8})
	writeFrames(t, second, 20, []byte{1, 2, 3, 4, 5, 6, 7, 8})

	a, err := listRecords(dir, "a")
	if err != nil {
		t.Fatalf("listRecords(a): %v", err)
	}
	b, err := listRecords(dir, "b")
	if err != nil {
		t.Fatalf("listRecords(b): %v", err)
	}
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("a kept %d files, b kept %d, want 1 each", len(a), len(b))
	}
}
