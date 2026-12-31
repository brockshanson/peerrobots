//go:build !windows

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// inputWaiting uses select because poll cannot watch a terminal on every macOS version.
func inputWaiting() bool {
	var read unix.FdSet
	fd := int(os.Stdin.Fd())
	read.Set(fd)
	n, err := unix.Select(fd+1, &read, nil, nil, &unix.Timeval{})
	return err == nil && n > 0
}
