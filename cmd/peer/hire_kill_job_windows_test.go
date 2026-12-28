//go:build windows

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func TestHireKill_EndsEachVoiceTreeFromAnotherProcess(t *testing.T) {
	h := newHireDetachHarness(t)
	h.invokeTimeoutMS = 120000
	t.Setenv("PEER_TEST_HIRE_GRANDCHILD", "1")

	parent, _ := h.runDetachedHire(t, 2)
	row, err := registry.Load(h.registryRoot, parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(row.VoiceEngagementIDs) != 2 {
		t.Fatalf("parent %s has voices %v, want 2", parent, row.VoiceEngagementIDs)
	}

	var pids []int
	t.Cleanup(func() {
		for _, pid := range pids {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Kill()
			}
		}
	})
	for _, voice := range row.VoiceEngagementIDs {
		h.waitForState(t, voice, registry.StateInvoking)
		gc := waitForPidFile(t, filepath.Join(h.releaseDir, voice+".gcpid"))
		lease := waitForLeasePid(t, h.registryRoot, voice)
		pids = append(pids, gc, lease)
	}
	for _, pid := range pids {
		if !supervisor.DefaultPidProbe(pid) {
			t.Fatalf("pid %d is not alive before the kill; the test proves nothing", pid)
		}
	}

	kill := exec.Command(h.bin, "-test.run=^$", "--", "hire", "kill", parent)
	kill.Dir = h.repoRoot
	kill.Env = append(os.Environ(),
		detachHelperEnv+"=1",
		"PEER_HIRE_NO_BEAD=1",
		"PEER_REGISTRY_ROOT="+h.registryRoot,
		"PEER_BLOB_ROOT="+h.blobRoot,
		"PEER_ENVELOPE_ROOT="+h.envelopeRoot,
		"PEERROBOTS_LOG_DIR="+h.logDir,
	)
	var out bytes.Buffer
	kill.Stdout, kill.Stderr = &out, &out
	if err := kill.Run(); err != nil {
		t.Logf("hire kill exited %v (the tree check below is what this test asserts)\n%s", err, out.String())
	}

	deadline := time.Now().Add(detachedTestWait)
	for time.Now().Before(deadline) {
		alive := 0
		for _, pid := range pids {
			if supervisor.DefaultPidProbe(pid) {
				alive++
			}
		}
		if alive == 0 {
			for _, voice := range row.VoiceEngagementIDs {
				delete(h.workerIDs, voice)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, pid := range pids {
		if supervisor.DefaultPidProbe(pid) {
			t.Errorf("pid %d survived `peer hire kill %s`", pid, parent)
		}
	}
	t.Logf("hire kill output:\n%s", out.String())
}

func waitForPidFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(detachedTestWait)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no pid at %s", path)
	return 0
}

func waitForLeasePid(t *testing.T, leaseDir, engagementID string) int {
	t.Helper()
	deadline := time.Now().Add(detachedTestWait)
	for time.Now().Before(deadline) {
		if lease, err := supervisor.LoadLease(leaseDir, engagementID); err == nil && lease != nil && lease.Pid > 0 {
			return lease.Pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no lease pid for %s", engagementID)
	return 0
}
