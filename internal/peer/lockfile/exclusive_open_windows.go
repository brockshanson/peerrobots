//go:build windows

package lockfile

import (
	"errors"
	"os"
	"syscall"
)

func RetryExclusiveOpen(err error) bool {
	return errors.Is(err, syscall.ERROR_ACCESS_DENIED)
}

func RetryLockObservation(err error) bool {
	return errors.Is(err, os.ErrNotExist) || RetryExclusiveOpen(err)
}
