package gemini

import (
	"os"
	"path/filepath"
	"syscall"
)

var onlyRootCanReplace = func(path string) bool {
	if os.Geteuid() == 0 || !filepath.IsAbs(path) || path != filepath.Clean(path) {
		return false
	}
	for ; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil {
			return false
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != 0 || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o022 != 0 {
			return false
		}
		if path == filepath.Dir(path) {
			return true
		}
	}
}
