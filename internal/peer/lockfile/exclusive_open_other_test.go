//go:build !windows

package lockfile

import (
	"os"
	"testing"
)

func TestRetryExclusiveOpenReturnsFalse(t *testing.T) {
	if RetryExclusiveOpen(os.ErrPermission) {
		t.Fatal("RetryExclusiveOpen(os.ErrPermission) = true, want false")
	}
}

func TestRetryLockObservationReturnsFalse(t *testing.T) {
	if RetryLockObservation(os.ErrNotExist) {
		t.Fatal("RetryLockObservation(os.ErrNotExist) = true, want false")
	}
}
