package capture

import (
	"bytes"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gythialy/go60870/iec"
)

// cloneEntry copies the payload, because ring storage is reused as soon as the
// sink returns.
func cloneEntry(e Entry) Entry {
	e.PDU = append([]byte(nil), e.PDU...)
	return e
}

// collectSink keeps everything it is given.
type collectSink struct {
	mu      sync.Mutex
	entries []Entry
	err     error
	panic   bool
	closed  atomic.Int64
}

func (s *collectSink) Write(e Entry) error {
	if s.panic {
		panic("collectSink: deliberate panic")
	}
	s.mu.Lock()
	s.entries = append(s.entries, cloneEntry(e))
	s.mu.Unlock()
	return s.err
}

func (s *collectSink) Close() error {
	s.closed.Add(1)
	return nil
}

func (s *collectSink) snapshot() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Entry(nil), s.entries...)
}

// blockingSink holds the first Write until it is released, the way a stalled
// disk or terminal would.
type blockingSink struct {
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	entries []Entry
}

func (s *blockingSink) Write(e Entry) error {
	s.once.Do(func() { <-s.release })
	s.mu.Lock()
	s.entries = append(s.entries, cloneEntry(e))
	s.mu.Unlock()
	return nil
}

func (s *blockingSink) Close() error { return nil }

func (s *blockingSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

func TestRecorderDoesNotBlockOnSlowSink(t *testing.T) {
	const capacity, total = 8, 4000
	sink := &blockingSink{release: make(chan struct{})}
	var released sync.Once
	unblock := func() { released.Do(func() { close(sink.release) }) }
	defer unblock()

	rec, err := NewRecorder(Options{Capacity: capacity, Metadata: testMetadata()}, sink)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	if got := rec.Capacity(); got != capacity {
		t.Fatalf("capacity = %d, want %d", got, capacity)
	}

	// The producer side must finish while the only consumer is stuck.
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for range total {
			rec.Record(DirIn, []byte{0x68, 0x04, 0x01, 0x00, 0x00, 0x00})
		}
	}()
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("Record blocked on a stalled sink")
	}

	// The stalled sink never returned from its first Write, so exactly the ring
	// capacity was retained and everything else is accounted as dropped.
	if got := rec.Dropped(); got != total-capacity {
		t.Fatalf("dropped = %d, want %d", got, total-capacity)
	}
	if got := rec.Failed(); got != 0 {
		t.Fatalf("failed = %d, want 0", got)
	}

	unblock()
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if sink.count() == 0 {
		t.Fatal("the sink was released but received nothing")
	}
}

func TestRecorderNilIsDisabled(t *testing.T) {
	var rec *Recorder
	rec.Record(DirIn, []byte{1})
	rec.RecordLink(DirOut, 3, []byte{1})
	if got := rec.Dropped(); got != 0 {
		t.Fatalf("Dropped = %d, want 0", got)
	}
	if got := rec.Failed(); got != 0 {
		t.Fatalf("Failed = %d, want 0", got)
	}
	if got := rec.Capacity(); got != 0 {
		t.Fatalf("Capacity = %d, want 0", got)
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// TestRecorderFanOut proves that a file writer and a trace consumer share one
// ring and see the same records.
func TestRecorderFanOut(t *testing.T) {
	dir := t.TempDir()
	fw, err := NewFileWriter(FileOptions{Dir: dir})
	if err != nil {
		t.Fatalf("NewFileWriter: %v", err)
	}
	var trace bytes.Buffer
	rec, err := NewRecorder(Options{Metadata: testMetadata()}, fw, NewTrace(&trace, TraceOptions{}))
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}

	const frames = 5
	for i := range frames {
		rec.Record(DirIn, []byte{0x68, 0x04, byte(i), 0x00, 0x00, 0x00})
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	p, err := OpenPlayer(PlayerOptions{Path: dir})
	if err != nil {
		t.Fatalf("OpenPlayer: %v", err)
	}
	defer func() { _ = p.Close() }()

	var recorded []Entry
	for {
		e, err := p.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		recorded = append(recorded, e)
	}
	if len(recorded) != frames {
		t.Fatalf("replayed %d records, want %d", len(recorded), frames)
	}
	for i, e := range recorded {
		if e.Seq != uint64(i+1) {
			t.Fatalf("record %d has seq %d", i, e.Seq)
		}
		if e.Dir != DirIn {
			t.Fatalf("record %d has direction %s", i, e.Dir)
		}
		if e.PDU[2] != byte(i) {
			t.Fatalf("record %d payload = %v", i, e.PDU)
		}
	}
	if got := bytes.Count(trace.Bytes(), []byte("\n")); got != frames {
		t.Fatalf("trace printed %d lines, want %d:\n%s", got, frames, trace.String())
	}
}

// TestRecorderRecordLinkOverridesAddress covers multi-link recordings, where the
// frame carries its own link address instead of the session default.
func TestRecorderRecordLinkOverridesAddress(t *testing.T) {
	sink := &collectSink{}
	rec, err := NewRecorder(Options{Capacity: 8, Metadata: testMetadata()}, sink)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	rec.RecordLink(DirOut, 42, []byte{1})
	rec.Record(DirIn, []byte{2})
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	entries := sink.snapshot()
	if len(entries) != 2 {
		t.Fatalf("sink received %d records, want 2", len(entries))
	}
	if entries[0].LinkAddr != 42 {
		t.Fatalf("explicit link address = %d, want 42", entries[0].LinkAddr)
	}
	if entries[1].LinkAddr != testMetadata().LinkAddr {
		t.Fatalf("session link address = %d, want %d", entries[1].LinkAddr, testMetadata().LinkAddr)
	}
}

func TestRecorderDeliversPublishedRecordsOnClose(t *testing.T) {
	sink := &collectSink{}
	rec, err := NewRecorder(Options{Capacity: 256, Metadata: testMetadata()}, sink)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	const frames = 100
	for i := range frames {
		rec.Record(DirOut, []byte{byte(i)})
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := len(sink.snapshot()); got != frames {
		t.Fatalf("sink received %d records, want %d", got, frames)
	}
	if got := rec.Dropped(); got != 0 {
		t.Fatalf("dropped = %d, want 0", got)
	}
	if got := sink.closed.Load(); got != 1 {
		t.Fatalf("sink closed %d times, want 1", got)
	}
}

// TestRecorderWakesParkedConsumer covers the wakeup path: a record published
// while the sink goroutine is asleep must reach the sink without Close, so the
// idle shortcut cannot lose a record.
func TestRecorderWakesParkedConsumer(t *testing.T) {
	sink := &collectSink{}
	rec, err := NewRecorder(Options{Capacity: 64, Metadata: testMetadata()}, sink)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	defer func() {
		if err := rec.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}()

	for i := range 50 {
		rec.Record(DirIn, []byte{byte(i)})
		deadline := time.Now().Add(5 * time.Second)
		for len(sink.snapshot()) < i+1 {
			if time.Now().After(deadline) {
				t.Fatalf("sink stalled at %d of %d records", len(sink.snapshot()), i+1)
			}
			time.Sleep(time.Millisecond)
		}
	}
}

// TestRecorderConcurrentProducersExactlyOnce floods a small ring from several
// goroutines and checks the accounting invariant: every frame is either
// delivered exactly once or counted as dropped, and the delivered sequence
// numbers are contiguous because a dropped frame consumes no position.
func TestRecorderConcurrentProducersExactlyOnce(t *testing.T) {
	const writers, perWriter = 4, 2000
	const total = writers * perWriter

	sink := &collectSink{}
	rec, err := NewRecorder(Options{Capacity: 16, Metadata: testMetadata()}, sink)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range perWriter {
				rec.Record(DirOut, []byte{byte(w), byte(i)})
			}
		}()
	}
	wg.Wait()
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	entries := sink.snapshot()
	dropped := rec.Dropped()
	t.Logf("delivered %d, dropped %d of %d", len(entries), dropped, total)
	if uint64(len(entries))+dropped != total {
		t.Fatalf("delivered %d + dropped %d != %d attempted frames", len(entries), dropped, total)
	}
	for i, e := range entries {
		if e.Seq != uint64(i+1) {
			t.Fatalf("record %d has seq %d: sequence numbers must be contiguous", i, e.Seq)
		}
		if len(e.PDU) != 2 {
			t.Fatalf("record %d payload = %v", i, e.PDU)
		}
	}
}

func TestRecorderCountsSinkErrors(t *testing.T) {
	sink := &collectSink{err: errors.New("disk full")}
	var reported atomic.Int64
	rec, err := NewRecorder(Options{
		Capacity: 64,
		Metadata: testMetadata(),
		OnError:  func(error) { reported.Add(1) },
	}, sink)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	const frames = 10
	for i := range frames {
		rec.Record(DirIn, []byte{byte(i)})
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := rec.Failed(); got != frames {
		t.Fatalf("failed = %d, want %d", got, frames)
	}
	if got := rec.Dropped(); got != 0 {
		t.Fatalf("dropped = %d, want 0: a sink error is not an overflow", got)
	}
	if got := reported.Load(); got != frames {
		t.Fatalf("OnError called %d times, want %d", got, frames)
	}
}

func TestRecorderSurvivesSinkPanic(t *testing.T) {
	bad := &collectSink{panic: true}
	good := &collectSink{}
	rec, err := NewRecorder(Options{Capacity: 64, Metadata: testMetadata()}, bad, good)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	const frames = 10
	for i := range frames {
		rec.Record(DirIn, []byte{byte(i)})
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := rec.Failed(); got != frames {
		t.Fatalf("failed = %d, want %d: a panicking sink is counted per record", got, frames)
	}
	if got := len(good.snapshot()); got != frames {
		t.Fatalf("the healthy sink received %d records, want %d", got, frames)
	}
}

func TestRecorderCloseIsIdempotent(t *testing.T) {
	sink := &collectSink{}
	rec, err := NewRecorder(Options{Metadata: testMetadata()}, sink)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if got := sink.closed.Load(); got != 1 {
		t.Fatalf("sink closed %d times, want 1", got)
	}
	// Recording after Close is a no-op rather than a panic.
	rec.Record(DirIn, []byte{1})
	if got := rec.Dropped(); got != 0 {
		t.Fatalf("dropped = %d, want 0", got)
	}
}

func TestRecorderRejectsFailingStarter(t *testing.T) {
	sink := &starterSink{err: errors.New("cannot open")}
	if _, err := NewRecorder(Options{Metadata: testMetadata()}, sink); err == nil {
		t.Fatal("NewRecorder accepted a sink whose Start failed")
	}
	if got := sink.closed.Load(); got != 1 {
		t.Fatalf("sink closed %d times, want 1", got)
	}
}

// starterSink reports the metadata it was started with.
type starterSink struct {
	collectSink
	md   Metadata
	err  error
	seen atomic.Bool
}

func (s *starterSink) Start(md Metadata) error {
	s.seen.Store(true)
	s.md = md
	return s.err
}

func TestRecorderPassesMetadataToStarter(t *testing.T) {
	sink := &starterSink{}
	md := testMetadata()
	md.Proto = "iec101"
	rec, err := NewRecorder(Options{Metadata: md}, sink)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !sink.seen.Load() {
		t.Fatal("Start was not called")
	}
	if sink.md.Proto != "iec101" || sink.md.Fields != md.Fields {
		t.Fatalf("Start received %+v, want %+v", sink.md, md)
	}
}

func TestRecorderWithoutSinksDropsEverything(t *testing.T) {
	rec, err := NewRecorder(Options{Capacity: 16, Metadata: testMetadata()})
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	for range 5 {
		rec.Record(DirIn, []byte{1})
	}
	if got := rec.Dropped(); got != 5 {
		t.Fatalf("dropped = %d, want 5", got)
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestDirectionAndFlags(t *testing.T) {
	for _, tc := range []struct {
		dir  Direction
		want string
	}{{DirIn, "in"}, {DirOut, "out"}, {Direction(0), "dir(0)"}, {Direction(9), "dir(9)"}} {
		if got := tc.dir.String(); got != tc.want {
			t.Fatalf("Direction(%d).String() = %q, want %q", uint8(tc.dir), got, tc.want)
		}
	}
	if !DirIn.Valid() || !DirOut.Valid() || Direction(0).Valid() {
		t.Fatal("Valid misreports a direction")
	}
	if got := Flags(0).String(); got != "ok" {
		t.Fatalf("Flags(0).String() = %q, want \"ok\"", got)
	}
	if got := FlagTruncated.String(); got != "truncated" {
		t.Fatalf("FlagTruncated.String() = %q", got)
	}
	if got := Flags(0x80).String(); got != "flags(128)" {
		t.Fatalf("Flags(0x80).String() = %q", got)
	}
}

// testMetadata is the recording metadata used across the tests.
func testMetadata() Metadata {
	return Metadata{
		Proto:    "iec104",
		Profile:  "IEC 60870-5-104",
		LinkName: "test-link",
		LinkAddr: 1,
		Fields:   iec.IEC104Fields(),
	}
}

// discardSink drops every record without allocating, so the benchmark measures
// the tap and not the sink.
type discardSink struct{}

func (discardSink) Write(Entry) error { return nil }
func (discardSink) Close() error      { return nil }

// BenchmarkRecorder measures the tap itself: one memcpy and one compare-and-swap
// into preallocated storage.
func BenchmarkRecorder(b *testing.B) {
	rec, err := NewRecorder(Options{Capacity: DefaultCapacity, Metadata: testMetadata()}, discardSink{})
	if err != nil {
		b.Fatalf("NewRecorder: %v", err)
	}
	defer func() { _ = rec.Close() }()

	pdu := []byte{0x68, 0x0e, 0x02, 0x00, 0x00, 0x00, 0x01, 0x01, 0x03, 0x00, 0x01, 0x00, 0x05, 0x00, 0x01}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		rec.Record(DirIn, pdu)
	}
}

// BenchmarkRecorderDisabled is the cost of the nil check that the link pays when
// recording is off.
func BenchmarkRecorderDisabled(b *testing.B) {
	var rec *Recorder
	pdu := []byte{0x68, 0x04, 0x01, 0x00, 0x00, 0x00}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		rec.Record(DirIn, pdu)
	}
}
