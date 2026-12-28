//go:build windows

package denygate

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func platformDenyListPath() string {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		root = `C:\ProgramData`
	}
	return filepath.Join(root, "peerrobots", "deny.conf")
}

func checkDenyListOwnership(os.FileInfo) error { return nil }
