package capture

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gythialy/g60870/iec"
)

// Record file format, version 1.
//
//	header   magic "IECCAP70" | version u16 | header length u16 | epoch i64 |
//	         link address u16 | COT len u8 | CA len u8 | IOA len u8 |
//	         FT1.2 link address len u8 | link name, protocol and profile
//	         (u8 length + bytes each) | CRC32
//	record   seq u64 | unix nanoseconds i64 | direction u8 | flags u8 |
//	         link address u16 | payload length u16 | payload | CRC32
//
// Everything is little-endian and both checksums cover everything before them,
// so a damaged header is distinguishable from a damaged record and a record cut
// short by the end of the file is reported as truncated instead of as garbage.
// Files are append-only: a reader never has to rewrite one.
const (
	fileMagic   = "IECCAP70"
	fileVersion = 1
	// headerFixedLen covers everything up to and including the FT1.2 link
	// address width; the three length-prefixed strings follow it.
	headerFixedLen = 8 + 2 + 2 + 8 + 2 + 1 + 1 + 1 + 1
	recordHeadLen  = 8 + 8 + 1 + 1 + 2 + 2
	recordCRCLen   = 4
	maxStringLen   = 255
	recordSuffix   = ".cap"
	nameLayout     = "20060102T150405.000000000"
	defaultPrefix  = "capture"
)

// recordLen is the on-disk size of a record carrying a payload of n octets.
func recordLen(n int) int { return recordHeadLen + n + recordCRCLen }

// Header identifies one record file: the format version, when it was started and
// the metadata that makes the payloads decodable without external knowledge.
type Header struct {
	// Version is the format version, currently 1.
	Version uint16
	// Epoch is when the file was started.
	Epoch time.Time
	// Metadata describes the recording session.
	Metadata

	size int // encoded header length in bytes
}

// appendTo appends the encoded header, including its checksum, to dst.
func (h Header) appendTo(dst []byte) ([]byte, error) {
	if err := h.Fields.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMetadata, err)
	}
	for _, s := range []struct {
		name, value string
	}{
		{"link name", h.LinkName},
		{"protocol", h.Proto},
		{"profile", h.Profile},
	} {
		if len(s.value) > maxStringLen {
			return nil, fmt.Errorf("%w: %s longer than %d bytes", ErrMetadata, s.name, maxStringLen)
		}
	}
	start := len(dst)
	total := headerFixedLen + 3 + len(h.LinkName) + len(h.Proto) + len(h.Profile) + recordCRCLen

	dst = append(dst, fileMagic...)
	dst = binary.LittleEndian.AppendUint16(dst, h.Version)
	dst = binary.LittleEndian.AppendUint16(dst, uint16(total))
	dst = binary.LittleEndian.AppendUint64(dst, uint64(h.Epoch.UnixNano()))
	dst = binary.LittleEndian.AppendUint16(dst, h.LinkAddr)
	dst = append(dst, uint8(h.Fields.COT), uint8(h.Fields.CA), uint8(h.Fields.IOA), uint8(h.LinkAddrLen))
	dst = append(dst, uint8(len(h.LinkName)))
	dst = append(dst, h.LinkName...)
	dst = append(dst, uint8(len(h.Proto)))
	dst = append(dst, h.Proto...)
	dst = append(dst, uint8(len(h.Profile)))
	dst = append(dst, h.Profile...)
	dst = binary.LittleEndian.AppendUint32(dst, crc32.ChecksumIEEE(dst[start:]))
	return dst, nil
}

// readHeader decodes a header from br.
func readHeader(br *bufio.Reader) (Header, error) {
	var h Header
	head := make([]byte, headerFixedLen)
	if _, err := io.ReadFull(br, head); err != nil {
		return h, corruptHeader(err)
	}
	if string(head[:8]) != fileMagic {
		return h, ErrNotRecord
	}
	h.Version = binary.LittleEndian.Uint16(head[8:])
	if h.Version != fileVersion {
		return h, fmt.Errorf("%w: %d", ErrVersion, h.Version)
	}
	total := int(binary.LittleEndian.Uint16(head[10:]))
	if total < headerFixedLen+recordCRCLen {
		return h, fmt.Errorf("%w: header length %d", ErrCorrupt, total)
	}
	h.Epoch = time.Unix(0, int64(binary.LittleEndian.Uint64(head[12:]))).UTC()
	h.LinkAddr = binary.LittleEndian.Uint16(head[20:])
	h.Fields = fieldLengths(head[22], head[23], head[24])
	h.LinkAddrLen = int(head[25])
	if err := h.Fields.Validate(); err != nil {
		return Header{}, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}

	rest := make([]byte, total-headerFixedLen)
	if _, err := io.ReadFull(br, rest); err != nil {
		return Header{}, corruptHeader(err)
	}
	want := binary.LittleEndian.Uint32(rest[len(rest)-recordCRCLen:])
	crc := crc32.ChecksumIEEE(head)
	crc = crc32.Update(crc, crc32.IEEETable, rest[:len(rest)-recordCRCLen])
	if crc != want {
		return Header{}, fmt.Errorf("%w: header checksum %08x, want %08x", ErrCorrupt, crc, want)
	}

	body := rest[:len(rest)-recordCRCLen]
	var err error
	if h.LinkName, body, err = takeString(body); err != nil {
		return Header{}, err
	}
	if h.Proto, body, err = takeString(body); err != nil {
		return Header{}, err
	}
	if h.Profile, body, err = takeString(body); err != nil {
		return Header{}, err
	}
	if len(body) != 0 {
		return Header{}, fmt.Errorf("%w: %d trailing header bytes", ErrCorrupt, len(body))
	}
	h.size = total
	return h, nil
}

// corruptHeader classifies a read failure of the fixed header prefix.
func corruptHeader(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrNotRecord
	}
	return fmt.Errorf("capture: read header: %w", err)
}

// takeString splits one u8-length-prefixed string off the front of b.
func takeString(b []byte) (string, []byte, error) {
	if len(b) == 0 {
		return "", nil, fmt.Errorf("%w: header string length missing", ErrCorrupt)
	}
	n := int(b[0])
	if n > len(b)-1 {
		return "", nil, fmt.Errorf("%w: string length %d of %d bytes", ErrCorrupt, n, len(b)-1)
	}
	return string(b[1 : 1+n]), b[1+n:], nil
}

// fieldLengths rebuilds the ASDU header widths from their octet forms.
func fieldLengths(cot, ca, ioa uint8) (fl iec.FieldLengths) {
	fl.COT, fl.CA, fl.IOA = int(cot), int(ca), int(ioa)
	return fl
}

// FileOptions configures a FileWriter.
type FileOptions struct {
	// Dir is the directory that holds the record files. It is created on the
	// first record.
	Dir string
	// Prefix names the files prefix-<UTC timestamp>-<n>.cap. It must be a plain
	// name: no path separator and no glob metacharacter. Empty means "capture".
	Prefix string
	// MaxBytes rotates before a record would push the current file past this
	// size. A record is never split across files. Zero disables size rotation.
	MaxBytes int64
	// MaxAge rotates once the record time is this far past the time the file was
	// started. Zero disables time rotation.
	MaxAge time.Duration
	// MaxFiles deletes the oldest files sharing this prefix once a rotation
	// leaves more than this count. Zero keeps everything.
	MaxFiles int
	// Sync fsyncs on rotation and on Close. Recording is not a durability path
	// for the protocol, so this is off by default.
	Sync bool
	// Mode is the file permission; zero means 0600, because a record file holds
	// control commands.
	Mode os.FileMode
}

// FileWriter is a Sink that appends records to a self-describing file and
// rotates it by size and age.
type FileWriter struct {
	opts FileOptions

	md     Metadata
	file   *os.File
	bw     *bufio.Writer
	opened time.Time
	size   int64
	count  int
	serial int
	closed bool

	hdr []byte
	rec []byte
}

// NewFileWriter returns a sink that writes into opts.Dir. Nothing touches the
// disk until the first record arrives.
func NewFileWriter(opts FileOptions) (*FileWriter, error) {
	if opts.Dir == "" {
		return nil, fmt.Errorf("%w: record directory is empty", ErrMetadata)
	}
	if opts.Prefix == "" {
		opts.Prefix = defaultPrefix
	}
	if strings.ContainsAny(opts.Prefix, `/\*?[]`) {
		return nil, fmt.Errorf("%w: prefix %q is not a plain name", ErrMetadata, opts.Prefix)
	}
	if opts.Mode == 0 {
		opts.Mode = 0o600
	}
	return &FileWriter{opts: opts}, nil
}

// Start records the session metadata for the file header.
func (f *FileWriter) Start(md Metadata) error {
	if err := md.Fields.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrMetadata, err)
	}
	f.md = md
	return nil
}

// Write appends one record, rotating first when size or age asks for it.
func (f *FileWriter) Write(e Entry) error {
	if f.closed {
		return ErrClosed
	}
	if len(e.PDU) > MaxPDU {
		return fmt.Errorf("capture: record %d: payload of %d octets exceeds %d", e.Seq, len(e.PDU), MaxPDU)
	}
	if f.file == nil || f.rotates(e) {
		if err := f.open(e.Time); err != nil {
			return err
		}
	}
	rec := f.encode(e)
	if _, err := f.bw.Write(rec); err != nil {
		return fmt.Errorf("capture: write %s: %w", f.path(), err)
	}
	f.size += int64(len(rec))
	f.count++
	return nil
}

// Close flushes the current file. It is safe to call more than once; a record
// written after Close is rejected with ErrClosed instead of opening a new file.
func (f *FileWriter) Close() error {
	f.closed = true
	return f.closeFile()
}

// rotates reports whether the next record starts a new file.
func (f *FileWriter) rotates(e Entry) bool {
	if f.count == 0 {
		return false // every file holds at least one record
	}
	if f.opts.MaxBytes > 0 && f.size+int64(recordLen(len(e.PDU))) > f.opts.MaxBytes {
		return true
	}
	return f.opts.MaxAge > 0 && !e.Time.Before(f.opened.Add(f.opts.MaxAge))
}

// open finishes the current file and starts the next one.
func (f *FileWriter) open(now time.Time) error {
	if err := f.closeFile(); err != nil {
		return err
	}
	if err := os.MkdirAll(f.opts.Dir, 0o750); err != nil {
		return fmt.Errorf("capture: create %s: %w", f.opts.Dir, err)
	}
	f.hdr = f.hdr[:0]
	hdr, err := Header{Version: fileVersion, Epoch: now.UTC(), Metadata: f.md}.appendTo(f.hdr)
	if err != nil {
		return err
	}
	f.hdr = hdr

	file, err := f.create(now)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(file, 64<<10)
	if _, err := bw.Write(f.hdr); err != nil {
		_ = file.Close()
		return fmt.Errorf("capture: write %s: %w", file.Name(), err)
	}
	f.file, f.bw = file, bw
	f.opened, f.size, f.count = now, int64(len(f.hdr)), 0
	return f.prune()
}

// create reserves a new file name, bumping the serial on the unlikely collision
// of two files in the same nanosecond.
func (f *FileWriter) create(now time.Time) (*os.File, error) {
	for range 1000 {
		f.serial++
		name := fmt.Sprintf("%s-%s-%04d%s", f.opts.Prefix, now.UTC().Format(nameLayout), f.serial, recordSuffix)
		path := filepath.Join(f.opts.Dir, name)
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, f.opts.Mode) // #nosec G304 -- path is built here
		if err == nil {
			return file, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("capture: create %s: %w", path, err)
		}
	}
	return nil, fmt.Errorf("capture: cannot find a free file name for %s at %s", f.opts.Prefix, now.UTC().Format(nameLayout))
}

// closeFile flushes, optionally syncs and closes the current file.
func (f *FileWriter) closeFile() error {
	if f.file == nil {
		return nil
	}
	file, bw := f.file, f.bw
	f.file, f.bw = nil, nil
	var err error
	if ferr := bw.Flush(); ferr != nil {
		err = fmt.Errorf("capture: flush %s: %w", file.Name(), ferr)
	}
	if f.opts.Sync {
		if serr := file.Sync(); serr != nil {
			err = errors.Join(err, fmt.Errorf("capture: sync %s: %w", file.Name(), serr))
		}
	}
	if cerr := file.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("capture: close %s: %w", file.Name(), cerr))
	}
	return err
}

// prune keeps at most MaxFiles record files, deleting the oldest first.
func (f *FileWriter) prune() error {
	if f.opts.MaxFiles <= 0 {
		return nil
	}
	files, err := listRecords(f.opts.Dir, f.opts.Prefix)
	if err != nil {
		return err
	}
	for _, path := range files[:max(0, len(files)-f.opts.MaxFiles)] {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("capture: remove %s: %w", path, err)
		}
	}
	return nil
}

// encode builds the record frame in the writer's scratch buffer.
func (f *FileWriter) encode(e Entry) []byte {
	b := f.rec[:0]
	b = binary.LittleEndian.AppendUint64(b, e.Seq)
	b = binary.LittleEndian.AppendUint64(b, uint64(e.Time.UnixNano()))
	b = append(b, uint8(e.Dir), uint8(e.Flags))
	b = binary.LittleEndian.AppendUint16(b, e.LinkAddr)
	b = binary.LittleEndian.AppendUint16(b, uint16(len(e.PDU)))
	b = append(b, e.PDU...)
	b = binary.LittleEndian.AppendUint32(b, crc32.ChecksumIEEE(b))
	f.rec = b
	return b
}

// path names the current file for error messages.
func (f *FileWriter) path() string {
	if f.file == nil {
		return f.opts.Dir
	}
	return f.file.Name()
}

// listRecords returns the record files in dir written with prefix, oldest first.
// An empty prefix matches every record file.
func listRecords(dir, prefix string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("capture: read %s: %w", dir, err)
	}
	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, recordSuffix) {
			continue
		}
		if prefix != "" && !strings.HasPrefix(name, prefix+"-") {
			continue
		}
		paths = append(paths, filepath.Join(dir, name))
	}
	slices.Sort(paths)
	return paths, nil
}

// FileReader reads records from one record file.
type FileReader struct {
	// Filter skips records that do not match. Nil reads everything.
	Filter *Filter

	path string
	file *os.File
	br   *bufio.Reader
	hdr  Header
	off  int64
	buf  []byte
}

// OpenFile opens one record file and reads its header.
func OpenFile(path string) (*FileReader, error) {
	file, err := os.Open(path) // #nosec G304 -- the path is the caller's choice
	if err != nil {
		return nil, fmt.Errorf("capture: open %s: %w", path, err)
	}
	r := &FileReader{path: path, file: file, br: bufio.NewReaderSize(file, 64<<10)}
	hdr, err := readHeader(r.br)
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	r.hdr, r.off = hdr, int64(hdr.size)
	return r, nil
}

// Header reports the file header.
func (r *FileReader) Header() Header { return r.hdr }

// Path reports the file name.
func (r *FileReader) Path() string { return r.path }

// Next returns the next record, or io.EOF at the end of the file. The PDU of the
// returned entry belongs to the caller.
func (r *FileReader) Next() (Entry, error) {
	for {
		e, err := r.next()
		if err != nil {
			return Entry{}, err
		}
		if r.Filter.Match(e.PDU) {
			return e, nil
		}
	}
}

func (r *FileReader) next() (Entry, error) {
	var head [recordHeadLen]byte
	if err := r.readFull(head[:]); err != nil {
		return Entry{}, err
	}
	n := int(binary.LittleEndian.Uint16(head[20:]))
	if n > MaxPDU {
		return Entry{}, fmt.Errorf("%w: %s: offset %d: payload length %d", ErrCorrupt, r.path, r.off, n)
	}
	if cap(r.buf) < n+recordCRCLen {
		r.buf = make([]byte, n+recordCRCLen)
	}
	body := r.buf[:n+recordCRCLen]
	if err := r.readFull(body); err != nil {
		return Entry{}, err
	}
	crc := crc32.ChecksumIEEE(head[:])
	crc = crc32.Update(crc, crc32.IEEETable, body[:n])
	if want := binary.LittleEndian.Uint32(body[n:]); crc != want {
		return Entry{}, fmt.Errorf("%w: %s: offset %d: checksum %08x, want %08x",
			ErrCorrupt, r.path, r.off, crc, want)
	}

	e := Entry{
		Seq:      binary.LittleEndian.Uint64(head[0:]),
		Time:     time.Unix(0, int64(binary.LittleEndian.Uint64(head[8:]))).UTC(),
		Dir:      Direction(head[16]),
		Flags:    Flags(head[17]),
		LinkAddr: binary.LittleEndian.Uint16(head[18:]),
		PDU:      make([]byte, n),
	}
	copy(e.PDU, body[:n])
	r.off += int64(recordLen(n))
	return e, nil
}

// Close releases the file.
func (r *FileReader) Close() error { return r.file.Close() }

// readFull reads exactly b, mapping a short read to a truncated-record error.
func (r *FileReader) readFull(b []byte) error {
	n, err := io.ReadFull(r.br, b)
	switch {
	case err == nil:
		return nil
	case n == 0 && errors.Is(err, io.EOF):
		return io.EOF
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return fmt.Errorf("%w: %s: offset %d", ErrTruncated, r.path, r.off)
	default:
		return fmt.Errorf("capture: read %s: %w", r.path, err)
	}
}

// RecorderFromDir is a convenience that builds a Recorder writing into dir.
// It uses the IEC 104 field widths by default.
func RecorderFromDir(dir string) *Recorder {
	fw, err := NewFileWriter(FileOptions{Dir: dir})
	if err != nil {
		return nil
	}
	r, err := NewRecorder(Options{Metadata: Metadata{
		Proto:   "iec104",
		Profile: "IEC 60870-5-104",
		Fields:  iec.IEC104Fields(),
	}}, fw)
	if err != nil {
		_ = fw.Close()
		return nil
	}
	return r
}
