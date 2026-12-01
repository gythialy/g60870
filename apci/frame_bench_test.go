package apci

import "testing"

// benchSink keeps a convenience-encode result alive. Without it the compiler
// stack allocates the returned frame in this caller and the benchmark would
// report a cost no real caller pays.
var benchSink []byte

// benchPayload returns the ASDU body carried by the I frame benchmarks. A full
// 104 ASDU is at most MaxASDU bytes; a typical data frame is far smaller.
func benchPayload() []byte {
	p := make([]byte, 64)
	for i := range p {
		p[i] = byte(i)
	}
	return p
}

// benchWire returns the wire bytes of f or fails the benchmark.
func benchWire(b *testing.B, f Frame) []byte {
	b.Helper()
	wire, err := f.AppendTo(make([]byte, 0, MaxFrame))
	if err != nil {
		b.Fatalf("encode for the benchmark: %v", err)
	}
	return wire
}

// benchFrames is the frame set every APCI benchmark runs over: the three formats
// of IEC 60870-5-104 §5.1.
func benchFrames() []struct {
	name  string
	frame Frame
} {
	return []struct {
		name  string
		frame Frame
	}{
		{"I", IFrame(1000, 999, benchPayload())},
		{"S", SFrame(999)},
		{"U", UFrame(StartDTAct)},
	}
}

// BenchmarkParse measures decoding one frame from a complete wire buffer.
func BenchmarkParse(b *testing.B) {
	for _, c := range benchFrames() {
		wire := benchWire(b, c.frame)
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				f, n, err := Parse(wire)
				if err != nil {
					b.Fatal(err)
				}
				if n != len(wire) || f.Format != c.frame.Format {
					b.Fatalf("parsed %s in %d of %d bytes", f.Format, n, len(wire))
				}
			}
		})
	}
}

// BenchmarkAppendTo measures encoding into a caller-owned buffer, the path a
// session uses when it flushes its write buffer.
func BenchmarkAppendTo(b *testing.B) {
	for _, c := range benchFrames() {
		f := c.frame
		dst := make([]byte, 0, MaxFrame)
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				out, err := f.AppendTo(dst[:0])
				if err != nil {
					b.Fatal(err)
				}
				if len(out) != 2+f.Len() {
					b.Fatalf("%d bytes encoded, want %d", len(out), 2+f.Len())
				}
			}
		})
	}
}

// BenchmarkEncode measures the convenience path, which allocates the result.
func BenchmarkEncode(b *testing.B) {
	for _, c := range benchFrames() {
		f := c.frame
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				out, err := f.Encode()
				if err != nil {
					b.Fatal(err)
				}
				if len(out) != 2+f.Len() {
					b.Fatalf("%d bytes encoded, want %d", len(out), 2+f.Len())
				}
				benchSink = out
			}
		})
	}
}
