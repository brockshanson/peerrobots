package outerfence

import (
	"fmt"
	"io"
	"os"
)

// LinkMethod names the mechanism selected to stage private material.
type LinkMethod string

const (
	// LinkSymlink records a symlinked source.
	LinkSymlink LinkMethod = "symlink"
	// LinkHardlink records a hardlinked source.
	LinkHardlink LinkMethod = "hardlink"
	// LinkCopy records a private copied source.
	LinkCopy LinkMethod = "copy"
)

// LinkOperations supplies filesystem operations for LinkOrCopyWith.
type LinkOperations struct {
	Symlink        func(string, string) error
	Hardlink       func(string, string) error
	RestrictToUser func(string) error
	Copy           func(io.Writer, io.Reader) (int64, error)
}

// LinkOrCopy stages auth material by symlink, hardlink, then owner-private copy.
func LinkOrCopy(src, dst string) (LinkMethod, error) {
	return LinkOrCopyWith(src, dst, LinkOperations{
		Symlink:        os.Symlink,
		Hardlink:       os.Link,
		RestrictToUser: RestrictPrivateCopyToOwner,
		Copy:           io.Copy,
	})
}

// LinkOrCopyWith stages auth material with caller-supplied filesystem operations.
func LinkOrCopyWith(src, dst string, ops LinkOperations) (LinkMethod, error) {
	if ops.Symlink == nil {
		ops.Symlink = os.Symlink
	}
	if ops.Hardlink == nil {
		ops.Hardlink = os.Link
	}
	if ops.RestrictToUser == nil {
		ops.RestrictToUser = RestrictPrivateCopyToOwner
	}
	if ops.Copy == nil {
		ops.Copy = io.Copy
	}
	if symlinkErr := ops.Symlink(src, dst); symlinkErr == nil {
		return LinkSymlink, nil
	} else if hardlinkErr := ops.Hardlink(src, dst); hardlinkErr == nil {
		return LinkHardlink, nil
	} else if err := copyPrivate(src, dst, ops); err != nil {
		return "", fmt.Errorf("symlink: %v; hardlink: %v; copy: %w", symlinkErr, hardlinkErr, err)
	}
	return LinkCopy, nil
}

func copyPrivate(src, dst string, ops LinkOperations) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			if closeErr := out.Close(); err == nil {
				err = closeErr
			}
		}
		if err != nil {
			_ = os.Remove(dst)
		}
	}()
	if err = ops.RestrictToUser(dst); err != nil {
		return err
	}
	if _, err = ops.Copy(out, in); err != nil {
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	closed = true
	return nil
}
