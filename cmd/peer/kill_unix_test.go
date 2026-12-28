//go:build unix

package main

import "syscall"

func hardKillPid(pid int) error {
	return syscall.Kill(pid, syscall.SIGKILL)
}
