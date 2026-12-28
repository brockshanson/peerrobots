//go:build windows

package engage

import (
	"syscall"
	"testing"
	"time"
)

func slowProviderAttrs() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func slowProviderTreeSupported() bool { return false }

func waitForPIDGone(t *testing.T, pid int, timeout time.Duration) {}

func waitForLeaseProviderPID(t *testing.T, registryRoot, id string, timeout time.Duration) int {
	t.Fatal("unix-only provider tree helper invoked on Windows")
	return 0
}

func waitForPIDFile(t *testing.T, path string, timeout time.Duration) int {
	t.Fatal("unix-only provider tree helper invoked on Windows")
	return 0
}
