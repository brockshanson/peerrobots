//go:build darwin || linux

package seatfile

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strings"
)

// Open resolves every component beneath an already-open root. O_NONBLOCK avoids a
// swapped FIFO hanging before the regular-file check; O_NOFOLLOW closes the
// symlink race left by a preceding Lstat/EvalSymlinks check.
func Open(root, rel string) (*os.File, error) {
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	components := strings.Split(rel, string(filepath.Separator))
	for i, c := range components {
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
		if i < len(components)-1 {
			flags |= unix.O_DIRECTORY
		}
		next, e := unix.Openat(fd, c, flags, 0)
		unix.Close(fd)
		if e != nil {
			return nil, e
		}
		fd = next
	}
	f := os.NewFile(uintptr(fd), rel)
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("not regular")
	}
	return f, nil
}

func Supported() bool { return true }
