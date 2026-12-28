//go:build unix

package engage

import (
	"os/exec"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func TestKillVoiceProcess_GroupSignalCountsWhenTreeDiesFirst(t *testing.T) {
	provider := exec.Command("sleep", "300")
	provider.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := provider.Start(); err != nil {
		t.Fatal(err)
	}
	pid := provider.Process.Pid
	reaped := make(chan struct{})
	go func() { _ = provider.Wait(); close(reaped) }()
	t.Cleanup(func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-reaped
	})

	leaseDir := t.TempDir()
	const id = "group-race"
	writeTestLease(t, leaseDir, id, pid)
	lease, err := supervisor.LoadLease(leaseDir, id)
	if err != nil {
		t.Fatal(err)
	}
	providerPid := pid
	lease.ProviderPid = &providerPid
	writeTestLeaseRecord(t, leaseDir, lease)

	var calls atomic.Int32
	preemptedProbe := func(p int) bool {
		if calls.Add(1) == 1 {
			return supervisor.DefaultPidProbe(p)
		}
		// Every later probe runs as if the killer had been descheduled
		// until the group signal finished the tree.
		select {
		case <-reaped:
		case <-time.After(5 * time.Second):
			t.Errorf("provider %d did not die from the group SIGTERM within 5s", p)
		}
		return supervisor.DefaultPidProbe(p)
	}

	signaled, kerr := killVoiceProcess(leaseDir, id, preemptedProbe, killGraceTerminate)
	if kerr != nil {
		t.Fatalf("killVoiceProcess error: %v", kerr)
	}
	if !signaled {
		t.Fatalf("killVoiceProcess = false after its own group SIGTERM ended the provider; want true (the tree was signalled)")
	}
}
