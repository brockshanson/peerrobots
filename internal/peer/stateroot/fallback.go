package stateroot

import (
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"os"
	"path/filepath"
)

func defaultNoRepoFallback(cwd string) string { return defaultNoRepoFallbackWith(cwd, os.Getenv) }
func defaultNoRepoFallbackWith(cwd string, getenv func(string) string) string {
	return noRepoFallback(cwd, getenv, func() (string, error) {
		path, err := seatpaths.ConfigPath(getenv, func() (string, error) {
			if h := getenv("HOME"); h != "" {
				return h, nil
			}
			if h := getenv("USERPROFILE"); h != "" {
				return h, nil
			}
			return "", os.ErrNotExist
		})
		if err != nil {
			return "", err
		}
		return filepath.Dir(filepath.Dir(path)), nil
	})
}
func noRepoFallback(cwd string, getenv func(string) string, userConfig func() (string, error)) string {
	if filepath.Dir(filepath.Clean(cwd)) != filepath.Clean(cwd) && cwdWritable(cwd) {
		return ""
	}
	root := getenv("XDG_CONFIG_HOME")
	if root == "" || !filepath.IsAbs(root) {
		var err error
		root, err = userConfig()
		if err != nil {
			return ""
		}
	}
	return filepath.Join(root, "peerrobots", "state")
}

// DirWritable reports whether a process can create entries in dir, honoring
// ACLs and read-only mounts, without writing anything.
func DirWritable(dir string) bool { return cwdWritable(dir) }
