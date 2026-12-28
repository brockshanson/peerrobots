//go:build !darwin

package agyfreeze

import (
	"fmt"
	"os"
	"path/filepath"
)

// Freeze is the portable fallback where darwin's immutable flag is absent.
// The program and its peer-owned staging directory are both read-only: 0555
// on the file denies truncate-write, while 0555 on the directory denies the
// updater's rename-over/unlink shape. Pin.Verify remains the proof layer.
func Freeze(path string) error {
	if err := os.Chmod(path, 0o555); err != nil {
		return fmt.Errorf("chmod frozen program %s to 0555: %w", path, err)
	}
	if err := os.Chmod(filepath.Dir(path), 0o555); err != nil {
		return fmt.Errorf("chmod frozen program directory %s to 0555: %w", filepath.Dir(path), err)
	}
	return nil
}

// Unfreeze restores modes under peer's ownership so Teardown can remove the
// private staging directory after a completed or refused spawn.
func Unfreeze(path string) error {
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("restore frozen program directory %s to 0700: %w", filepath.Dir(path), err)
	}
	if err := os.Chmod(path, 0o755); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("restore frozen program %s to 0755: %w", path, err)
	}
	return nil
}

func freezeTreePath(path string, _ bool) error {
	if err := os.Chmod(path, 0o555); err != nil {
		return fmt.Errorf("chmod frozen tree path %s to 0555: %w", path, err)
	}
	return nil
}

func unfreezeTreePath(path string, isDir bool) error {
	mode := os.FileMode(0o755)
	if isDir {
		mode = 0o700
	}
	if err := os.Chmod(path, mode); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("restore frozen tree path %s: %w", path, err)
	}
	return nil
}
