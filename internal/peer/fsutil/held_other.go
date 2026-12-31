//go:build !windows

package fsutil

func heldOpen(error) bool { return false }

func transientDenial(error) bool { return false }
