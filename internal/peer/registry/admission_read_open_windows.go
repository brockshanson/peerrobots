//go:build windows

package registry

import "os"

// Windows filesystem entries have no Unix FIFO open rendezvous. Root still
// confines the open; the caller requires a stable regular inode before read.
func openRootLockToken(root *os.Root, name string) (*os.File, error) { return root.Open(name) }
