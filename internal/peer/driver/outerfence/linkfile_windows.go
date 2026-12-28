//go:build windows

package outerfence

import "github.com/peerrobots/peerrobots/internal/peer/fsutil"

// RestrictPrivateCopyToOwner prevents an NTFS copy inheriting its directory ACL.
func RestrictPrivateCopyToOwner(path string) error {
	return fsutil.RestrictFileToCurrentUser(path)
}
