//go:build windows

package engage

import (
	"os"

	"golang.org/x/sys/windows"
)

func landTryLock(f *os.File) (bool, error) {
	var ov windows.Overlapped
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ov)
	if err == windows.ERROR_LOCK_VIOLATION {
		return false, nil
	}
	return err == nil, err
}

func landUnlock(f *os.File) {
	var ov windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ov)
}

func landSyncDirOS(string) error { return nil }

// HireLandPublishDurability names the durability land's journal, claim and
// receipt get on this platform. Windows fsyncs each file but cannot fsync a
// directory here, and the rename is not write-through on its usual path, so
// a power loss may lose the newest journal file or rename after it returned.
const HireLandPublishDurability = "file_fsync_only"
