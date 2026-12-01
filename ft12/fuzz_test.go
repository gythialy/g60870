package ft12

import (
	"bytes"
	"testing"
)

// FuzzReadFrame checks that arbitrary bytes never panic the frame reader and
// that an accepted frame re-encodes to the same octets.
func FuzzReadFrame(f *testing.F) {
	f.Add([]byte{0xE5})
	f.Add([]byte{0x10, 0x49, 0x01, 0x4A, 0x16})
	f.Add([]byte{0x68, 0x04, 0x04, 0x68, 0x53, 0x01, 0x03, 0x00, 0x00, 0x16})

	f.Fuzz(func(t *testing.T, b []byte) {
		fr, err := ReadFrame(bytes.NewReader(b))
		if err != nil {
			return
		}
		out, err := fr.Encode()
		if err != nil {
			return
		}
		if len(out) > len(b) || !bytes.Equal(out, b[:len(out)]) {
			t.Fatalf("re-encode differs: %x vs %x", out, b)
		}
	})
}
