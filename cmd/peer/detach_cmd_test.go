package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/ledger"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/setup"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

const detachHelperEnv = "PEER_TEST_DETACH_HELPER"

const detachedWorkerDoneDirEnv = "PEER_TEST_DETACHED_WORKER_DONE_DIR"

const detachedWorkerExitGateEnv = "PEER_TEST_DETACHED_WORKER_EXIT_GATE"

func init() {
	dir := os.Getenv(detachedWorkerDoneDirEnv)
	if dir == "" {
		return
	}
	detachedWorkerExitHook = func(engagementID string) {
		if filepath.Base(engagementID) != engagementID {
			return
		}
		if os.Getenv(detachedWorkerExitGateEnv) == "1" {
			waitForExitRelease(filepath.Join(dir, engagementID+".release"))
		}
		_ = os.WriteFile(filepath.Join(dir, engagementID+".done"), []byte(strconv.Itoa(os.Getpid())), 0o600)
	}
}

func waitForExitRelease(path string) {
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

const sleeperEnv = "PEER_TEST_SLEEPER"

func TestMain(m *testing.M) {
	doctorRehearse = nil
	os.Unsetenv("PEER_COPILOT_BIN")
	doctorLinuxSetup = func() setup.AppArmorEnv {
		e := setup.DefaultAppArmorEnv(runtime.GOOS)
		e.Root = filepath.Join(os.TempDir(), "peer-test-no-linux-setup")
		return e
	}
	procwall.CheckSaved = func() error { return nil }
	if os.Getenv("PEER_HIRE_ACTOR") == "" {
		os.Setenv("PEER_HIRE_ACTOR", "fixture/peer-hire")
	}
	readLedgerMeter = func(context.Context) (ledger.Meter, error) {
		return nil, errors.New("test: live codexbar meter disabled")
	}
	if os.Getenv(sleeperEnv) == "1" {
		time.Sleep(2 * time.Minute)
		os.Exit(0)
	}
	if os.Getenv(detachHelperEnv) == "1" {
		resolveAskLauncher = resolveDetachTestLauncher
		if os.Getenv("PEER_TEST_WAVE_J_MULTI") == "1" {
			resolveAskLauncher = resolveMultiProcessLauncher
		}
		if os.Getenv("PEER_TEST_ASK_JSON_MODE") != "" {
			resolveAskLauncher = resolveJSONTestLauncher
		}
		resolveHireLauncher = resolveHireDetachTestLauncher
		if os.Getenv("PEER_TEST_BRIEF_CAPTURE") != "" {
			resolveAskLauncher = resolveBriefDetachAskLauncher
			resolveHireLauncher = resolveBriefDetachHireLauncher
		}
		// For the mid-fan-out spawn failure case, this env var is set on the PARENT process's env
		// (hireDetachHarness. runDetachedHire), and it is THAT process -- not the outer `go test`
		// process running the e2e -- whose startHireWorkerProcess calls need faking, since
		// spawnDetachedHireWorker runs inside it. A package-level var assigned in the outer test
		// process never crosses the exec.Command boundary; only env does.
		if failAt := os.Getenv(hireSpawnFailAtEnv); failAt != "" {
			if n, err := strconv.Atoi(failAt); err == nil && n > 0 {
				installHireSpawnFailureAt(n)
			}
		}
		installH3CLIProviderAndAuthorityFixtures()
		args := os.Args[1:]
		for i, arg := range args {
			if arg == "--" {
				args = args[i+1:]
				break
			}
		}
		os.Exit(run(args, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

type detachTestLauncher struct{}

func resolveDetachTestLauncher(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
	return &detachTestLauncher{}, model, effort, nil
}

func (l *detachTestLauncher) Seat() driver.SeatID { return "codex" }
func (l *detachTestLauncher) Tier() driver.Tier   { return driver.TierProcess }
func (l *detachTestLauncher) Capture(context.Context, io.Reader, *driver.Engagement) (*envelope.Envelope, error) {
	return nil, nil
}
func (l *detachTestLauncher) Fence(req fence.Request) (fence.Profile, error) {
	granted := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		enforcement := fence.Honor
		if slat == fence.SlatFS {
			enforcement = fence.Enforced
		}
		granted[slat] = fence.SlatProfile{Mode: req[slat], Enforcement: enforcement}
	}
	return granted, nil
}
func (l *detachTestLauncher) Resume(context.Context, *driver.Engagement, string) (*envelope.Envelope, error) {
	return nil, nil
}
func (l *detachTestLauncher) Invoke(_ context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	releasePath := os.Getenv("PEER_TEST_DETACH_RELEASE")
	deadline := time.Now().Add(detachedTestWait)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(releasePath); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(releasePath); err != nil {
		return nil, err
	}
	sentinel := os.Getenv("PEER_TEST_DETACH_SENTINEL")
	if err := os.WriteFile(sentinel, []byte(e.EngagementID), 0o644); err != nil {
		return nil, err
	}
	ref, err := blob.Write(os.Getenv("PEER_BLOB_ROOT"), []byte("detached response"))
	if err != nil {
		return nil, err
	}
	if e.Workdir != nil && *e.Workdir != "" {
		if err := os.WriteFile(filepath.Join(*e.Workdir, e.EngagementID+".result"), []byte("detached response"), 0o644); err != nil {
			return nil, err
		}
	}
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    e.EngagementID,
		Turn:            e.Turn,
		Seat:            string(e.Seat),
		DriverTier:      string(l.Tier()),
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel(e.ModelRequested),
		Usage:           envelope.UnreportedUsage(),
		Response:        &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes},
		StartedAt:       time.Now().UTC().Format(time.RFC3339),
		EndedAt:         time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func TestAskDetach_ReexecsWorkerAfterParentExits(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	releasePath := filepath.Join(root, "release-provider")
	sentinelPath := filepath.Join(root, "provider-engagement-id")
	envelopeRoot := filepath.Join(root, "envelopes")
	workerDoneDir := filepath.Join(root, "worker-done")
	if err := os.MkdirAll(workerDoneDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("test binary: %v", err)
	}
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
		detachedWorkerDoneDirEnv+"="+workerDoneDir,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		t.Fatalf("detached parent failed: %v; stderr=%s", err, stderr.String())
	}
	engagementID := strings.TrimSpace(string(stdout))
	if !strings.HasPrefix(engagementID, "eng_") {
		t.Fatalf("detach stdout=%q, want durable engagement id only", stdout)
	}

	// cmd.Output returned only because the parent's stdout pipe reached EOF;
	// the child has no inherited stdout and must still be in its provider wait.
	waitForDetachedState(t, registryRoot, engagementID, registry.StateInvoking)
	if _, err := os.Stat(sentinelPath); !os.IsNotExist(err) {
		t.Fatalf("provider ran before parent exit witness (sentinel stat=%v)", err)
	}
	if err := os.WriteFile(releasePath, []byte("parent exited"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitForWrittenFile(t, sentinelPath)
	if got, err := os.ReadFile(sentinelPath); err != nil || string(got) != engagementID {
		t.Fatalf("provider echo=%q err=%v, want parent handle %q", got, err, engagementID)
	}
	waitForDetachedTerminalState(t, registryRoot, engagementID, registry.StateIdle, workerDoneDir)
	if _, err := os.Stat(filepath.Join(envelopeRoot, engagementID+".stderr.log")); err != nil {
		t.Fatalf("detached child stderr log missing: %v", err)
	}
}

const detachedTestWait = 60 * time.Second

func waitForDetachedState(t *testing.T, root, id string, want registry.State) {
	t.Helper()
	deadline := time.Now().Add(detachedTestWait)
	for time.Now().Before(deadline) {
		row, err := registry.LoadForReading(root, id)
		if err == nil && row.State == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	row, err := registry.LoadForReading(root, id)
	t.Fatalf("engagement %s never reached %s; final row=%+v err=%v", id, want, row, err)
}

func waitForDetachedTerminalState(t *testing.T, root, id string, want registry.State, workerDoneDir string) {
	t.Helper()
	if want != registry.StateIdle && want != registry.StateError && want != registry.StateRetired {
		t.Fatalf("state %s is not terminal", want)
	}
	waitForDetachedState(t, root, id, want)
	waitForDetachedQuiescence(t, root, workerDoneDir, id)
}

// A killed worker cannot execute the deferred done receipt. Its PID was read
// from the live lease before ask kill signalled it, so the kernel probe is the
// corresponding exit witness for the retired path.
func waitForDetachedWorkerExit(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(detachedTestWait)
	for time.Now().Before(deadline) {
		if !supervisor.DefaultPidProbe(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("detached worker pid %d did not exit", pid)
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(detachedTestWait)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("file %s never appeared", path)
}

func waitForWrittenFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(detachedTestWait)
	for time.Now().Before(deadline) {
		if fi, err := os.Stat(path); err == nil && fi.Size() > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("file %s was never written: os.WriteFile creates it empty first", path)
}

func waitForDetachedQuiescence(t *testing.T, root, workerDoneDir, id string) {
	t.Helper()
	deadline := time.Now().Add(detachedTestWait)
	// A missing sidecar is meaningful only after the matching start receipt.
	observedStart := false
	eventsPath := filepath.Join(filepath.Dir(root), "events", "events.jsonl")
	for time.Now().Before(deadline) {
		data, e := os.ReadFile(eventsPath)
		if e == nil {
			for _, line := range bytes.Split(data, []byte("\n")) {
				var event map[string]interface{}
				if json.Unmarshal(line, &event) == nil && event["engagement_id"] == id && event["event_type"] == "lease_renewed" {
					observedStart = true
					break
				}
			}
		}
		if observedStart {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !observedStart {
		t.Fatalf("terminal worker %s lacks known lease-start receipt", id)
	}
	if workerDoneDir == "" {
		t.Fatalf("terminal worker %s has no explicit worker-exit receipt directory", id)
	}
	if err := os.WriteFile(filepath.Join(workerDoneDir, id+".release"), []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	for time.Now().Before(deadline) {
		_, err := os.Stat(filepath.Join(root, id+".lease.json"))
		if os.IsNotExist(err) {
			for time.Now().Before(deadline) {
				done, doneErr := os.ReadFile(filepath.Join(workerDoneDir, id+".done"))
				if doneErr == nil {
					receipt := strings.TrimSpace(string(done))
					if receipt == "" {
						time.Sleep(5 * time.Millisecond)
						continue
					}
					pid, parseErr := strconv.Atoi(receipt)
					if parseErr != nil || pid <= 0 {
						t.Fatalf("terminal worker %s wrote an invalid exit receipt %q: %v", id, receipt, parseErr)
					}
					waitForDetachedWorkerExit(t, pid)
					return
				}
				if !os.IsNotExist(doneErr) {
					t.Fatal(doneErr)
				}
				time.Sleep(5 * time.Millisecond)
			}
			t.Fatalf("terminal worker %s released its lease but did not exit", id)
		}
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("terminal worker %s never released its lease", id)
}
