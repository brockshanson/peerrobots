//go:build windows

package fsutil

import (
	"errors"

	"golang.org/x/sys/windows"
)

func heldOpen(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

// Windows gives the same error for a file it is deleting and for one the user may not read, so this isn't waited on for long.
func transientDenial(err error) bool { return errors.Is(err, windows.ERROR_ACCESS_DENIED) }
