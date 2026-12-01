package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gythialy/go60870/capture"
	"github.com/gythialy/go60870/iec"
)

// startDT is a wire-accurate STARTDT act frame, so the renderer decodes it.
var startDT = []byte{0x68, 0x04, 0x07, 0x00, 0x00, 0x00}

// record writes n frames into a fresh directory and returns it with the file
// the writer created.
func record(t *testing.T, n int) (dir, file string) {
	t.Helper()
	dir = t.TempDir()
	fw, err := capture.NewFileWriter(capture.FileOptions{Dir: dir, Prefix: "session"})
	if err != nil {
		t.Fatalf("file writer: %v", err)
	}
	rec, err := capture.NewRecorder(capture.Options{
		Metadata: capture.Metadata{
			Proto:    "iec104",
			Profile:  "IEC 60870-5-104",
			LinkName: "master",
			LinkAddr: 1,
			Fields:   iec.IEC104Fields(),
		},
	}, fw)
	if err != nil {
		t.Fatalf("recorder: %v", err)
	}
	for range n {
		rec.Record(capture.DirOut, startDT)
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("recorder close: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("%d record files in %s, want one", len(entries), dir)
	}
	return dir, filepath.Join(dir, entries[0].Name())
}

// TestRunDumpsRecords replays every record of a directory and stops at the
// limit.
func TestRunDumpsRecords(t *testing.T) {
	dir, file := record(t, 3)

	var out bytes.Buffer
	n, err := run(&out, dir, 0)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if n != 3 {
		t.Fatalf("replayed %d records, want 3", n)
	}
	if got := strings.Count(out.String(), "STARTDT act"); got != 3 {
		t.Fatalf("rendered %d lines of STARTDT act, want 3:\n%s", got, out.String())
	}

	out.Reset()
	if n, err = run(&out, file, 2); err != nil {
		t.Fatalf("run with limit: %v", err)
	}
	if n != 2 {
		t.Fatalf("replayed %d records with -limit 2, want 2", n)
	}
}

// TestCLIExitStatus checks the command line: a good recording exits 0, a
// damaged record exits non-zero and is named.
func TestCLIExitStatus(t *testing.T) {
	dir, file := record(t, 2)

	var out, errOut bytes.Buffer
	if code := cli([]string{"-file", dir, "-limit", "1"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d for a good recording, stderr: %s", code, errOut.String())
	}
	if got := strings.Count(out.String(), "STARTDT act"); got != 1 {
		t.Fatalf("printed %d records with -limit 1, want 1", got)
	}

	corrupt(t, file)
	out.Reset()
	errOut.Reset()
	if code := cli([]string{"-file", file}, &out, &errOut); code == 0 {
		t.Fatalf("exit 0 for a corrupt record, stdout: %s", out.String())
	}
	if !strings.Contains(errOut.String(), "corrupt") {
		t.Fatalf("stderr does not name the corrupt record: %s", errOut.String())
	}
}

// corrupt flips one payload octet of the last record, so its checksum fails.
func corrupt(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- the test owns this path
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if len(data) < 8 {
		t.Fatalf("%s holds %d bytes, too short to corrupt", path, len(data))
	}
	i := len(data) - 5 // last payload octet, just before the four checksum octets
	data[i] ^= 0xff
	if err := os.WriteFile(path, data, 0o600); err != nil { // #nosec G703 -- the test owns this path
		t.Fatalf("write %s: %v", path, err)
	}
}
