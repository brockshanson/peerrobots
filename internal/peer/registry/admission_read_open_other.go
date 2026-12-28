//go:build !darwin && !linux && !windows

package registry

import "os"

func openRootLockToken(root *os.Root, name string) (*os.File, error) {
	return nil, ErrStorageUnsupported
}
