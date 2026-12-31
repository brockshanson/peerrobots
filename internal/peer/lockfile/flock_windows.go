//go:build windows

package lockfile

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// heldByte is past the text of any lock file, because Windows refuses reads of a locked byte.
const heldByte = 1 << 30

// Hold marks f as in use until this process ends or closes it. Others can still read f.
func Hold(f *os.File) (bool, error) { return tryLockAt(f, heldByte) }

func TryLock(f *os.File) (bool, error) { return tryLockAt(f, 0) }

func tryLockAt(f *os.File, offset uint32) (bool, error) {
	ov := windows.Overlapped{Offset: offset}
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ov)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}

func Unlock(f *os.File) {
	var ov windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ov)
}
