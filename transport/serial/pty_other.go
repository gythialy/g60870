//go:build !darwin && !linux

package serial

import "os"

// openPTY reports that this platform has no pseudo-terminal support, so Sim
// falls back to net.Pipe.
func openPTY() (*os.File, *os.File, error) {
	return nil, nil, ErrNoPTY
}
