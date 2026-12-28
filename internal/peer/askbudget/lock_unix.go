//go:build darwin || linux

package askbudget

import (
	"context"
	"golang.org/x/sys/unix"
	"os"
)

func tryLock(f *os.File) (bool, error) {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if err == unix.EWOULDBLOCK || err == unix.EAGAIN {
		return false, nil
	}
	return err == nil, err
}
func unlock(f *os.File) { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN) }
func replaceState(_ context.Context, dir *os.File, root, temp string) error {
	return unix.Renameat(int(dir.Fd()), temp, int(dir.Fd()), stateName)
}
func syncDirectory(dir *os.File) error { return dir.Sync() }

func readFlags() int { return os.O_RDONLY | unix.O_NONBLOCK }
