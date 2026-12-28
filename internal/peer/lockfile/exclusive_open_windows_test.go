//go:build windows

package lockfile

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

func TestRetryExclusiveOpenAccessDenied(t *testing.T) {
	err := &os.PathError{Op: "open", Path: "lock", Err: syscall.ERROR_ACCESS_DENIED}
	if !RetryExclusiveOpen(err) {
		t.Fatal("RetryExclusiveOpen(ERROR_ACCESS_DENIED) = false, want true")
	}
}

func TestRetryExclusiveOpenOtherError(t *testing.T) {
	if RetryExclusiveOpen(errors.New("other open failure")) {
		t.Fatal("RetryExclusiveOpen(other error) = true, want false")
	}
}

func TestRetryLockObservationTransientErrors(t *testing.T) {
	for _, err := range []error{
		&os.PathError{Op: "stat", Path: `C:\\registry\\eng.lock`, Err: syscall.ERROR_ACCESS_DENIED},
		&os.PathError{Op: "stat", Path: `C:\\registry\\eng.lock`, Err: os.ErrNotExist},
	} {
		if !RetryLockObservation(err) {
			t.Fatalf("RetryLockObservation(%v) = false, want true", err)
		}
	}
}
