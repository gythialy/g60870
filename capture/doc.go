// Package capture records IEC 60870-5-101/-104 frames as a side tap: the
// protocol goroutine only copies wire bytes into a bounded, sequence-numbered
// ring, so recording can never block or fail the link.
//
// A Recorder publishes frames; one goroutine per Sink drains the ring. Two sinks
// ship with the package: FileWriter appends self-describing, checksummed,
// rotated record files, and Trace renders human-readable lines. Player reads a
// file or a directory of rotated files back in sequence order.
//
//	md := capture.Metadata{Proto: "iec104", Profile: "IEC 60870-5-104",
//		Fields: iec.IEC104Fields()}
//	fw, err := capture.NewFileWriter(capture.FileOptions{Dir: "/var/log/iec"})
//	rec, err := capture.NewRecorder(capture.Options{Metadata: md}, fw)
//	defer rec.Close()
//
//	rec.Record(capture.DirIn, pdu) // never blocks, never allocates
//	log.Printf("dropped %d frames", rec.Dropped())
//
// Recording is off when the Recorder is nil: every method tolerates a nil
// receiver, so the call site costs one comparison and no configuration.
package capture
