//go:build !windows

package engage

import (
	"os"
	"syscall"
)

func openAttachment(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
