package gemini

import (
	"io"
	"os"

	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
)

type linkMethod = outerfence.LinkMethod

const (
	linkSymlink  = outerfence.LinkSymlink
	linkHardlink = outerfence.LinkHardlink
	linkCopy     = outerfence.LinkCopy
)

var (
	symlinkFile            = os.Symlink
	hardlinkFile           = os.Link
	restrictPrivateCopyACL = outerfence.RestrictPrivateCopyToOwner
	copyFileContent        = io.Copy
)

func linkOrCopy(src, dst string) (linkMethod, error) {
	return outerfence.LinkOrCopyWith(src, dst, outerfence.LinkOperations{
		Symlink:        symlinkFile,
		Hardlink:       hardlinkFile,
		RestrictToUser: restrictPrivateCopyACL,
		Copy:           copyFileContent,
	})
}

// Versioned OAuth credentials stay in the real HOME; the scoped HOME has only a symlink.
func linkOnly(src, dst string) (linkMethod, error) {
	if err := symlinkFile(src, dst); err != nil {
		return "", err
	}
	return linkSymlink, nil
}
