//go:build linux

package serial

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// Linux termios ioctls. Go's syscall package does not export them; the values
// are the generic ones used by amd64, arm64 and 386 (mips and ppc differ).
const (
	ioctlGetTermios = 0x5401 // TCGETS
	ioctlSetTermios = 0x5402 // TCSETS
)

// openPTY allocates a pseudo-terminal through /dev/ptmx. The master is returned
// as the first endpoint and the slave as the second.
func openPTY() (*os.File, *os.File, error) {
	master, err := syscall.Open("/dev/ptmx", syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("serial: open /dev/ptmx: %w", err)
	}
	var unlock int32
	//nolint:gosec // an ioctl argument must be a raw pointer to the unlock flag
	if err := ioctl(master, syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); err != nil {
		_ = syscall.Close(master)
		return nil, nil, fmt.Errorf("serial: unlock pty: %w", err)
	}
	var n int32
	//nolint:gosec // an ioctl argument must be a raw pointer to the pty number
	if err := ioctl(master, syscall.TIOCGPTN, uintptr(unsafe.Pointer(&n))); err != nil {
		_ = syscall.Close(master)
		return nil, nil, fmt.Errorf("serial: pty number: %w", err)
	}
	name := fmt.Sprintf("/dev/pts/%d", n)

	slave, err := syscall.Open(name, syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		_ = syscall.Close(master)
		return nil, nil, fmt.Errorf("serial: open %s: %w", name, err)
	}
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
	if err := ioctl(fd, ioctlGetTermios, uintptr(unsafe.Pointer(&t))); err != nil {
		return fmt.Errorf("serial: read termios: %w", err)
	}
	t.Iflag &^= syscall.IXON | syscall.ICRNL | syscall.BRKINT | syscall.INPCK | syscall.ISTRIP
	t.Oflag &^= syscall.OPOST
	t.Lflag &^= syscall.ECHO | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	t.Cflag |= syscall.CS8 | syscall.CREAD | syscall.CLOCAL
	t.Cc[syscall.VMIN] = 1
	t.Cc[syscall.VTIME] = 0
	//nolint:gosec // an ioctl argument must be a raw pointer to the termios struct
	if err := ioctl(fd, ioctlSetTermios, uintptr(unsafe.Pointer(&t))); err != nil {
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
