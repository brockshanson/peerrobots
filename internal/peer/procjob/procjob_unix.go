//go:build !windows

package procjob

import "os/exec"

// Job is a handle on a process tree. On unix it carries nothing: callers
// kill by process group there.
type Job struct{}

// Start starts cmd. On unix it is cmd.Start(); the returned Job is nil.
func Start(cmd *exec.Cmd) (*Job, error) { return nil, cmd.Start() }

// StartContained starts cmd; Unix callers must explicitly configure their own
// process group and group cleanup, because this Job carries no Unix containment.
func StartContained(cmd *exec.Cmd) (*Job, error) { return nil, cmd.Start() }

// Terminate is a no-op on unix.
func (*Job) Terminate() error { return nil }

// Close is a no-op on unix.
func (*Job) Close() error { return nil }

// JoinNamed is a no-op on unix.
func JoinNamed(name string) (*Job, error) { return nil, nil }

// TerminateNamed is a no-op on unix and reports that no job was found.
func TerminateNamed(name string) (bool, error) { return false, nil }
