package seatpaths

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// StoreTree is the directory inside a store entry that holds the seat's files.
const StoreTree = "tree"

// StoreRoot is the per-user directory that holds peer's own copies of seat
// CLIs. It is data rather than configuration, and on Windows it must not roam:
// a roaming profile would sync hundreds of megabytes between machines.
func StoreRoot(getenv func(string) string, home func() (string, error)) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if root := getenv("XDG_DATA_HOME"); filepath.IsAbs(root) {
		return filepath.Join(root, "peerrobots", "seats"), nil
	}
	if runtime.GOOS == "windows" {
		if root := getenv("LOCALAPPDATA"); filepath.IsAbs(root) {
			return filepath.Join(root, "peerrobots", "seats"), nil
		}
	}
	if home == nil {
		home = func() (string, error) {
			if h := getenv("HOME"); h != "" {
				return h, nil
			}
			return os.UserHomeDir()
		}
	}
	h, err := home()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(h) {
		return "", errors.New("the home directory is not an absolute path")
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(h, "Library", "Application Support", "peerrobots", "seats"), nil
	case "windows":
		return filepath.Join(h, "AppData", "Local", "peerrobots", "seats"), nil
	}
	return filepath.Join(h, ".local", "share", "peerrobots", "seats"), nil
}

// StoreRef is the store entry that a path points into.
type StoreRef struct {
	Dir  string
	Seat string
	ID   string
	Rel  string
}

// ParseStorePath recognizes a path inside a store entry by its shape,
// …/peerrobots/seats/<seat>/<id>/tree/<rel>. It ignores where the store root
// is now, so a pin written under another XDG_DATA_HOME is still checked.
func ParseStorePath(path string) (StoreRef, bool) {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(path)), "/")
	for i := len(parts) - 4; i >= 2; i-- {
		if parts[i+2] != StoreTree || parts[i-1] != "seats" || parts[i-2] != "peerrobots" || !validID(parts[i+1]) {
			continue
		}
		return StoreRef{
			Dir:  filepath.FromSlash(strings.Join(parts[:i+2], "/")),
			Seat: parts[i],
			ID:   parts[i+1],
			Rel:  strings.Join(parts[i+3:], "/"),
		}, true
	}
	return StoreRef{}, false
}

func validID(id string) bool {
	if len(id) != 64 {
		return false
	}
	return strings.Trim(id, "0123456789abcdef") == ""
}
