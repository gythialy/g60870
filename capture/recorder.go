package capture

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultCapacity is the ring size used when Options.Capacity is zero: 1024
// preallocated frames of at most 255 bytes, about 330 KB per recorder.
const DefaultCapacity = 1024

// Options configures a Recorder.
type Options struct {
	// Capacity is the number of frames the ring holds, rounded up to a power of
	// two. Zero means DefaultCapacity. It bounds the memory a burst costs.
	Capacity int
	// Metadata is written into the file header and handed to every sink that
	// implements Starter.
	Metadata Metadata
	// Filter drops frames before they reach the ring. Nil records everything.
	Filter *Filter
	// OnError receives sink failures from the sink goroutine. A sink error loses
	// that frame only: it is counted, never returned to the caller of Record and
	// never allowed to fail the link.
	OnError func(error)
}

// Sink drains records from a Recorder.
//
// Write is called from one goroutine per sink, in sequence order. It may block
// for as long as it likes: the recorder never waits for it, the ring simply
// overflows and the drop counter grows. The Entry and its PDU alias ring storage
// that is reused as soon as Write returns, so keeping the bytes means copying
// them.
//
// Close must not need Write to return: Recorder.Close waits for the drain
// goroutine, so a sink stuck in Write holds shutdown up for as long as it is
// stuck.
type Sink interface {
	// Write consumes one record.
	Write(e Entry) error
	// Close releases resources. It is called once, after the last Write.
	Close() error
}

// Starter is an optional Sink interface for sinks that need the recording
// metadata. The recorder calls Start before the first Write and fails
// construction if it returns an error.
type Starter interface {
	// Start receives the session metadata.
	Start(md Metadata) error
}

// Recorder is the non-blocking tap between the link layer and its sinks.
//
// A nil *Recorder is a valid, disabled recorder: every method tolerates a nil
// receiver, so enabling recording is a matter of constructing one.
type Recorder struct {
	opts  Options
	ring  *ring
	sinks []Sink

	done   chan struct{}
	wg     sync.WaitGroup
	closed atomic.Bool

	failed atomic.Uint64
	once   sync.Once
	err    error
}

// NewRecorder starts one drain goroutine per sink. With no sink every frame is
// counted as dropped, because there is no reader to retain it for.
func NewRecorder(opts Options, sinks ...Sink) (*Recorder, error) {
	if opts.Capacity <= 0 {
		opts.Capacity = DefaultCapacity
	}
	r := &Recorder{
		opts:  opts,
		ring:  newRing(opts.Capacity, len(sinks)),
		sinks: sinks,
		done:  make(chan struct{}),
	}
	for i, s := range sinks {
		st, ok := s.(Starter)
		if !ok {
			continue
		}
		if err := st.Start(opts.Metadata); err != nil {
			// Nothing is running yet: close every sink that may already hold
			// resources, the failing one included.
			for _, opened := range sinks[:i+1] {
				_ = opened.Close()
			}
			return nil, fmt.Errorf("capture: start sink: %w", err)
		}
	}
	for i, s := range sinks {
		r.wg.Go(func() { r.drain(s, r.ring.cursors[i]) })
	}
	return r, nil
}

// Record publishes one frame using the session link address. It never blocks and
// never allocates.
func (r *Recorder) Record(dir Direction, pdu []byte) {
	if r == nil {
		return
	}
	r.publish(dir, r.opts.Metadata.LinkAddr, pdu)
}

// RecordLink publishes one frame with an explicit link address, for recordings
// that carry several links through one recorder.
func (r *Recorder) RecordLink(dir Direction, linkAddr uint16, pdu []byte) {
	if r == nil {
		return
	}
	r.publish(dir, linkAddr, pdu)
}

func (r *Recorder) publish(dir Direction, linkAddr uint16, pdu []byte) {
	if r.closed.Load() {
		return
	}
	if !r.opts.Filter.Match(pdu) {
		return
	}
	r.ring.publish(Entry{Time: time.Now(), Dir: dir, LinkAddr: linkAddr}, pdu)
}

// Dropped reports how many frames were lost because the slowest sink had not
// consumed far enough. The count is exact: it only ever moves when a frame was
// discarded before it reached the ring.
func (r *Recorder) Dropped() uint64 {
	if r == nil {
		return 0
	}
	return r.ring.dropped.Load()
}

// Failed reports how many frames were lost because a sink returned an error,
// for example when the disk filled up.
func (r *Recorder) Failed() uint64 {
	if r == nil {
		return 0
	}
	return r.failed.Load()
}

// Capacity reports the ring size in frames, after rounding.
func (r *Recorder) Capacity() int {
	if r == nil {
		return 0
	}
	return len(r.ring.slots)
}

// Close stops the sinks and waits for the drain goroutines. Records already
// published are delivered before the sinks are closed; a frame a producer is
// still copying when Close runs is abandoned. Close is idempotent.
func (r *Recorder) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.closed.Store(true)
		close(r.done)
		r.wg.Wait()
		for _, s := range r.sinks {
			if err := s.Close(); err != nil {
				r.err = errors.Join(r.err, err)
			}
		}
	})
	return r.err
}

// drain delivers records to one sink until the recorder closes.
func (r *Recorder) drain(s Sink, c *cursor) {
	for {
		e, ok := r.ring.next(c)
		if !ok {
			if !r.wait(c) {
				// Deliver what is already published and give up on producers
				// that are still copying.
				r.drainTail(s, c)
				return
			}
			continue
		}
		r.deliver(s, c, e)
	}
}

// wait parks the cursor until a record arrives or the recorder closes. It
// announces that it is idle and then re-checks for data, so a producer that
// skipped the wakeup because it saw a busy reader cannot lose a record: either
// the producer observes the idle flag and sends, or the re-check sees the
// published slot.
func (r *Recorder) wait(c *cursor) bool {
	c.idle.Store(true)
	if _, ok := r.ring.tryNext(c); ok {
		c.idle.Store(false)
		return true
	}
	select {
	case <-c.notify:
	case <-r.done:
		c.idle.Store(false)
		return false
	}
	c.idle.Store(false)
	return true
}

// drainTail hands the remaining published records to the sink at shutdown.
func (r *Recorder) drainTail(s Sink, c *cursor) {
	for {
		e, ok := r.ring.tryNext(c)
		if !ok {
			return
		}
		r.deliver(s, c, e)
	}
}

// deliver writes one record and releases its slot, whatever the sink does.
func (r *Recorder) deliver(s Sink, c *cursor, e Entry) {
	defer r.ring.commit(c)
	if err := r.call(s, e); err != nil {
		r.failed.Add(1)
		if r.opts.OnError != nil {
			r.opts.OnError(err)
		}
	}
}

// call runs one Write, turning a sink panic into an error so a single broken
// sink cannot take the recorder down with it.
func (r *Recorder) call(s Sink, e Entry) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("capture: sink panic: %v", p)
		}
	}()
	return s.Write(e)
}
