//go:build darwin

package gemini

import (
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

func openPTY() (master *os.File, slave string, err error) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, "", err
	}
	fd := m.Fd()
	for _, req := range []uint{unix.TIOCPTYGRANT, unix.TIOCPTYUNLK} {
		if err := unix.IoctlSetInt(int(fd), req, 0); err != nil {
			m.Close()
			return nil, "", err
		}
	}
	var buf [128]byte
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&buf[0]))); errno != 0 {
		m.Close()
		return nil, "", errno
	}
	return m, strings.TrimRight(string(buf[:]), "\x00"), nil
}
