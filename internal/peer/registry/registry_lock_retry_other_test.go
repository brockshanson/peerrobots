//go:build !windows

package registry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestAcquireLockAccessDeniedReturnsImmediately(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	denied := errors.New("simulated access denied")
	calls := 0
	ops := pathLockOps
	ops.openFile = func(name string, flag int, perm os.FileMode) (*os.File, error) {
		calls++
		return nil, &os.PathError{Op: "open", Path: name, Err: denied}
	}

	_, err := acquireLockPath(context.Background(), path, 3, ops)
	if !errors.Is(err, denied) {
		t.Fatalf("acquireLockPath error = %v, want simulated access denied", err)
	}
	if calls != 1 {
		t.Fatalf("opener calls = %d, want 1", calls)
	}
}

func TestAcquireLockStatAccessDeniedReturnsImmediately(t *testing.T) {
	for _, staleTakeover := range []bool{true, false} {
		t.Run(fmt.Sprintf("stale_takeover=%t", staleTakeover), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "lock")
			denied := errors.New("simulated stat access denied")
			openCalls := 0
			statCalls := 0
			ops := pathLockOps
			ops.staleTakeover = staleTakeover
			ops.openFile = func(name string, _ int, _ os.FileMode) (*os.File, error) {
				openCalls++
				return nil, &os.PathError{Op: "open", Path: name, Err: os.ErrExist}
			}
			ops.stat = func(name string) (os.FileInfo, error) {
				statCalls++
				return nil, &os.PathError{Op: "stat", Path: name, Err: denied}
			}

			_, err := acquireLockPath(context.Background(), path, 3, ops)
			if !errors.Is(err, denied) {
				t.Fatalf("acquireLockPath error = %v, want simulated stat access denied", err)
			}
			if openCalls != 1 || statCalls != 1 {
				t.Fatalf("calls: open=%d stat=%d, want open=1 stat=1", openCalls, statCalls)
			}
		})
	}
}
