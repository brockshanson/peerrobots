//go:build !windows

package fsutil

import "os"

// RenameReplace atomically replaces newpath with oldpath. On unix this is
// exactly os.Rename: rename(2) replaces an open target without complaint.
func RenameReplace(oldpath, newpath string) error {
	return os.Rename(oldpath, newpath)
}
