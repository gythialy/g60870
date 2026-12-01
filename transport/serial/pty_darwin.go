//go:build darwin

package serial

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// openPTY allocates a pseudo-terminal through /dev/ptmx. The master is returned
// as the first endpoint and the slave, opened by name, as the second.
func openPTY() (*os.File, *os.File, error) {
	master, err := syscall.Open("/dev/ptmx", syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("serial: open /dev/ptmx: %w", err)
	}
	// grantpt/unlockpt are these two ioctls on macOS; Go's syscall does not
	// wrap the libc calls.
	//nolint:gosec // an ioctl argument must be a raw pointer; no arithmetic happens here
	if err := ioctl(master, syscall.TIOCPTYGRANT, 0); err != nil {
		_ = syscall.Close(master)
		return nil, nil, fmt.Errorf("serial: grant pty: %w", err)
	}
	if err := ioctl(master, syscall.TIOCPTYUNLK, 0); err != nil {
		_ = syscall.Close(master)
		return nil, nil, fmt.Errorf("serial: unlock pty: %w", err)
	}

	var nameBuf [128]byte
	//nolint:gosec // an ioctl argument must be a raw pointer to a 128-octet buffer
	if err := ioctl(master, syscall.TIOCPTYGNAME, uintptr(unsafe.Pointer(&nameBuf[0]))); err != nil {
		_ = syscall.Close(master)
		return nil, nil, fmt.Errorf("serial: pty name: %w", err)
	}
	name := cString(nameBuf[:])

	slave, err := syscall.Open(name, syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		_ = syscall.Close(master)
		return nil, nil, fmt.Errorf("serial: open %s: %w", name, err)
	}
	// macOS rejects termios ioctls on the master, so configure the slave.
	if err := setRaw(slave); err != nil {
		_ = syscall.Close(master)
		_ = syscall.Close(slave)
		return nil, nil, err
	}

	m := os.NewFile(uintptr(master), "/dev/ptmx")
	s := os.NewFile(uintptr(slave), name)
	return m, s, nil
}

// setRaw switches a terminal to raw mode so framing bytes pass through
// unchanged: no echo, no line editing, no output post-processing.
func setRaw(fd int) error {
	var t syscall.Termios
	//nolint:gosec // an ioctl argument must be a raw pointer to the termios struct
	if err := ioctl(fd, syscall.TIOCGETA, uintptr(unsafe.Pointer(&t))); err != nil {
		return fmt.Errorf("serial: read termios: %w", err)
	}
	t.Iflag &^= syscall.IXON | syscall.ICRNL | syscall.BRKINT | syscall.INPCK | syscall.ISTRIP
	t.Oflag &^= syscall.OPOST
	t.Lflag &^= syscall.ECHO | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	t.Cflag |= syscall.CS8 | syscall.CREAD | syscall.CLOCAL
	t.Cc[syscall.VMIN] = 1
	t.Cc[syscall.VTIME] = 0
	//nolint:gosec // an ioctl argument must be a raw pointer to the termios struct
	if err := ioctl(fd, syscall.TIOCSETA, uintptr(unsafe.Pointer(&t))); err != nil {
		return fmt.Errorf("serial: write termios: %w", err)
	}
	return nil
}

func ioctl(fd int, req, arg uintptr) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, arg); errno != 0 {
		return errno
	}
	return nil
}

// cString converts a NUL-terminated byte buffer to a string.
func cString(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
