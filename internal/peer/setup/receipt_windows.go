//go:build windows

package setup

import "github.com/peerrobots/peerrobots/internal/peer/fsutil"

func restrictReceiptToOwner(path string) error {
	return fsutil.RestrictFileToCurrentUser(path)
}
