package registry

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWithAdmissionReadLockReturnsTheCancellationNotTheContention(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.WriteFile(filepath.Join(dir, "eng_held.lock"), []byte("1.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ran := false
	err = WithAdmissionReadLock(ctx, root, "eng_held", func() error { ran = true; return nil })

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled: a cancelled admission must end the lease attempt, not run out the contention retries and report ErrLocked (locked=%v)", err, errors.Is(err, ErrLocked))
	}
	if ran {
		t.Fatal("the read callback ran under a cancelled admission")
	}
}
