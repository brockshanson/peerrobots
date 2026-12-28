//go:build windows

package askbudget

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"golang.org/x/sys/windows"
)

func tryLock(f *os.File) (bool, error) {
	var ov windows.Overlapped
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ov)
	if err == windows.ERROR_LOCK_VIOLATION {
		return false, nil
	}
	return err == nil, err
}
func unlock(f *os.File) {
	var ov windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ov)
}

// Each try checks the deadline: a late success would charge an ask that never starts.
const replaceTries = 8

func replaceState(ctx context.Context, dir *os.File, root, temp string) error {
	a, e := dir.Stat()
	if e != nil {
		return e
	}
	b, e := os.Stat(root)
	if e != nil {
		return e
	}
	if !os.SameFile(a, b) {
		return fail("budget_io_error")
	}
	from, e := windows.UTF16PtrFromString(filepath.Join(root, temp))
	if e != nil {
		return e
	}
	to, e := windows.UTF16PtrFromString(filepath.Join(root, stateName))
	if e != nil {
		return e
	}
	e = windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
	for try := 0; e != nil && try < replaceTries; try++ {
		time.Sleep(time.Duration(try) * 20 * time.Millisecond)
		if late := check(ctx); late != nil {
			return late
		}
		e = fsutil.RenameReplaceOnce(filepath.Join(root, temp), filepath.Join(root, stateName))
	}
	return e
}

func syncDirectory(dir *os.File) error { return nil }

func readFlags() int { return os.O_RDONLY }
