//go:build windows

package registry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestAcquireLockRetriesDeletePendingAccessDenied(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	calls := 0
	statCalls := 0
	ops := pathLockOps
	ops.openFile = func(name string, flag int, perm os.FileMode) (*os.File, error) {
		calls++
		if calls <= 2 {
			return nil, &os.PathError{Op: "open", Path: name, Err: syscall.ERROR_ACCESS_DENIED}
		}
		return os.OpenFile(name, flag, perm)
	}
	ops.stat = func(name string) (os.FileInfo, error) {
		statCalls++
		return os.Stat(name)
	}

	release, err := acquireLockPath(context.Background(), path, 3, ops)
	if err != nil {
		t.Fatalf("acquireLockPath: %v", err)
	}
	defer release()
	if calls != 3 {
		t.Fatalf("opener calls = %d, want 3", calls)
	}
	if statCalls != 0 {
		t.Fatalf("stale-lock stat calls = %d, want 0", statCalls)
	}
}

func TestAcquireLockReturnsAccessDeniedAfterAttempts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	original := &os.PathError{Op: "open", Path: path, Err: syscall.ERROR_ACCESS_DENIED}
	calls := 0
	ops := pathLockOps
	ops.openFile = func(string, int, os.FileMode) (*os.File, error) {
		calls++
		return nil, original
	}

	_, err := acquireLockPath(context.Background(), path, 3, ops)
	if !errors.Is(err, original) {
		t.Fatalf("acquireLockPath error = %v, want original access-denied error", err)
	}
	if calls != 3 {
		t.Fatalf("opener calls = %d, want 3", calls)
	}
}

func TestAcquireLockRetriesDeletePendingStatErrors(t *testing.T) {
	for _, staleTakeover := range []bool{true, false} {
		for _, statErr := range []error{syscall.ERROR_ACCESS_DENIED, os.ErrNotExist} {
			name := fmt.Sprintf("stale_takeover=%t/error=%v", staleTakeover, statErr)
			t.Run(name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "lock")
				openCalls := 0
				statCalls := 0
				renameCalls := 0
				ops := pathLockOps
				ops.staleTakeover = staleTakeover
				ops.openFile = func(name string, flag int, perm os.FileMode) (*os.File, error) {
					openCalls++
					if openCalls <= 2 {
						return nil, &os.PathError{Op: "open", Path: name, Err: os.ErrExist}
					}
					return os.OpenFile(name, flag, perm)
				}
				ops.stat = func(name string) (os.FileInfo, error) {
					statCalls++
					return nil, &os.PathError{Op: "stat", Path: name, Err: statErr}
				}
				ops.rename = func(string, string) error {
					renameCalls++
					return nil
				}

				release, err := acquireLockPath(context.Background(), path, 3, ops)
				if err != nil {
					t.Fatalf("acquireLockPath: %v", err)
				}
				defer release()
				if openCalls != 3 || statCalls != 2 {
					t.Fatalf("calls: open=%d stat=%d, want open=3 stat=2", openCalls, statCalls)
				}
				if renameCalls != 0 {
					t.Fatalf("stale-lock rename calls = %d, want 0", renameCalls)
				}
			})
		}
	}
}

func TestAcquireLockReturnsPersistentStatAccessDeniedAfterAttempts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	original := &os.PathError{Op: "stat", Path: path, Err: syscall.ERROR_ACCESS_DENIED}
	openCalls := 0
	statCalls := 0
	ops := pathLockOps
	ops.openFile = func(name string, _ int, _ os.FileMode) (*os.File, error) {
		openCalls++
		return nil, &os.PathError{Op: "open", Path: name, Err: os.ErrExist}
	}
	ops.stat = func(string) (os.FileInfo, error) {
		statCalls++
		return nil, original
	}

	_, err := acquireLockPath(context.Background(), path, 3, ops)
	if !errors.Is(err, original) {
		t.Fatalf("acquireLockPath error = %v, want original stat access-denied error", err)
	}
	if openCalls != 3 || statCalls != 3 {
		t.Fatalf("calls: open=%d stat=%d, want open=3 stat=3", openCalls, statCalls)
	}
}
