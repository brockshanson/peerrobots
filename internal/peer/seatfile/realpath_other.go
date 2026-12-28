//go:build !windows

package seatfile

import "path/filepath"

// RealPath returns path with every link followed.
func RealPath(path string) (string, error) { return filepath.EvalSymlinks(path) }
