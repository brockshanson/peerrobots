//go:build darwin || linux

package registry

import (
	"os"
	"syscall"
)

// A path changed to a FIFO between Lstat and open must not block admission.
func openRootLockToken(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}
