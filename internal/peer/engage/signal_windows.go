//go:build windows

// signal_windows.go is the windows port of signal_unix.go's KILL senders.
// Windows has no SIGTERM equivalent (probe_windows.go's own doc comment
// makes the same observation about signal-0): TerminateProcess is the only
// lever, so sendTerminate and sendKill collapse to the same call. Linux is
// this package's measured and tuned target — the existing
// probe_unix.go/probe_windows.go split already carries that fence — so
// this file is kept only so the package builds on windows.
package engage

import (
	"syscall"

	"github.com/peerrobots/peerrobots/internal/peer/procjob"
)

const processTerminate = 0x0001

func sendTerminate(pid int) error {
	return sendKill(pid)
}

func sendKill(pid int) error {
	if pid <= 0 {
		return nil
	}
	h, err := syscall.OpenProcess(processTerminate, false, uint32(pid))
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)
	return syscall.TerminateProcess(h, 1)
}

// There is no graceful stage on windows: a detached worker has no console,
// so CTRL_BREAK cannot reach it, and terminate means kill.
func terminateEngagementTree(engagementID string) (found bool, err error) {
	return procjob.TerminateNamed(procjob.EngagementJobName(engagementID))
}

func processGroupLeader(int) bool { return false }

func terminateGroup(int) error { return nil }

func killGroup(int) error { return nil }
