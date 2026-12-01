//go:build darwin

package serial

import "testing"

// TestCStringReadsBothTerminatedAndFullBuffers covers the name conversion used
// for the pty slave path: the ioctl may or may not NUL-terminate the buffer.
func TestCStringReadsBothTerminatedAndFullBuffers(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want string
	}{
		{"terminated", []byte("/dev/ttys001\x00\x00\x00"), "/dev/ttys001"},
		{"no terminator", []byte("/dev/ttys001"), "/dev/ttys001"},
		{"leading NUL", []byte("\x00junk"), ""},
		{"empty", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cString(tc.in); got != tc.want {
				t.Fatalf("cString(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
