//go:build windows

package main

import "os"

// hardKillPid is the windows counterpart of kill_unix_test.go: on windows
// os.FindProcess opens a real handle and Kill is TerminateProcess, the
// closest equivalent of SIGKILL. It does not reach the worker's own
// children; Job Objects own tree kill.
func hardKillPid(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
