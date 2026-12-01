package capture_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/gythialy/go60870/capture"
	"github.com/gythialy/go60870/iec"
)

// ExampleRecorder records a frame to a rotated file, traces it and replays it
// back, all through the exported API.
func ExampleRecorder() {
	dir, err := os.MkdirTemp("", "capture-example")
	if err != nil {
		fmt.Println("temp dir:", err)
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()

	md := capture.Metadata{
		Proto:    "iec104",
		Profile:  "IEC 60870-5-104",
		LinkName: "master-a",
		Fields:   iec.IEC104Fields(),
	}
	fw, err := capture.NewFileWriter(capture.FileOptions{Dir: dir})
	if err != nil {
		fmt.Println("writer:", err)
		return
	}
	var trace bytes.Buffer
	rec, err := capture.NewRecorder(capture.Options{Metadata: md}, fw, capture.NewTrace(&trace, capture.TraceOptions{}))
	if err != nil {
		fmt.Println("recorder:", err)
		return
	}
	// A TESTFR act APDU: four control octets and no ASDU, which is what a
	// keepalive puts on the wire.
	rec.Record(capture.DirOut, []byte{0x68, 0x04, 0x43, 0x00, 0x00, 0x00})
	if err := rec.Close(); err != nil {
		fmt.Println("close:", err)
		return
	}
	fmt.Printf("dropped %d, failed %d\n", rec.Dropped(), rec.Failed())

	p, err := capture.OpenPlayer(capture.PlayerOptions{Path: dir})
	if err != nil {
		fmt.Println("player:", err)
		return
	}
	defer func() { _ = p.Close() }()
	for {
		e, err := p.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			fmt.Println("replay:", err)
			return
		}
		fmt.Printf("replayed seq %d %s %d octets\n", e.Seq, e.Dir, len(e.PDU))
	}

	// Output:
	// dropped 0, failed 0
	// replayed seq 1 out 6 octets
}
