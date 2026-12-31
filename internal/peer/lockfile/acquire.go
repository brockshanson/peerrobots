package lockfile

import (
	"fmt"
	"os"
	"time"
)

// Acquire locks a stable sibling. Removing it would let another writer lock a different inode.
func Acquire(path string, wait time.Duration) (func(), error) {
	if _, err := os.Readlink(path); err == nil {
		return nil, fmt.Errorf("the lock file %s is a link. Remove it and try again", path)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	return AcquireFile(f, wait)
}

// AcquireFile takes ownership of a lock file opened through a confined root.
func AcquireFile(f *os.File, wait time.Duration) (func(), error) {
	deadline := time.Now().Add(wait)
	for delay := 2 * time.Millisecond; ; delay = min(delay*2, 50*time.Millisecond) {
		ok, err := TryLock(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if ok {
			return func() { Unlock(f); f.Close() }, nil
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, fmt.Errorf("wait for %s: %w", f.Name(), os.ErrDeadlineExceeded)
		}
		time.Sleep(delay)
	}
}
