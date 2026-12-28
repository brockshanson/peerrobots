//go:build windows

package fsutil

import (
	"path/filepath"
	"strings"
)

// fixLongPath gives a path past MAX_PATH the \\?\ prefix a raw Win32 call
// needs. The os package does this for its own calls, but RenameReplace calls
// MoveFileEx directly. Paths short once absolute, or prefixed, stay as is;
// the 248 threshold is the one os uses (MAX_PATH minus room for an 8.3 name).
func fixLongPath(path string) string {
	if strings.HasPrefix(path, `\\?\`) {
		return path
	}
	abs, err := filepath.Abs(path)
	if err != nil || len(abs) < 248 {
		return path
	}
	if strings.HasPrefix(abs, `\\`) {
		return `\\?\UNC\` + abs[2:]
	}
	return `\\?\` + abs
}
