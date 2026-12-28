//go:build unix

// Unix-only by design: the orphan helper execs `sleep` and kills by
// process group; the windows orphan case (Job Objects) is a separate,
// not-yet-covered scenario.

package status

import (
	"bufio"
	"fmt"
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

const (
	orphanHelperEnvVar       = "PEER_STATUS_ORPHANTEST_HELPER"
	orphanLeaseDirEnvVar     = "PEER_STATUS_ORPHANTEST_LEASE_DIR"
	orphanEngagementIDEnvVar = "PEER_STATUS_ORPHANTEST_ENGAGEMENT_ID"
)

func TestMain(m *testing.M) {
	if os.Getenv(orphanHelperEnvVar) == "1" {
		runOrphanTestHelper()
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func runOrphanTestHelper() {
	leaseDir := os.Getenv(orphanLeaseDirEnvVar)
	engagementID := os.Getenv(orphanEngagementIDEnvVar)
	if leaseDir == "" || engagementID == "" {
		fmt.Fprintln(os.Stderr, "orphan helper: missing env vars")
		os.Exit(1)
	}

	child := exec.Command("sleep", "300")
	if err := child.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "orphan helper: start child:", err)
		os.Exit(1)
	}

	handle, _, err := supervisor.Start(supervisor.Options{
		EngagementID:  engagementID,
		DriverTier:    "cli",
		LeaseDir:      leaseDir,
		TTL:           5 * time.Minute,
		RenewInterval: time.Minute,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "orphan helper: supervisor.Start:", err)
		os.Exit(1)
	}
	// The immediate out-of-cycle rewrite means the pid is durable on disk
	// before this function does anything else — no window where a kill
	// between here and the next periodic renewal would lose it.
	handle.SetProviderPid(child.Process.Pid)

	row := baseRow(engagementID, registry.StateInvoking)
	if err := registry.Create(leaseDir, row); err != nil {
		fmt.Fprintln(os.Stderr, "orphan helper: registry.Create:", err)
		os.Exit(1)
	}

	fmt.Fprintf(os.Stdout, "READY %d\n", child.Process.Pid)
	_ = os.Stdout.Sync()
	select {}
}

func TestOrphanCase_PeerKilledProviderChildAlive_StatusReportsSuspectWithChildPresent(t *testing.T) {
	if os.Getenv(orphanHelperEnvVar) == "1" {
		t.Skip("running as the orphan-test helper subprocess")
	}

	leaseDir := t.TempDir()
	const engagementID = "eng_c3ji4ji"

	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(),
		orphanHelperEnvVar+"=1",
		orphanLeaseDirEnvVar+"="+leaseDir,
		orphanEngagementIDEnvVar+"="+engagementID,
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
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) != 2 || fields[0] != "READY" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("unexpected readiness line %q", line)
	}
	childPid, err := strconv.Atoi(fields[1])
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("readiness line %q did not carry a valid child pid: %v", line, err)
	}

	lease, err := supervisor.LoadLease(leaseDir, engagementID)
	if err != nil {
		t.Fatalf("LoadLease: %v", err)
	}
	if lease == nil {
		t.Fatal("helper signalled READY but no lease file exists")
	}
	if lease.ProviderPid == nil || *lease.ProviderPid != childPid {
		t.Fatalf("lease.ProviderPid = %v, want %d (SetProviderPid's immediate rewrite did not land)", lease.ProviderPid, childPid)
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill -9 helper subprocess: %v", err)
	}
	_ = cmd.Wait()

	if !supervisor.DefaultPidProbe(childPid) {
		t.Fatalf("child pid %d did not survive the helper's SIGKILL — test setup invalid, not a defect in the code under test", childPid)
	}
	t.Cleanup(func() {
		if p, err := os.FindProcess(childPid); err == nil {
			_ = p.Kill()
		}
	})

	expiresAt, err := lease.ExpiresAt()
	if err != nil {
		t.Fatalf("parse lease expiry: %v", err)
	}
	now := expiresAt.Add(time.Nanosecond)

	report, err := Query(Options{
		RegistryRoot: leaseDir,
		LeaseDir:     leaseDir,
		LogDir:       filepath.Join(leaseDir, "no-events"),
		Now:          func() time.Time { return now },
		Host:         lease.Host,
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 {
		t.Fatalf("got %d snapshots, want 1: %+v", len(report.Snapshots), report.Snapshots)
	}
	snap := report.Snapshots[0]

	if snap.LeaseState != supervisor.StateSuspect {
		t.Fatalf("LeaseState = %q, want %q (peer dead + lease expired would normally be abandoned; the orphan case must degrade to suspect, never authorize reaping)", snap.LeaseState, supervisor.StateSuspect)
	}
	if !snap.ProviderChildKnown {
		t.Fatal("ProviderChildKnown = false, want true (same host, provider pid recorded)")
	}
	if !snap.ProviderChildPresent {
		t.Fatal("ProviderChildPresent = false, want true — the child is alive; this is exactly what makes the orphan case visible")
	}
	if snap.ProviderPid == nil || *snap.ProviderPid != childPid {
		t.Fatalf("Snapshot.ProviderPid = %v, want %d", snap.ProviderPid, childPid)
	}
	if snap.ProviderChildSeenAt == "" {
		t.Fatal("ProviderChildSeenAt is empty, want the renewal-time stamp from SetProviderPid's immediate rewrite")
	}

	human := FormatDetail(report)
	for _, forbidden := range []string{"stuck", "orphan", "hung"} {
		if strings.Contains(strings.ToLower(human), forbidden) {
			t.Fatalf("FormatDetail output contains verdict word %q — status output must never carry a verdict:\n%s", forbidden, human)
		}
	}
	jsonOut, err := FormatJSON(report)
	if err != nil {
		t.Fatalf("FormatJSON: %v", err)
	}
	for _, forbidden := range []string{"stuck", "orphan", "hung"} {
		if strings.Contains(strings.ToLower(jsonOut), forbidden) {
			t.Fatalf("FormatJSON output contains verdict word %q — status output must never carry a verdict:\n%s", forbidden, jsonOut)
		}
	}
}
