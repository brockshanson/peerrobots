//go:build !windows

package gemini

import (
	"io/fs"
	"syscall"
)

func sharesItsFile(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return !ok || st.Nlink > 1
}
