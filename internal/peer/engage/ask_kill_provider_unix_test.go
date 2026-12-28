//go:build unix

package engage

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func slowProviderAttrs() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

func slowProviderTreeSupported() bool { return true }

func waitForPIDGone(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err == nil || err == syscall.ESRCH {
		t.Fatalf("provider child pid=%d remained live after ask kill", pid)
	} else {
		t.Fatalf("probe provider child pid=%d after ask kill: %v", pid, err)
	}
}

func waitForLeaseProviderPID(t *testing.T, registryRoot, id string, timeout time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		lease, err := supervisor.LoadLease(registryRoot, id)
		if err == nil && lease != nil && lease.ProviderPid != nil && *lease.ProviderPid > 0 {
			return *lease.ProviderPid
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("lease for %s never recorded provider pid", id)
	return 0
}

func waitForPIDFile(t *testing.T, path string, timeout time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
			if parseErr == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("provider child pid file %s never appeared", path)
	return 0
}
