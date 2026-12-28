//go:build !darwin && !linux && !windows

package seatfile

import (
	"errors"
	"os"
)

// Unsupported safe-open platforms remain unavailable, never fall back to a symlink-following read.
func Open(root, rel string) (*os.File, error) {
	return nil, errors.New("bounded safe open unavailable")
}

func Supported() bool { return false }
