package iec

import "testing"

// benchObjects is the protocol maximum object count (the VSQ field is 7 bits
// wide), so it is the large ASDU these benchmarks measure.
const benchObjects = 127

// benchFields is the IEC 104 header width used by the committed baseline.
func benchFields() FieldLengths { return IEC104Fields() }

// benchASDU builds one M_SP_NA_1 ASDU with n objects. With sq set the addresses
// are consecutive, which is what the sequence form requires.
func benchASDU(n int, sq bool) *ASDU {
	objects := make([]Object, 0, n)
	for i := range n {
		ioa := uint32(i + 1)
		if !sq {
			ioa *= 3
		}
		objects = append(objects, &SinglePoint{IOA: ioa, Val: i%2 == 0})
	}
	return &ASDU{
		Type:    MSPNA1,
		Cause:   Cause{Reason: COTSpontaneous},
		CA:      1,
		SQ:      sq,
		Objects: objects,
	}
}

// benchASDUs is the shape set every codec benchmark runs over: one object, and
// the object maximum with and without the sequence form.
var benchASDUs = []struct {
	name string
	n    int
	sq   bool
}{
	{"single", 1, false},
	{"127-sq", benchObjects, true},
	{"127", benchObjects, false},
}

// benchWire encodes a or fails the benchmark.
func benchWire(b *testing.B, a *ASDU) []byte {
	b.Helper()
	wire, err := a.AppendTo(make([]byte, 0, 1024), benchFields())
	if err != nil {
		b.Fatalf("encode for the benchmark: %v", err)
	}
	return wire
}

// BenchmarkAppendTo measures serialisation into a caller-owned buffer, the path
// a session uses when it writes into its frame buffer.
func BenchmarkAppendTo(b *testing.B) {
	fl := benchFields()
	for _, c := range benchASDUs {
		a := benchASDU(c.n, c.sq)
		dst := make([]byte, 0, 1024)
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				out, err := a.AppendTo(dst[:0], fl)
				if err != nil {
					b.Fatal(err)
				}
				if len(out) == 0 {
					b.Fatal("empty ASDU")
				}
			}
		})
	}
}

// BenchmarkEncode measures the convenience path, which allocates the result.
func BenchmarkEncode(b *testing.B) {
	fl := benchFields()
	for _, c := range benchASDUs {
		a := benchASDU(c.n, c.sq)
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				out, err := a.Encode(fl)
				if err != nil {
					b.Fatal(err)
				}
				if len(out) == 0 {
					b.Fatal("empty ASDU")
				}
			}
		})
	}
}

// BenchmarkDecodeInto measures the zero-copy decode into a reused ASDU and a
// reused object buffer: only the information objects themselves allocate.
func BenchmarkDecodeInto(b *testing.B) {
	fl := benchFields()
	for _, c := range benchASDUs {
		wire := benchWire(b, benchASDU(c.n, c.sq))
		dst := &ASDU{}
		objects := make([]Object, 0, benchObjects)
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				a, err := DecodeInto(dst, objects, wire, fl)
				if err != nil {
					b.Fatal(err)
				}
				if len(a.Objects) != c.n {
					b.Fatalf("%d objects, want %d", len(a.Objects), c.n)
				}
			}
		})
	}
}

// BenchmarkDecode measures the convenience path, which allocates a new ASDU and
// a new object slice on every call.
func BenchmarkDecode(b *testing.B) {
	fl := benchFields()
	for _, c := range benchASDUs {
		wire := benchWire(b, benchASDU(c.n, c.sq))
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				a, err := Decode(wire, fl)
				if err != nil {
					b.Fatal(err)
				}
				if len(a.Objects) != c.n {
					b.Fatalf("%d objects, want %d", len(a.Objects), c.n)
				}
			}
		})
	}
}
