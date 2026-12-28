//go:build !windows

package denygate

import (
	"fmt"
	"os"
	"syscall"
)

func platformDenyListPath() string { return "/etc/peerrobots/deny.conf" }

func checkDenyListOwnership(info os.FileInfo) error {
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("writable by group or other")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 {
		return fmt.Errorf("not owned by root")
	}
	return nil
}
