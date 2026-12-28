package supervisor

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

const (
	helperEnvVar             = "PEER_SUPERVISOR_KILLTEST_HELPER"
	helperLeaseDirEnvVar     = "PEER_SUPERVISOR_KILLTEST_LEASE_DIR"
	helperEngagementIDEnvVar = "PEER_SUPERVISOR_KILLTEST_ENGAGEMENT_ID"
)

// TestMain intercepts the re-exec BEFORE go test's normal harness runs, so
// the child's stdout carries ONLY the single readiness line this test
// reads — no PASS/FAIL/testing framework noise to parse around.
func TestMain(m *testing.M) {
	if os.Getenv(helperEnvVar) == "1" {
		runKillTestHelper()
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func runKillTestHelper() {
	leaseDir := os.Getenv(helperLeaseDirEnvVar)
	engagementID := os.Getenv(helperEngagementIDEnvVar)
	if leaseDir == "" || engagementID == "" {
		fmt.Fprintln(os.Stderr, "killtest helper: missing env vars")
		os.Exit(1)
	}
	_, _, err := Start(Options{
		EngagementID:  engagementID,
		DriverTier:    "cli",
		LeaseDir:      leaseDir,
		TTL:           5 * time.Minute,
		RenewInterval: time.Minute,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "killtest helper: Start:", err)
		os.Exit(1)
	}
	// Readiness signal: the lease is already on disk (Start returned),
	// so the parent reading this line is proof-by-construction that the
	// lease file exists — no polling, no sleep needed on the parent side.
	fmt.Fprintln(os.Stdout, "READY")
	_ = os.Stdout.Sync()
	select {}
}

func TestKillNineProducesAbandonedWithinOneTTL(t *testing.T) {
	if os.Getenv(helperEnvVar) == "1" {
		t.Skip("running as the killtest helper subprocess")
	}

	leaseDir := t.TempDir()
	const engagementID = "eng_kill9"

	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(),
		helperEnvVar+"=1",
		helperLeaseDirEnvVar+"="+leaseDir,
		helperEngagementIDEnvVar+"="+engagementID,
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper subprocess: %v", err)
	}

	reader := bufio.NewReader(stdout)
	line, err := reader.ReadString('\n')
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("read readiness line: %v", err)
	}
	if strings.TrimSpace(line) != "READY" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("unexpected readiness line %q", line)
	}

	lease, err := LoadLease(leaseDir, engagementID)
	if err != nil {
		t.Fatalf("LoadLease: %v", err)
	}
	if lease == nil {
		t.Fatal("helper signalled READY but no lease file exists")
	}
	if lease.Pid != cmd.Process.Pid {
		t.Fatalf("lease pid %d != subprocess pid %d — this test's kill target assumption is wrong", lease.Pid, cmd.Process.Pid)
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill -9 subprocess: %v", err)
	}
	// Wait for the OS to reap the child. Wait's error is expected (killed
	// processes report a non-zero/signal exit) — what matters is that it
	// RETURNED, which only happens after the kernel has reaped the pid.
	_ = cmd.Wait()

	expiresAt, err := lease.ExpiresAt()
	if err != nil {
		t.Fatalf("parse lease expiry: %v", err)
	}
	now := expiresAt.Add(time.Nanosecond)

	row := &registry.Row{EngagementID: engagementID, State: registry.StateInvoking}
	got := Evaluate(row, lease, now, DefaultPidProbe, lease.Host)
	if got != StateAbandoned {
		t.Fatalf("Evaluate() after a confirmed-dead pid at expiry+1ns = %q, want abandoned", got)
	}
}
