package registry

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
)

// Both lock paths share the pid.token/O_EXCL protocol and token-bound release.
// Only writers recover stale locks; readers read past them and leave them.
// A reader supplies operations on its already-open root; reopening Root.Name
// would let a pathname replacement redirect lock writes outside that anchor.
type registryLockOps struct {
	openFile      func(string, int, os.FileMode) (*os.File, error)
	readFile      func(string) ([]byte, error)
	stat          func(string) (os.FileInfo, error)
	remove        func(string) error
	rename        func(string, string) error
	link          func(string, string) error
	staleTakeover bool
	hold          func(*os.File) (bool, error)
}

var pathLockOps = registryLockOps{os.OpenFile, os.ReadFile, os.Stat, os.Remove, fsutil.RenameReplace, os.Link, true, lockfile.Hold}

// WithAdmissionReadLock keeps the confined byte reader and canonical decoder
// under the same per-ID exclusion as Create/Save/Update. Lock operations and
// reads share this exact directory anchor even if its old pathname is replaced.
// Readers never take over stale locks. Every writer publishes a whole row with
// one link or rename, so past a stale lock they read the old row or the new one,
// and a slow writer that still holds the lock goes on undisturbed.
// Acquire budget exclusion first; release this lease before evaluation/commit.
// The callback must not request budget admission or mutate registry rows.
func WithAdmissionReadLock(ctx context.Context, root *os.Root, id string, read func() error) error {
	ops := registryLockOps{root.OpenFile, func(name string) ([]byte, error) { return readRootLockToken(root, name) }, func(name string) (os.FileInfo, error) {
		info, err := root.Lstat(name)
		if err == nil && !info.Mode().IsRegular() {
			return nil, ErrStorageInvalid
		}
		return info, err
	}, root.Remove, nil, nil, false, lockfile.Hold}
	release, err := acquireLockPath(ctx, id+".lock", lockRetryAttempts, ops)
	if errors.Is(err, errOldLock) {
		return readPastOldLock(ctx, read)
	}
	if err != nil {
		return err
	}
	defer release()
	if err = ctx.Err(); err != nil {
		return err
	}
	return read()
}

// A row replaced while it is being opened fails the reader's own checks, so read it again.
func readPastOldLock(ctx context.Context, read func() error) error {
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := read(); err == nil || attempt == lockRetryAttempts {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Tokens are pid.counter plus a newline, not arbitrary registry payloads.
// A hostile replacement during the callback must not turn release into an
// unbounded read; overflow or inode/type change leaves the lock untouched.
const maxRootLockTokenBytes = 128

var beforeRootTokenOpenHook func()

func readRootLockToken(root *os.Root, name string) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrStorageInvalid
	}
	if beforeRootTokenOpenHook != nil {
		beforeRootTokenOpenHook()
	}
	f, err := openRootLockToken(root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	actual, err := f.Stat()
	current, e := root.Lstat(name)
	if err != nil || e != nil || !actual.Mode().IsRegular() || !current.Mode().IsRegular() || !os.SameFile(actual, current) {
		return nil, ErrStorageInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRootLockTokenBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxRootLockTokenBytes {
		return nil, ErrStorageTooLarge
	}
	return data, nil
}
