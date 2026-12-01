package capture

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
)

// PlayerOptions configures a Player.
type PlayerOptions struct {
	// Path is a record file or a directory of rotated record files. In a
	// directory every file whose name ends in ".cap" is played, in name order,
	// which is chronological for the names this package writes.
	Path string
	// Buffer is the Stream channel capacity; zero means 64.
	Buffer int
	// Filter skips records that do not match. Nil replays everything.
	Filter *Filter
}

// Player replays records in sequence order from a file or a directory of rotated
// files.
//
// A Player is not safe for concurrent use: Next and Stream both consume it. Use
// Err to read the error that ended a Stream.
type Player struct {
	opts  PlayerOptions
	files []string
	next  int
	cur   *FileReader
	hdr   Header
	last  uint64

	mu  sync.Mutex
	err error
}

// OpenPlayer opens the replay path and reads the header of its first file.
func OpenPlayer(opts PlayerOptions) (*Player, error) {
	if opts.Buffer <= 0 {
		opts.Buffer = 64
	}
	info, err := os.Stat(opts.Path)
	if err != nil {
		return nil, fmt.Errorf("capture: replay path: %w", err)
	}
	p := &Player{opts: opts}
	if info.IsDir() {
		if p.files, err = listRecords(opts.Path, ""); err != nil {
			return nil, err
		}
	} else {
		p.files = []string{opts.Path}
	}
	if len(p.files) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNoRecords, opts.Path)
	}
	if err := p.advance(); err != nil {
		return nil, err
	}
	return p, nil
}

// Header reports the header of the first file, which identifies the whole
// recording.
func (p *Player) Header() Header { return p.hdr }

// Files reports the files that will be played, in order.
func (p *Player) Files() []string { return append([]string(nil), p.files...) }

// Next returns the next record in sequence order, or io.EOF when the recording
// ends. A damaged record ends the replay with ErrCorrupt, ErrTruncated or
// ErrOutOfOrder.
func (p *Player) Next() (Entry, error) {
	for {
		if p.cur == nil {
			if err := p.advance(); err != nil {
				return Entry{}, err
			}
		}
		e, err := p.cur.Next()
		if errors.Is(err, io.EOF) {
			if cerr := p.cur.Close(); cerr != nil {
				return Entry{}, cerr
			}
			p.cur = nil
			continue
		}
		if err != nil {
			return Entry{}, err
		}
		if e.Seq <= p.last {
			return Entry{}, fmt.Errorf("%w: %s: sequence %d after %d", ErrOutOfOrder, p.cur.Path(), e.Seq, p.last)
		}
		p.last = e.Seq
		if !p.opts.Filter.Match(e.PDU) {
			continue
		}
		return e, nil
	}
}

// Stream yields records on the returned channel until the recording ends or ctx
// is cancelled. The channel is closed before the final error becomes available
// from Err.
func (p *Player) Stream(ctx context.Context) <-chan Entry {
	out := make(chan Entry, p.opts.Buffer)
	go func() {
		defer close(out)
		for {
			if err := ctx.Err(); err != nil {
				p.setErr(err)
				return
			}
			e, err := p.Next()
			if err != nil {
				if !errors.Is(err, io.EOF) {
					p.setErr(err)
				}
				return
			}
			select {
			case out <- e:
			case <-ctx.Done():
				p.setErr(ctx.Err())
				return
			}
		}
	}()
	return out
}

// Err reports why a Stream ended: nil for a complete replay, context.Canceled or
// context.DeadlineExceeded for a cancelled one, or a record error.
func (p *Player) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// Close releases the file currently being read.
func (p *Player) Close() error {
	if p.cur == nil {
		return nil
	}
	cur := p.cur
	p.cur = nil
	return cur.Close()
}

// advance moves to the next file and checks that it belongs to the same
// recording.
func (p *Player) advance() error {
	if p.next >= len(p.files) {
		return io.EOF
	}
	path := p.files[p.next]
	fr, err := OpenFile(path)
	if err != nil {
		return err
	}
	hdr := fr.Header()
	if err := p.checkHeader(hdr); err != nil {
		_ = fr.Close()
		return err
	}
	p.next++
	p.cur = fr
	return nil
}

// checkHeader rejects a file whose metadata does not match the recording, which
// is what mixing two dumps in one directory looks like.
func (p *Player) checkHeader(hdr Header) error {
	if p.hdr.Version == 0 {
		p.hdr = hdr
		return nil
	}
	if hdr.Proto != p.hdr.Proto || hdr.Profile != p.hdr.Profile || hdr.Fields != p.hdr.Fields {
		return fmt.Errorf("%w: %s holds %s with fields %d/%d/%d, the recording is %s with fields %d/%d/%d",
			ErrMetadata, hdr.LinkName, hdr.Proto,
			hdr.Fields.COT, hdr.Fields.CA, hdr.Fields.IOA,
			p.hdr.Proto, p.hdr.Fields.COT, p.hdr.Fields.CA, p.hdr.Fields.IOA)
	}
	return nil
}

func (p *Player) setErr(err error) {
	p.mu.Lock()
	p.err = err
	p.mu.Unlock()
}
