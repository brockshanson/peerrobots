//go:build !windows

package stateroot

import "golang.org/x/sys/unix"

// Access checks ACLs and read-only mounts without touching cwd during reads.
func cwdWritable(cwd string) bool { return unix.Access(cwd, unix.W_OK|unix.X_OK) == nil }
