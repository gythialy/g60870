// Command replay renders a captured IEC 60870-5-101/104 recording as text: one
// line per frame, through the same trace renderer the recorder uses. The path is
// a record file or a directory of rotated record files.
//
//	go run ./cmd/replay -file /var/log/iec -limit 20
//	go run ./cmd/replay -file session-20240101T000000Z-0001.cap
//
// The exit status is 0 on a complete dump, 1 when a record is damaged or missing
// and 2 on a bad flag. A damaged record is named with its file and offset.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/gythialy/go60870/capture"
)

func main() { os.Exit(cli(os.Args[1:], os.Stdout, os.Stderr)) }

// cli parses the arguments, dumps the recording and returns the exit status.
func cli(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("replay", flag.ContinueOnError)
	fs.SetOutput(errOut)
	file := fs.String("file", "", "record file or directory of record files")
	limit := fs.Int("limit", 20, "how many records to print; 0 prints all")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *file == "" {
		_, _ = fmt.Fprintln(errOut, "replay: -file is required")
		fs.Usage()
		return 2
	}
	if *limit < 0 {
		_, _ = fmt.Fprintf(errOut, "replay: -limit %d: a limit is zero or more\n", *limit)
		return 2
	}

	n, err := run(out, *file, *limit)
	if err != nil {
		_, _ = fmt.Fprintln(errOut, "replay:", err)
		return 1
	}
	_, _ = fmt.Fprintf(errOut, "replay: %d record(s) from %s\n", n, *file)
	return 0
}

// run renders up to limit records and reports how many it printed.
func run(out io.Writer, path string, limit int) (int, error) {
	p, err := capture.OpenPlayer(capture.PlayerOptions{Path: path})
	if err != nil {
		return 0, err
	}
	defer func() { _ = p.Close() }()

	trace := capture.NewTrace(out, capture.TraceOptions{})
	printed := 0
	for {
		if limit > 0 && printed == limit {
			return printed, nil
		}
		e, err := p.Next()
		if errors.Is(err, io.EOF) {
			return printed, nil
		}
		if err != nil {
			return printed, fmt.Errorf("after %d record(s): %w", printed, err)
		}
		if err := trace.Write(e); err != nil {
			return printed, fmt.Errorf("render record %d: %w", e.Seq, err)
		}
		printed++
	}
}
