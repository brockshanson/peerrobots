package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/status"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func TestAskDetach_LeaseTracksRealGrandchild(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	envelopeRoot := filepath.Join(root, "envelopes")
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("test binary: %v", err)
	}

	releasePath := filepath.Join(root, "release-provider")
	sentinelPath := filepath.Join(root, "provider-engagement-id")

	harnessPid := os.Getpid()
	cmd := exec.Command(bin, "-test.run=^$", "--", "ask", "--detach", "codex", "do detached work")
	cmd.Env = append(os.Environ(),
		detachHelperEnv+"=1",
		"PEER_REGISTRY_ROOT="+registryRoot,
		"PEER_BLOB_ROOT="+filepath.Join(root, "blobs"),
		"PEER_ENVELOPE_ROOT="+envelopeRoot,
		"PEER_SCRATCH_ROOT="+filepath.Join(root, "scratch"),
		"PEERROBOTS_LOG_DIR="+filepath.Join(root, "events"),
		"PEER_TEST_DETACH_RELEASE="+releasePath,
		"PEER_TEST_DETACH_SENTINEL="+sentinelPath,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		t.Fatalf("detached parent failed: %v; stderr=%s", err, stderr.String())
	}
	parentPid := cmd.Process.Pid
	engagementID := strings.TrimSpace(string(stdout))
	if !strings.HasPrefix(engagementID, "eng_") {
		t.Fatalf("detach stdout=%q, want durable engagement id only", stdout)
	}

	// Best-effort kill on any exit path (including a t.Fatalf above): a
	// mid-test failure must not leak the session-detached grandchild
	var leaseForCleanup *supervisor.Lease
	defer func() {
		if leaseForCleanup != nil {
			_ = hardKillPid(leaseForCleanup.Pid)
		}
	}()

	lease := waitForLease(t, registryRoot, engagementID)
	leaseForCleanup = lease

	if lease.Pid == harnessPid || lease.Pid == parentPid {
		t.Fatalf("lease.Pid=%d equals harness pid=%d or parent pid=%d -- vacuous", lease.Pid, harnessPid, parentPid)
	}

	waitForDetachedState(t, registryRoot, engagementID, registry.StateInvoking)

	if lease.RenewalCount < 1 {
		t.Fatalf("lease.RenewalCount = %d, want >= 1", lease.RenewalCount)
	}
	wantHost, herr := os.Hostname()
	if herr != nil {
		wantHost = "unknown"
	}
	if lease.Host != wantHost {
		t.Fatalf("lease.Host = %q, want %q", lease.Host, wantHost)
	}

	expiresAt, err := lease.ExpiresAt()
	if err != nil {
		t.Fatalf("lease.ExpiresAt: %v", err)
	}

	realNowReport, err := status.Query(status.Options{
		RegistryRoot: registryRoot,
		EngagementID: engagementID,
		Probe:        pidIsLiveNonZombieForTest,
	})
	if err != nil {
		t.Fatalf("status.Query at real now: %v", err)
	}
	if len(realNowReport.Snapshots) != 1 {
		t.Fatalf("status.Query at real now returned %d rows, want 1", len(realNowReport.Snapshots))
	}
	if got := realNowReport.Snapshots[0].LeaseState; got != supervisor.StateInvoking {
		t.Fatalf("status.Query at real now = %q, want invoking (G5)", got)
	}
	if !time.Now().Before(expiresAt) {
		t.Fatalf("lease already expired at real now: expiresAt=%v", expiresAt)
	}

	simulatedNow := expiresAt.Add(1 * time.Nanosecond)
	preKillReport, err := status.Query(status.Options{
		RegistryRoot: registryRoot,
		EngagementID: engagementID,
		Now:          func() time.Time { return simulatedNow },
		Probe:        pidIsLiveNonZombieForTest,
	})
	if err != nil {
		t.Fatalf("status.Query at expiry+1ns (pre-kill): %v", err)
	}
	if got := preKillReport.Snapshots[0].LeaseState; got != supervisor.StateSuspect {
		t.Fatalf("G2 control: status.Query(Now=expiresAt+1ns) with pid alive = %q, want suspect (if this fails, G1 below proves nothing)", got)
	}

	if err := hardKillPid(lease.Pid); err != nil {
		t.Fatalf("SIGKILL grandchild pid %d: %v", lease.Pid, err)
	}
	waitForPidDead(t, lease.Pid)
	if !supervisor.DefaultPidProbe(lease.Pid) {
		productionPostKillReport, err := status.Query(status.Options{
			RegistryRoot: registryRoot,
			EngagementID: engagementID,
			Now:          func() time.Time { return simulatedNow },
		})
		if err != nil {
			t.Fatalf("status.Query at expiry+1ns (post-kill, production probe): %v", err)
		}
		if got := productionPostKillReport.Snapshots[0].LeaseState; got != supervisor.StateAbandoned {
			t.Fatalf("G1 production probe: status.Query(Now=expiresAt+1ns) after SIGKILL = %q, want abandoned", got)
		}
	}

	postKillReport, err := status.Query(status.Options{
		RegistryRoot: registryRoot,
		EngagementID: engagementID,
		Now:          func() time.Time { return simulatedNow },
		Probe:        pidIsLiveNonZombieForTest,
	})
	if err != nil {
		t.Fatalf("status.Query at expiry+1ns (post-kill): %v", err)
	}
	if got := postKillReport.Snapshots[0].LeaseState; got != supervisor.StateAbandoned {
		t.Fatalf("G1: status.Query(Now=expiresAt+1ns) after SIGKILL = %q, want abandoned", got)
	}

	if _, err := os.Stat(sentinelPath); !os.IsNotExist(err) {
		t.Fatalf("provider ran despite no release file (sentinel stat err=%v) -- grandchild was not live-but-silent as designed", err)
	}
}

func waitForLease(t *testing.T, registryRoot, engagementID string) *supervisor.Lease {
	t.Helper()
	deadline := time.Now().Add(detachedTestWait)
	for time.Now().Before(deadline) {
		lease, err := supervisor.LoadLease(registryRoot, engagementID)
		if err != nil {
			t.Fatalf("LoadLease: %v", err)
		}
		if lease != nil {
			return lease
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("lease for %s never appeared within deadline", engagementID)
	return nil
}

// waitForPidDead polls the test harness's dead-or-zombie check until a pid
// has ended. On Linux, syscall.Kill(pid, 0) (the production PidProbe) still
// succeeds for an unreaped zombie: the pid has ended even though PID 1 has
// not reaped its table entry. This is intentionally test-only; the evaluator
// must retain DefaultPidProbe's documented production semantics.
// The grandchild is session-detached (Setsid: true, main.go:304), so
// nothing in this process tree holds an *os.Process it can Wait() on.
func waitForPidDead(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(detachedTestWait)
	for time.Now().Before(deadline) {
		if pidIsDeadOrZombieForTest(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pid %d is still alive and non-zombie after SIGKILL", pid)
}

func pidIsDeadOrZombieForTest(pid int) bool {
	return pidIsDeadOrZombie(pid, supervisor.DefaultPidProbe, runtime.GOOS, func(pid int) ([]byte, error) {
		return os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	})
}

func pidIsLiveNonZombieForTest(pid int) bool {
	return !pidIsDeadOrZombieForTest(pid)
}

func pidIsDeadOrZombie(pid int, probe func(int) bool, goos string, readProcStat func(int) ([]byte, error)) bool {
	if !probe(pid) {
		return true
	}
	if goos != "linux" {
		return false
	}
	stat, err := readProcStat(pid)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return !probe(pid)
		}
		return false
	}
	i := bytes.LastIndexByte(stat, ')')
	return i >= 0 && i+2 < len(stat) && stat[i+2] == 'Z'
}

func TestPidIsDeadOrZombie(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		probeLive  []bool
		goos       string
		stat       string
		readErr    error
		wantRead   bool
		wantProbes int
		want       bool
	}{
		{
			name:       "absent pid",
			probeLive:  []bool{false},
			goos:       "linux",
			wantProbes: 1,
			want:       true,
		},
		{
			name:       "live pid on non-linux does not read proc",
			probeLive:  []bool{true},
			goos:       "darwin",
			stat:       "42 (worker) Z 1 1 1 0\n",
			wantProbes: 1,
			want:       false,
		},
		{
			name:       "live non-zombie pid",
			probeLive:  []bool{true},
			goos:       "linux",
			stat:       "42 (worker) S 1 1 1 0\n",
			wantRead:   true,
			wantProbes: 1,
			want:       false,
		},
		{
			name:       "unreaped zombie pid",
			probeLive:  []bool{true},
			goos:       "linux",
			stat:       "42 (worker) Z 1 1 1 0\n",
			wantRead:   true,
			wantProbes: 1,
			want:       true,
		},
		{
			name:       "unreadable proc stat fails closed",
			probeLive:  []bool{true},
			goos:       "linux",
			readErr:    errors.New("proc stat unreadable"),
			wantRead:   true,
			wantProbes: 1,
			want:       false,
		},
		{
			name:       "reaped after proc read is dead",
			probeLive:  []bool{true, false},
			goos:       "linux",
			readErr:    fs.ErrNotExist,
			wantRead:   true,
			wantProbes: 2,
			want:       true,
		},
		{
			name:       "missing proc for live pid remains alive",
			probeLive:  []bool{true, true},
			goos:       "linux",
			readErr:    fs.ErrNotExist,
			wantRead:   true,
			wantProbes: 2,
			want:       false,
		},
		{
			name:       "malformed proc stat fails closed",
			probeLive:  []bool{true},
			goos:       "linux",
			stat:       "not a proc stat",
			wantRead:   true,
			wantProbes: 1,
			want:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			read := false
			probeCalls := 0
			got := pidIsDeadOrZombie(42, func(int) bool {
				resultIndex := probeCalls
				probeCalls++
				if resultIndex >= len(tt.probeLive) {
					t.Fatalf("probe called %d times, only %d result(s) configured", probeCalls, len(tt.probeLive))
				}
				return tt.probeLive[resultIndex]
			}, tt.goos, func(pid int) ([]byte, error) {
				if pid != 42 {
					t.Fatalf("read proc stat for pid %d, want 42", pid)
				}
				read = true
				if tt.readErr != nil {
					return nil, tt.readErr
				}
				return []byte(tt.stat), nil
			})
			if got != tt.want {
				t.Fatalf("pidIsDeadOrZombie() = %v, want %v", got, tt.want)
			}
			if read != tt.wantRead {
				t.Fatalf("proc stat read = %v, want %v", read, tt.wantRead)
			}
			if probeCalls != tt.wantProbes {
				t.Fatalf("probe calls = %d, want %d", probeCalls, tt.wantProbes)
			}
		})
	}
}
