// Command capture records a short IEC 60870-5-104 session into a temporary
// directory and replays the file through the trace renderer. Everything runs in
// this process on loopback; the directory is removed on exit.
//
//	go run ./examples/capture
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/gythialy/go60870/apci"
	"github.com/gythialy/go60870/capture"
	"github.com/gythialy/go60870/iec"
	"github.com/gythialy/go60870/station"
)

const (
	// ca is the common address the outstation answers.
	ca uint16 = 1
	// preview is how many replayed records are rendered in full.
	preview = 8
)

var fields = iec.IEC104Fields()

func main() {
	if err := run(context.Background(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "capture:", err)
		os.Exit(1)
	}
}

// run records one session and replays what it wrote.
func run(parent context.Context, out io.Writer) error {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()

	dir, err := os.MkdirTemp("", "iec104-capture-")
	if err != nil {
		return fmt.Errorf("temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	say(out, "step 1/5 recording into %s\n", dir)

	rec, err := newRecorder(dir)
	if err != nil {
		return err
	}
	if err := session(ctx, rec); err != nil {
		return err
	}
	// Close drains the ring, so every frame the session published is on disk.
	if err := rec.Close(); err != nil {
		return fmt.Errorf("recorder close: %w", err)
	}
	if d, f := rec.Dropped(), rec.Failed(); d != 0 || f != 0 {
		return fmt.Errorf("recorder lost %d frames to overflow and %d to sink errors", d, f)
	}
	say(out, "step 2/5 session closed, recording flushed\n")

	// Step 3: replay the file the recorder wrote, through the trace renderer.
	p, err := capture.OpenPlayer(capture.PlayerOptions{Path: dir})
	if err != nil {
		return fmt.Errorf("replay: %w", err)
	}
	defer func() { _ = p.Close() }()
	say(out, "step 3/5 replaying %d file(s), first %d record(s):\n", len(p.Files()), preview)

	trace := capture.NewTrace(out, capture.TraceOptions{})
	total, err := replay(p, trace, preview)
	if err != nil {
		return err
	}
	if total == 0 {
		return errors.New("replay returned no records")
	}
	say(out, "step 4/5 replayed %d records of %s/%s\n", total, p.Header().Proto, p.Header().Profile)
	say(out, "step 5/5 record and replay completed\n")
	return nil
}

// say writes one progress line. A diagnostic writer that fails mid-run is not
// worth aborting the scenario for.
func say(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

// newRecorder wires a file writer behind a non-blocking recorder.
func newRecorder(dir string) (*capture.Recorder, error) {
	fw, err := capture.NewFileWriter(capture.FileOptions{Dir: dir, Prefix: "session"})
	if err != nil {
		return nil, fmt.Errorf("file writer: %w", err)
	}
	rec, err := capture.NewRecorder(capture.Options{
		Metadata: capture.Metadata{
			Proto:    "iec104",
			Profile:  "IEC 60870-5-104",
			LinkName: "master",
			LinkAddr: 1,
			Fields:   fields,
		},
	}, fw)
	if err != nil {
		return nil, fmt.Errorf("recorder: %w", err)
	}
	return rec, nil
}

// session runs one master against one in-process outstation. Only the master
// side records, so the file holds one link's two directions.
func session(ctx context.Context, rec *capture.Recorder) error {
	ln, err := apci.Listen(ctx, "127.0.0.1:0", apci.Options{}, func(c *apci.Conn) {
		go serve(ctx, c)
	})
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer func() { _ = ln.Close() }()

	opts := apci.Options{Recorder: rec}
	conn, err := apci.Dial(ctx, ln.Addr().String(), opts)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	m, err := station.NewMaster(conn, station.MasterOptions{
		CA:       ca,
		Fields:   fields,
		Protocol: station.Proto104,
	})
	if err != nil {
		return fmt.Errorf("master: %w", err)
	}
	defer func() { _ = m.Close() }()

	if err := m.Start(ctx); err != nil {
		return fmt.Errorf("initialise: %w", err)
	}
	if err := m.Interrogate(ctx, station.QOIStation); err != nil {
		return fmt.Errorf("interrogation: %w", err)
	}
	cmd := &iec.SingleCommand{IOA: 6001, On: true}
	if err := m.Select(ctx, cmd); err != nil {
		return fmt.Errorf("select: %w", err)
	}
	if err := m.Execute(ctx, cmd); err != nil {
		return fmt.Errorf("execute: %w", err)
	}
	return nil
}

// serve runs the controlled station until ctx is cancelled.
func serve(ctx context.Context, c *apci.Conn) {
	defer func() { _ = c.Close() }()

	o, err := station.NewOutstation(c, station.OutstationOptions{CA: ca, Fields: fields})
	if err != nil {
		return
	}
	s := o.Store()
	_ = s.Add(station.Point{IOA: 1, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 1, Val: true}, Group: 1})
	_ = s.Add(station.Point{IOA: 4001, Kind: station.KindNormalized, Value: &iec.Normalized{IOA: 4001, Val: 1234}, Group: 9})
	_ = s.Add(station.Point{IOA: 6001, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 6001, Val: false}, Group: 1})

	if err := o.Start(ctx); err != nil {
		return
	}
	<-ctx.Done()
	_ = o.Close()
}

// replay renders up to shown records and counts all of them.
func replay(p *capture.Player, trace *capture.Trace, shown int) (int, error) {
	total := 0
	for {
		e, err := p.Next()
		if errors.Is(err, io.EOF) {
			return total, nil
		}
		if err != nil {
			return total, fmt.Errorf("replay: %w", err)
		}
		total++
		if total > shown {
			continue
		}
		if err := trace.Write(e); err != nil {
			return total, fmt.Errorf("render: %w", err)
		}
	}
}
