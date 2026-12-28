//go:build unix

// signal_unix.go gives KILL its own SIGTERM/SIGKILL senders, following the
// exact discipline internal/peer/supervisor/probe_unix.go already
// established for liveness probing: a raw syscall.Kill, never
// os.Process/os.FindProcess. That file's doc comment explains why in full
// (Go 1.23's automatic zombie-reaping poisons os.Process's cached liveness
// state for a pid this same binary reaped elsewhere via exec.Cmd.Wait());
// the same poisoned cache would make os.Process.Signal/Kill unreliable for
// actually terminating a process, not just for probing it, so this file
// bypasses it for the identical reason.
package engage

import "syscall"

func sendTerminate(pid int) error {
	if pid <= 0 {
		return nil
	}
	return syscall.Kill(pid, syscall.SIGTERM)
}

func sendKill(pid int) error {
	if pid <= 0 {
		return nil
	}
	return syscall.Kill(pid, syscall.SIGKILL)
}

func terminateEngagementTree(string) (found bool, err error) { return false, nil }

func processGroupLeader(pid int) bool {
	pgid, err := syscall.Getpgid(pid)
	return err == nil && pgid == pid
}

// terminateGroup sends SIGTERM to every process in group pgid. A group that
// has already emptied is not an error.
func terminateGroup(pgid int) error { return signalGroup(pgid, syscall.SIGTERM) }

func killGroup(pgid int) error { return signalGroup(pgid, syscall.SIGKILL) }

func signalGroup(pgid int, sig syscall.Signal) error {
	if pgid <= 0 {
		return nil
	}
	if err := syscall.Kill(-pgid, sig); err != nil && err != syscall.ESRCH {
		return err
	}
	return nil
}
