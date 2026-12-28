//go:build !windows

package engage

import (
	"os"

	"golang.org/x/sys/unix"
)

func landTryLock(f *os.File) (bool, error) {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if err == unix.EWOULDBLOCK || err == unix.EAGAIN {
		return false, nil
	}
	return err == nil, err
}

func landUnlock(f *os.File) { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN) }

func landSyncDirOS(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// HireLandPublishDurability names the durability land's journal, claim and
// receipt get on this platform: each file and its directory are fsynced.
const HireLandPublishDurability = "file_and_directory_fsync"
