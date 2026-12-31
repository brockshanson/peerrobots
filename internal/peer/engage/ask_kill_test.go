package engage

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

type slowLauncher struct {
	seat                 driver.SeatID
	providerChildPIDPath string
	providerPID          func(int)
}

func (s *slowLauncher) Seat() driver.SeatID { return s.seat }
func (s *slowLauncher) Tier() driver.Tier   { return driver.TierProcess }
func (s *slowLauncher) SetProviderPidCallback(cb func(int)) {
	s.providerPID = cb
}
func (s *slowLauncher) Capture(context.Context, io.Reader, *driver.Engagement) (*envelope.Envelope, error) {
	return nil, nil
}
func (s *slowLauncher) Fence(req fence.Request) (fence.Profile, error) {
	granted := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		granted[slat] = fence.SlatProfile{Mode: req[slat], Enforcement: fence.Honor}
	}
	granted[fence.SlatFS] = fence.SlatProfile{Mode: req[fence.SlatFS], Enforcement: fence.Enforced}
	return granted, nil
}
func (s *slowLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	if s.providerChildPIDPath != "" {
		provider := exec.Command(os.Args[0], "-test.run=^TestHelperProcess_SlowProvider$", "-test.v")
		provider.Env = append(os.Environ(),
			"PEER_TEST_SLOW_PROVIDER=1",
			"PEER_TEST_SLOW_PROVIDER_CHILD_PID="+s.providerChildPIDPath,
		)
		provider.SysProcAttr = slowProviderAttrs()
		if err := provider.Start(); err != nil {
			return nil, err
		}
		if s.providerPID != nil {
			s.providerPID(provider.Process.Pid)
		}
		return nil, provider.Wait()
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(2 * time.Minute):
		return nil, nil
	}
}
func (s *slowLauncher) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	return nil, nil
}

func TestHelperProcess_SlowInvoke(t *testing.T) {
	if os.Getenv("PEER_TEST_HELPER") != "1" {
		return
	}
	providerChildPIDPath := os.Getenv("PEER_TEST_PROVIDER_CHILD_PID")
	opts := AskOptions{
		Request:        "this call will be killed mid-flight",
		Seat:           "codex",
		ModelRequested: "gpt-5.6-terra",
		RegistryRoot:   os.Getenv("PEER_TEST_REGISTRY_ROOT"),
		BlobRoot:       os.Getenv("PEER_TEST_BLOB_ROOT"),
		EnvelopeRoot:   os.Getenv("PEER_TEST_ENVELOPE_ROOT"),
		ScratchRoot:    os.Getenv("PEER_TEST_SCRATCH_ROOT"),
		LogDir:         os.Getenv("PEER_TEST_LOG_DIR"),
		SessionID:      "kill-test-session",
		RunID:          "kill-test-run",
		startLease: func(base supervisor.Options) (*supervisor.Handle, *supervisor.Lease, error) {
			if providerChildPIDPath != "" {
				base.TTL = 30 * time.Second
				base.RenewInterval = 5 * time.Second
			} else if os.Getenv("PEER_TEST_SHORT_LEASE") == "1" {
				base.TTL = time.Second
				base.RenewInterval = time.Second
			} else {
				// Operator-kill tests need the live lease to remain signalable
				// while their parent fixture observes its launch boundary.
				base.TTL = 30 * time.Second
				base.RenewInterval = 5 * time.Second
			}
			return supervisor.Start(base)
		},
	}
	_, _ = Ask(context.Background(), opts, &slowLauncher{seat: "codex", providerChildPIDPath: providerChildPIDPath})
	os.Exit(0)
}

func TestHelperProcess_SlowProvider(t *testing.T) {
	if os.Getenv("PEER_TEST_SLOW_PROVIDER") != "1" {
		return
	}
	child := exec.Command(os.Args[0], "-test.run=^TestHelperProcess_SlowProviderChild$", "-test.v")
	child.Env = append(os.Environ(), "PEER_TEST_SLOW_PROVIDER_CHILD=1")
	if err := child.Start(); err != nil {
		os.Exit(2)
	}
	if err := os.WriteFile(os.Getenv("PEER_TEST_SLOW_PROVIDER_CHILD_PID"), []byte(strconv.Itoa(child.Process.Pid)), 0o644); err != nil {
		_ = child.Process.Kill()
		_ = child.Wait()
		os.Exit(3)
	}
	_ = child.Wait()
	os.Exit(0)
}

func TestHelperProcess_SlowProviderChild(t *testing.T) {
	if os.Getenv("PEER_TEST_SLOW_PROVIDER_CHILD") != "1" {
		return
	}
	<-time.After(2 * time.Minute)
	os.Exit(0)
}

func TestAsk_KillNine_LeavesOnlyPreLaunchReceipts(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	blobRoot := filepath.Join(root, "blobs")
	envelopeRoot := filepath.Join(root, "envelopes")
	scratchRoot := filepath.Join(root, "scratch")
	logDir := filepath.Join(root, "events")

	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test binary: %v", err)
	}

	cmd := exec.Command(bin, "-test.run=TestHelperProcess_SlowInvoke", "-test.v")
	cmd.Env = append(os.Environ(),
		"PEER_TEST_HELPER=1",
		"PEER_TEST_REGISTRY_ROOT="+registryRoot,
		"PEER_TEST_BLOB_ROOT="+blobRoot,
		"PEER_TEST_ENVELOPE_ROOT="+envelopeRoot,
		"PEER_TEST_SCRATCH_ROOT="+scratchRoot,
		"PEER_TEST_LOG_DIR="+logDir,
		"PEER_TEST_SHORT_LEASE=1",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper process: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	engagementID := waitForSingleRegistryRow(t, registryRoot, slowStart)
	waitForRegistryState(t, registryRoot, engagementID, "invoking", slowStart)
	waitForLease(t, registryRoot, engagementID, slowStart)
	waitForLeaseReceipt(t, logDir, engagementID, 5*time.Second)

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill -9 helper process: %v", err)
	}
	_ = cmd.Wait()

	rowPath := filepath.Join(registryRoot, engagementID+".json")
	rowData, err := os.ReadFile(rowPath)
	if err != nil {
		t.Fatalf("registry row missing after kill -9: %v", err)
	}
	var row struct {
		State string `json:"state"`
		Brief struct {
			SHA256 string `json:"sha256"`
			Path   string `json:"path"`
		} `json:"brief"`
	}
	if err := json.Unmarshal(rowData, &row); err != nil {
		t.Fatalf("unmarshal registry row: %v", err)
	}
	if row.State != "invoking" {
		t.Fatalf("expected the row to still read state=invoking (nothing ran after the kill), got %q", row.State)
	}
	if row.Brief.SHA256 == "" || row.Brief.Path == "" {
		t.Fatal("registry row lost its brief reference")
	}
	if _, err := os.Stat(row.Brief.Path); err != nil {
		t.Fatalf("brief blob referenced by the row is not on disk: %v", err)
	}

	events := readKillTestEvents(t, logDir)
	if len(events) != 2 {
		t.Fatalf("expected engagement_started + synchronous lease_renewed before the kill, got %d: %+v", len(events), events)
	}
	if events[0]["event_type"] != "engagement_started" {
		t.Fatalf("expected first surviving event to be engagement_started, got %v", events[0]["event_type"])
	}
	if events[1]["event_type"] != "lease_renewed" {
		t.Fatalf("expected second surviving event to be lease_renewed, got %v", events[1]["event_type"])
	}

	lease, err := supervisor.LoadLease(registryRoot, engagementID)
	if err != nil || lease == nil {
		t.Fatalf("load launch-path lease: lease=%+v err=%v", lease, err)
	}
	if lease.Pid != cmd.Process.Pid {
		t.Fatalf("lease pid=%d, want killed launch child pid=%d — a harness-written lease would make this proof vacuous", lease.Pid, cmd.Process.Pid)
	}
	time.Sleep(1200 * time.Millisecond)
	persisted, err := registry.Load(registryRoot, engagementID)
	if err != nil {
		t.Fatalf("load invoking row for lease evaluation: %v", err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatalf("hostname: %v", err)
	}
	if got := supervisor.Evaluate(persisted, lease, time.Now(), supervisor.DefaultPidProbe, host); got != supervisor.StateAbandoned {
		t.Fatalf("kill -9 after one TTL evaluated to %s, want abandoned", got)
	}

	envDir := filepath.Join(envelopeRoot, engagementID)
	if entries, statErr := os.ReadDir(envDir); statErr == nil {
		t.Fatalf("expected no envelope directory for %s after a kill before harvest, found %d entries", engagementID, len(entries))
	} else if !os.IsNotExist(statErr) {
		t.Fatalf("unexpected error checking envelope dir: %v", statErr)
	}
}

func TestAskKill_StopsTheSeatProcessAndRecordsCancelled(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	envelopeRoot := filepath.Join(root, "envelopes")
	logDir := filepath.Join(root, "events")

	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test binary: %v", err)
	}
	cmd := exec.Command(bin, "-test.run=TestHelperProcess_SlowInvoke", "-test.v")
	cmd.Env = append(os.Environ(),
		"PEER_TEST_HELPER=1",
		"PEER_TEST_REGISTRY_ROOT="+registryRoot,
		"PEER_TEST_BLOB_ROOT="+filepath.Join(root, "blobs"),
		"PEER_TEST_ENVELOPE_ROOT="+envelopeRoot,
		"PEER_TEST_SCRATCH_ROOT="+filepath.Join(root, "scratch"),
		"PEER_TEST_LOG_DIR="+logDir,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper process: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	id := waitForSingleRegistryRow(t, registryRoot, slowStart)
	waitForRegistryState(t, registryRoot, id, "invoking", slowStart)
	waitForLease(t, registryRoot, id, slowStart)
	// The lease sidecar is written inside the first supervisor renewal, but
	// observing it alone can race the rest of Start. The synchronous
	// lease_renewed receipt is published before Start returns, so wait for it
	// before asking KillAsk to signal this real helper process.
	waitForLeaseReceipt(t, logDir, id, 5*time.Second)

	events, err := pevent.NewWriter(logDir, "ask-kill-test-session", "ask-kill-test-run")
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}
	result, err := KillAsk(AskOptions{
		RegistryRoot: registryRoot,
		EnvelopeRoot: envelopeRoot,
		LogDir:       logDir,
	}, events, id)
	if err != nil {
		t.Fatalf("KillAsk: %v", err)
	}
	if result.NoOp || !result.Signaled || result.Outcome != "cancelled" {
		t.Fatalf("KillAsk result = %+v, want a signalled cancellation", result)
	}
	if err, exited := waitForKilledProcess(cmd, 2*time.Second); !exited {
		t.Fatalf("seat process pid=%d remained live after KillAsk", cmd.Process.Pid)
	} else if err == nil {
		t.Fatal("slow seat process exited cleanly after KillAsk; want a signal termination")
	}

	row, err := registry.Load(registryRoot, id)
	if err != nil {
		t.Fatalf("load cancelled row: %v", err)
	}
	if row.State != registry.StateRetired || row.RetiredAt == nil || row.RetireReason == nil {
		t.Fatalf("cancelled row = %+v, want retired state with cancellation metadata", row)
	}

	data, err := os.ReadFile(filepath.Join(envelopeRoot, id, "1.json"))
	if err != nil {
		t.Fatalf("read cancellation envelope: %v", err)
	}
	var env envelope.Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatalf("decode cancellation envelope: %v", err)
	}
	if env.Status != envelope.StatusCancelled || env.Error == nil || env.Error.Code != "cancelled" {
		t.Fatalf("cancellation envelope = %+v, want status=cancelled code=cancelled", env)
	}
}

func TestAskKill_StopsProviderTree(t *testing.T) {
	if !slowProviderTreeSupported() {
		t.Skip("provider process-group fixture is covered by the Windows Job Object test")
	}
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	envelopeRoot := filepath.Join(root, "envelopes")
	logDir := filepath.Join(root, "events")
	childPIDPath := filepath.Join(root, "provider-child.pid")

	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test binary: %v", err)
	}
	cmd := exec.Command(bin, "-test.run=TestHelperProcess_SlowInvoke", "-test.v")
	cmd.Env = append(os.Environ(),
		"PEER_TEST_HELPER=1",
		"PEER_TEST_REGISTRY_ROOT="+registryRoot,
		"PEER_TEST_BLOB_ROOT="+filepath.Join(root, "blobs"),
		"PEER_TEST_ENVELOPE_ROOT="+envelopeRoot,
		"PEER_TEST_SCRATCH_ROOT="+filepath.Join(root, "scratch"),
		"PEER_TEST_LOG_DIR="+logDir,
		"PEER_TEST_PROVIDER_CHILD_PID="+childPIDPath,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper process: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	id := waitForSingleRegistryRow(t, registryRoot, slowStart)
	waitForRegistryState(t, registryRoot, id, "invoking", slowStart)
	waitForLease(t, registryRoot, id, slowStart)
	providerPID := waitForLeaseProviderPID(t, registryRoot, id, 5*time.Second)
	childPID := waitForPIDFile(t, childPIDPath, 5*time.Second)
	t.Cleanup(func() {
		_ = sendKill(childPID)
		_ = sendKill(providerPID)
	})

	events, err := pevent.NewWriter(logDir, "ask-kill-tree-session", "ask-kill-tree-run")
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}
	result, err := KillAsk(AskOptions{RegistryRoot: registryRoot, EnvelopeRoot: envelopeRoot, LogDir: logDir}, events, id)
	if err != nil {
		t.Fatalf("KillAsk: %v", err)
	}
	if !result.Signaled || result.Outcome != "cancelled" {
		t.Fatalf("KillAsk result = %+v, want a signalled cancellation", result)
	}
	if _, exited := waitForKilledProcess(cmd, 5*time.Second); !exited {
		t.Fatalf("seat process pid=%d remained live after KillAsk", cmd.Process.Pid)
	}
	waitForPIDGone(t, providerPID, 5*time.Second)
	waitForPIDGone(t, childPID, 5*time.Second)
	timing := onlyTiming(t, registryRoot, id)
	requireOrdered(t, timing, 1, timing.StartedAt, timing.EndedAt)
	if timing.FirstOutputAt != "" {
		t.Fatalf("a killed silent seat has a first output time: %+v", timing)
	}
}

func TestAskKill_ExpiredLeaseDoesNotSignalOrRetire(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test binary: %v", err)
	}
	cmd := exec.Command(bin, "-test.run=TestHelperProcess_SlowInvoke", "-test.v")
	cmd.Env = append(os.Environ(),
		"PEER_TEST_HELPER=1",
		"PEER_TEST_REGISTRY_ROOT="+registryRoot,
		"PEER_TEST_BLOB_ROOT="+filepath.Join(root, "blobs"),
		"PEER_TEST_ENVELOPE_ROOT="+filepath.Join(root, "envelopes"),
		"PEER_TEST_SCRATCH_ROOT="+filepath.Join(root, "scratch"),
		"PEER_TEST_LOG_DIR="+filepath.Join(root, "events"),
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper process: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	id := waitForSingleRegistryRow(t, registryRoot, slowStart)
	waitForRegistryState(t, registryRoot, id, "invoking", slowStart)
	waitForLease(t, registryRoot, id, slowStart)
	lease, err := supervisor.LoadLease(registryRoot, id)
	if err != nil || lease == nil {
		t.Fatalf("load live lease: lease=%+v err=%v", lease, err)
	}
	lease.LeaseExpiresAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	data, err := json.Marshal(lease)
	if err != nil {
		t.Fatalf("marshal expired lease: %v", err)
	}
	if err := os.WriteFile(filepath.Join(registryRoot, id+".lease.json"), data, 0o644); err != nil {
		t.Fatalf("write expired lease: %v", err)
	}

	events, err := pevent.NewWriter(filepath.Join(root, "events"), "ask-kill-expired-session", "ask-kill-expired-run")
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}
	result, err := KillAsk(AskOptions{RegistryRoot: registryRoot, EnvelopeRoot: filepath.Join(root, "envelopes")}, events, id)
	if err != nil {
		t.Fatalf("KillAsk: %v", err)
	}
	if result.Outcome != "not_signalled" || result.Signaled || len(result.Warnings) == 0 {
		t.Fatalf("KillAsk expired-lease result = %+v, want not_signalled with no signal", result)
	}
	row, err := registry.Load(registryRoot, id)
	if err != nil {
		t.Fatalf("load row after expired lease: %v", err)
	}
	if row.State != registry.StateInvoking {
		t.Fatalf("expired lease kill changed row state to %s, want invoking", row.State)
	}
	if _, exited := waitForKilledProcess(cmd, 250*time.Millisecond); exited {
		t.Fatalf("expired lease kill terminated worker pid=%d", cmd.Process.Pid)
	}
}

func TestAskKill_RefusesLeaseLessInvokingRow(t *testing.T) {
	opts := testOpts(t, "lease-less invoking ask")
	opts.engagementID = "eng_ask_kill_without_lease"
	if _, err := MintAskContext(context.Background(), opts, &fakeLauncher{seat: "codex"}); err != nil {
		t.Fatalf("mint ask: %v", err)
	}
	if _, err := registry.Update(opts.RegistryRoot, opts.engagementID, func(row *registry.Row) error {
		row.State = registry.StateInvoking
		return nil
	}); err != nil {
		t.Fatalf("make row invoking: %v", err)
	}
	events, err := pevent.NewWriter(opts.LogDir, "lease-less-kill-session", "lease-less-kill-run")
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}
	if _, err := KillAsk(opts, events, opts.engagementID); err == nil || !strings.Contains(err.Error(), "no local lease") {
		t.Fatalf("KillAsk error = %v, want lease-less invoking refusal", err)
	}
	row, err := registry.Load(opts.RegistryRoot, opts.engagementID)
	if err != nil {
		t.Fatalf("load row after refusal: %v", err)
	}
	if row.State != registry.StateInvoking {
		t.Fatalf("lease-less kill changed row state to %q, want invoking", row.State)
	}
}

func TestConfirmStrandedAsk_LeaseLessRowBecomesErrorWithoutReplacingReceipt(t *testing.T) {
	opts := testOpts(t, "confirmed stranded ask")
	opts.engagementID = "eng_confirm_stranded"
	if _, err := MintAskContext(context.Background(), opts, &fakeLauncher{seat: "codex"}); err != nil {
		t.Fatalf("mint ask: %v", err)
	}
	if _, err := registry.Update(opts.RegistryRoot, opts.engagementID, func(row *registry.Row) error {
		row.State = registry.StateInvoking
		return nil
	}); err != nil {
		t.Fatalf("make row invoking: %v", err)
	}
	response, err := blob.Write(opts.BlobRoot, []byte("durable answer\n"))
	if err != nil {
		t.Fatalf("store durable response: %v", err)
	}
	stored := &envelope.Envelope{
		EnvelopeVersion: envelope.Version, EngagementID: opts.engagementID, Turn: 1,
		Seat: "codex", DriverTier: "process", Status: envelope.StatusSuccess,
		Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("test-model"),
		Usage: envelope.UnreportedUsage(), Fence: fence.DegenerateProfile(), FenceBasis: fence.BasisApplied,
		Response:  &envelope.Response{SHA256: response.SHA256, Store: "test", BlobPath: response.Path, Bytes: response.Bytes},
		StartedAt: time.Now().UTC().Format(time.RFC3339), EndedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if _, _, err := envelope.Store(opts.EnvelopeRoot, stored); err != nil {
		t.Fatalf("store durable receipt: %v", err)
	}
	events, err := pevent.NewWriter(opts.LogDir, "confirm-stranded-session", "confirm-stranded-run")
	if err != nil {
		t.Fatal(err)
	}
	result, err := ConfirmStrandedAsk(opts, events, opts.engagementID)
	if err != nil {
		t.Fatalf("ConfirmStrandedAsk: %v", err)
	}
	if !result.ConfirmedStranded || result.Signaled || result.Outcome != "stranded" {
		t.Fatalf("confirmation result = %+v", result)
	}
	row, err := registry.Load(opts.RegistryRoot, opts.engagementID)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != registry.StateError {
		t.Fatalf("state = %s, want error", row.State)
	}
	if _, err := os.Stat(filepath.Join(opts.EnvelopeRoot, opts.engagementID, "1.json")); err != nil {
		t.Fatalf("confirmation removed durable receipt: %v", err)
	}
	eventRows := readEvents(t, opts.LogDir)
	if len(eventRows) == 0 {
		t.Fatal("stranding event was not written")
	}
	lastEvent := eventRows[len(eventRows)-1]
	data, ok := lastEvent["data"].(map[string]interface{})
	if lastEvent["event_type"] != string(pevent.EngagementFailed) || !ok || data["turn"] != float64(1) {
		t.Fatalf("stranding event = %+v, want in-flight turn 1", lastEvent)
	}
}

func TestConfirmStrandedAsk_DoesNotTerminalizeReclaimedLeaseBetweenChecks(t *testing.T) {
	opts := testOpts(t, "reclaimed stranded ask lease")
	opts.engagementID = "eng_confirm_stranded_reclaimed_lease"
	if _, err := MintAskContext(context.Background(), opts, &fakeLauncher{seat: "codex"}); err != nil {
		t.Fatalf("mint ask: %v", err)
	}
	if _, err := registry.Update(opts.RegistryRoot, opts.engagementID, func(row *registry.Row) error {
		row.State = registry.StateInvoking
		return nil
	}); err != nil {
		t.Fatalf("make row invoking: %v", err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatalf("hostname: %v", err)
	}
	writeConfirmStrandedTestLease(t, opts.RegistryRoot, opts.engagementID, host, time.Now().Add(-time.Minute))

	interleaved := false
	opts.afterConfirmStrandedLeaseCheck = func() {
		interleaved = true
		writeConfirmStrandedTestLease(t, opts.RegistryRoot, opts.engagementID, host, time.Now().Add(time.Hour))
	}
	events, err := pevent.NewWriter(opts.LogDir, "confirm-reclaimed-lease-session", "confirm-reclaimed-lease-run")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ConfirmStrandedAsk(opts, events, opts.engagementID); err == nil || !strings.Contains(err.Error(), "live local lease") {
		t.Fatalf("ConfirmStrandedAsk error = %v, want the reclaimed live lease refusal", err)
	}
	if !interleaved {
		t.Fatal("confirmation never reached the post-lease-check interleaving boundary")
	}
	row, err := registry.Load(opts.RegistryRoot, opts.engagementID)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != registry.StateInvoking {
		t.Fatalf("reclaimed lease row state = %s, want invoking", row.State)
	}
	for _, event := range readEvents(t, opts.LogDir) {
		if event["event_type"] == string(pevent.EngagementFailed) {
			t.Fatalf("reclaimed lease confirmation emitted terminal event: %+v", event)
		}
	}
}

func TestConfirmStrandedAsk_DoesNotTerminalizeNudgedTurnBetweenChecks(t *testing.T) {
	opts := testOpts(t, "nudged stranded ask turn")
	opts.engagementID = "eng_confirm_stranded_nudged_turn"
	if _, err := MintAskContext(context.Background(), opts, &fakeLauncher{seat: "codex"}); err != nil {
		t.Fatalf("mint ask: %v", err)
	}
	if _, err := registry.Update(opts.RegistryRoot, opts.engagementID, func(row *registry.Row) error {
		row.State = registry.StateInvoking
		return nil
	}); err != nil {
		t.Fatalf("make row invoking: %v", err)
	}

	interleaved := false
	opts.afterConfirmStrandedLeaseCheck = func() {
		interleaved = true
		if _, err := registry.Update(opts.RegistryRoot, opts.engagementID, func(row *registry.Row) error {
			row.State = registry.StateIdle
			row.Turns++
			return nil
		}); err != nil {
			t.Fatalf("complete prior turn: %v", err)
		}
		if _, err := registry.Update(opts.RegistryRoot, opts.engagementID, func(row *registry.Row) error {
			row.State = registry.StateInvoking
			return nil
		}); err != nil {
			t.Fatalf("nudge next turn: %v", err)
		}
	}
	events, err := pevent.NewWriter(opts.LogDir, "confirm-nudged-turn-session", "confirm-nudged-turn-run")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ConfirmStrandedAsk(opts, events, opts.engagementID); err == nil || !strings.Contains(err.Error(), "turn count changed") {
		t.Fatalf("ConfirmStrandedAsk error = %v, want the changed-turn refusal", err)
	}
	if !interleaved {
		t.Fatal("confirmation never reached the post-lease-check interleaving boundary")
	}
	row, err := registry.Load(opts.RegistryRoot, opts.engagementID)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != registry.StateInvoking || row.Turns != 1 {
		t.Fatalf("nudged row = state=%s turns=%d, want invoking turn 1", row.State, row.Turns)
	}
	for _, event := range readEvents(t, opts.LogDir) {
		if event["event_type"] == string(pevent.EngagementFailed) {
			t.Fatalf("nudged turn confirmation emitted terminal event: %+v", event)
		}
	}
}

func writeConfirmStrandedTestLease(t *testing.T, registryRoot, engagementID, host string, expiresAt time.Time) {
	t.Helper()
	lease := supervisor.Lease{
		LeaseSchemaVersion: supervisor.LeaseSchemaVersion,
		EngagementID:       engagementID,
		Pid:                os.Getpid(),
		Host:               host,
		ClockSource:        "test",
		RenewedAt:          time.Now().UTC().Format(time.RFC3339),
		LeaseExpiresAt:     expiresAt.UTC().Format(time.RFC3339),
		LeaseTTLSeconds:    3600,
		RenewalCount:       1,
	}
	data, err := json.Marshal(&lease)
	if err != nil {
		t.Fatalf("marshal lease: %v", err)
	}
	if err := os.WriteFile(filepath.Join(registryRoot, engagementID+".lease.json"), data, 0o644); err != nil {
		t.Fatalf("write lease: %v", err)
	}
}

func TestConfirmStrandedAsk_RecoversStagedAndAssignedArtifactOnLaterTurn(t *testing.T) {
	opts := testOpts(t, "confirmed stranded recovery")
	opts.engagementID = "eng_confirm_stranded_recovery"
	opts.Workdir = filepath.Join(t.TempDir(), "workdir")
	if err := os.MkdirAll(opts.Workdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := MintAskContext(context.Background(), opts, &fakeLauncher{seat: "codex"}); err != nil {
		t.Fatalf("mint ask: %v", err)
	}
	if _, err := registry.Update(opts.RegistryRoot, opts.engagementID, func(row *registry.Row) error {
		row.State = registry.StateInvoking
		row.Turns = 1
		return nil
	}); err != nil {
		t.Fatalf("make second turn invoking: %v", err)
	}

	stagedBody := []byte("staged first-turn response\n")
	stagedResponse, err := blob.Write(opts.BlobRoot, stagedBody)
	if err != nil {
		t.Fatalf("store staged response: %v", err)
	}
	staged := &envelope.Envelope{
		EnvelopeVersion: envelope.Version, EngagementID: opts.engagementID, Turn: 1,
		Seat: "codex", DriverTier: "process", Status: envelope.StatusSuccess,
		Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel(opts.ModelRequested),
		Usage: envelope.UnreportedUsage(), Fence: fence.DegenerateProfile(), FenceBasis: fence.BasisApplied,
		Response:  &envelope.Response{SHA256: stagedResponse.SHA256, Store: blob.StoreName, BlobPath: stagedResponse.Path, Bytes: stagedResponse.Bytes},
		StartedAt: time.Now().UTC().Format(time.RFC3339), EndedAt: time.Now().UTC().Format(time.RFC3339),
	}
	stagedJSON, err := json.Marshal(staged)
	if err != nil {
		t.Fatal(err)
	}
	stagedDir := filepath.Join(opts.EnvelopeRoot, opts.engagementID)
	if err := os.MkdirAll(stagedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagedDir, ".envelope-store-crashed"), stagedJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	assignedBody := []byte("assigned second-turn output\n")
	if err := os.WriteFile(filepath.Join(opts.Workdir, opts.engagementID+".result"), assignedBody, 0o644); err != nil {
		t.Fatal(err)
	}

	events, err := pevent.NewWriter(opts.LogDir, "confirm-recovery-session", "confirm-recovery-run")
	if err != nil {
		t.Fatal(err)
	}
	result, err := ConfirmStrandedAsk(opts, events, opts.engagementID)
	if err != nil {
		t.Fatalf("ConfirmStrandedAsk: %v", err)
	}
	if !result.ConfirmedStranded || len(result.Warnings) != 0 {
		t.Fatalf("confirmation result = %+v", result)
	}
	row, err := registry.Load(opts.RegistryRoot, opts.engagementID)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != registry.StateError {
		t.Fatalf("state = %s, want error", row.State)
	}
	recoveredStaged, err := envelope.ReadTurn(opts.EnvelopeRoot, opts.engagementID, 1)
	if err != nil {
		t.Fatalf("read recovered staged receipt: %v", err)
	}
	if recoveredStaged.Response == nil || recoveredStaged.Response.SHA256 != stagedResponse.SHA256 {
		t.Fatalf("recovered staged receipt = %+v, want %s", recoveredStaged.Response, stagedResponse.SHA256)
	}
	recoveredArtifact, err := envelope.ReadTurn(opts.EnvelopeRoot, opts.engagementID, 2)
	if err != nil {
		t.Fatalf("read recovered assigned artifact receipt: %v", err)
	}
	if recoveredArtifact.Response == nil {
		t.Fatal("recovered assigned artifact has no response")
	}
	body, err := blob.ReadResponse(opts.BlobRoot, recoveredArtifact.Response.SHA256, recoveredArtifact.Response.BlobPath)
	if err != nil {
		t.Fatalf("read recovered assigned artifact from configured blob root: %v", err)
	}
	if string(body) != string(assignedBody) {
		t.Fatalf("recovered assigned artifact = %q, want %q", body, assignedBody)
	}
	eventRows := readEvents(t, opts.LogDir)
	if len(eventRows) == 0 {
		t.Fatal("stranding event was not written")
	}
	lastEvent := eventRows[len(eventRows)-1]
	data, ok := lastEvent["data"].(map[string]interface{})
	if lastEvent["event_type"] != string(pevent.EngagementFailed) || !ok || data["turn"] != float64(2) {
		t.Fatalf("stranding event = %+v, want in-flight turn 2", lastEvent)
	}
}

func TestAskKill_LateHarvestDoesNotReplaceCancellationReceipt(t *testing.T) {
	opts := testOpts(t, "late harvest after ask kill")
	var stderr bytes.Buffer
	opts.Stderr = &stderr
	opts.engagementID = "eng_ask_kill_late_harvest"
	if _, err := MintAskContext(context.Background(), opts, &fakeLauncher{seat: "codex"}); err != nil {
		t.Fatalf("mint ask: %v", err)
	}
	if _, err := registry.Update(opts.RegistryRoot, opts.engagementID, func(row *registry.Row) error {
		row.State = registry.StateInvoking
		return nil
	}); err != nil {
		t.Fatalf("make row invoking: %v", err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatalf("hostname: %v", err)
	}
	lease := supervisor.Lease{
		LeaseSchemaVersion: supervisor.LeaseSchemaVersion,
		EngagementID:       opts.engagementID,
		Pid:                999999999,
		Host:               host,
		ClockSource:        "test",
		RenewedAt:          time.Now().UTC().Format(time.RFC3339),
		LeaseExpiresAt:     time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		LeaseTTLSeconds:    3600,
		RenewalCount:       1,
	}
	data, err := json.Marshal(&lease)
	if err != nil {
		t.Fatalf("marshal lease: %v", err)
	}
	if err := os.WriteFile(filepath.Join(opts.RegistryRoot, opts.engagementID+".lease.json"), data, 0o644); err != nil {
		t.Fatalf("write lease: %v", err)
	}
	events, err := pevent.NewWriter(opts.LogDir, "late-harvest-session", "late-harvest-run")
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}
	if _, err := KillAsk(opts, events, opts.engagementID); err != nil {
		t.Fatalf("KillAsk: %v", err)
	}
	row, err := registry.Load(opts.RegistryRoot, opts.engagementID)
	if err != nil {
		t.Fatalf("load cancelled row: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	late := successEnvelope(t)
	late.EnvelopeVersion = envelope.Version
	late.EngagementID = opts.engagementID
	late.Turn = 1
	late.Seat = row.Seat
	late.DriverTier = row.DriverTier
	late.Model = envelope.UnverifiedModel(row.ModelRequested)
	late.Fence = row.Fence
	late.FenceBasis = row.FenceBasis
	late.StartedAt = now
	late.EndedAt = now
	response, err := blob.Write(opts.BlobRoot, []byte("late provider answer"))
	if err != nil {
		t.Fatalf("store late provider response: %v", err)
	}
	late.Response = &envelope.Response{SHA256: response.SHA256, Store: blob.StoreName, BlobPath: response.Path, Bytes: response.Bytes}
	if _, err := harvest(opts, row, events, late, nil, "", ArtifactContractNotApplied, nil, ""); err != nil {
		t.Fatalf("late harvest: %v", err)
	}
	stored, err := envelope.LoadLatest(opts.EnvelopeRoot, opts.engagementID)
	if err != nil {
		t.Fatalf("load receipt after late harvest: %v", err)
	}
	if stored.Status != envelope.StatusCancelled {
		t.Fatalf("late harvest replaced cancellation receipt with status %q", stored.Status)
	}
	if !strings.Contains(stderr.String(), "answer sha256="+response.SHA256) {
		t.Fatalf("late harvest warning omitted the provider response reference: %q", stderr.String())
	}
	retained := false
	entries, err := os.ReadDir(filepath.Join(opts.BlobRoot, "sha256"))
	if err != nil {
		t.Fatalf("read late-evidence blob store: %v", err)
	}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(opts.BlobRoot, "sha256", entry.Name()))
		if err != nil {
			t.Fatalf("read late-evidence blob: %v", err)
		}
		var evidence envelope.Envelope
		if json.Unmarshal(data, &evidence) == nil && evidence.EngagementID == opts.engagementID && evidence.Status == envelope.StatusSuccess && evidence.Response != nil && evidence.Response.SHA256 == response.SHA256 {
			retained = true
		}
	}
	if !retained {
		t.Fatal("late provider envelope was not retained as durable blob evidence")
	}
}

func waitForKilledProcess(cmd *exec.Cmd, timeout time.Duration) (error, bool) {
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	select {
	case err := <-waited:
		return err, true
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-waited
		return nil, false
	}
}

func TestAskKill_PreservesPartialReceipt(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	envelopeRoot := filepath.Join(root, "envelopes")
	logDir := filepath.Join(root, "events")

	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test binary: %v", err)
	}
	cmd := exec.Command(bin, "-test.run=TestHelperProcess_SlowInvoke", "-test.v")
	cmd.Env = append(os.Environ(),
		"PEER_TEST_HELPER=1",
		"PEER_TEST_REGISTRY_ROOT="+registryRoot,
		"PEER_TEST_BLOB_ROOT="+filepath.Join(root, "blobs"),
		"PEER_TEST_ENVELOPE_ROOT="+envelopeRoot,
		"PEER_TEST_SCRATCH_ROOT="+filepath.Join(root, "scratch"),
		"PEER_TEST_LOG_DIR="+logDir,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper process: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	id := waitForSingleRegistryRow(t, registryRoot, slowStart)
	waitForRegistryState(t, registryRoot, id, "invoking", slowStart)
	waitForLease(t, registryRoot, id, slowStart)
	row, err := registry.Load(registryRoot, id)
	if err != nil {
		t.Fatalf("load invoking row: %v", err)
	}
	partial := &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    id,
		Turn:            1,
		Seat:            row.Seat,
		DriverTier:      row.DriverTier,
		Status:          envelope.StatusError,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel(row.ModelRequested),
		Usage:           envelope.CaptureFailedUsage(),
		Fence:           row.Fence,
		FenceBasis:      row.FenceBasis,
		Error:           &envelope.Error{Code: "partial_receipt", Message: "written before cancellation"},
		StartedAt:       time.Now().UTC().Format(time.RFC3339),
		EndedAt:         time.Now().UTC().Format(time.RFC3339),
	}
	path, _, err := envelope.Store(envelopeRoot, partial)
	if err != nil {
		t.Fatalf("store partial receipt: %v", err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read partial receipt before kill: %v", err)
	}
	events, err := pevent.NewWriter(logDir, "ask-kill-partial-session", "ask-kill-partial-run")
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}
	if _, err := KillAsk(AskOptions{RegistryRoot: registryRoot, EnvelopeRoot: envelopeRoot, LogDir: logDir}, events, id); err != nil {
		t.Fatalf("KillAsk: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read partial receipt after kill: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("kill rewrote existing receipt:\n before=%s\n after=%s", before, after)
	}
	if _, err := os.Stat(filepath.Join(envelopeRoot, id, "2.json")); !os.IsNotExist(err) {
		t.Fatalf("kill wrote a second receipt next to a pre-existing partial receipt: %v", err)
	}
	seenCancellation := false
	for _, event := range readKillTestEvents(t, logDir) {
		if event["engagement_id"] != id || event["event_type"] != string(pevent.EngagementFailed) {
			continue
		}
		data, ok := event["data"].(map[string]interface{})
		if !ok {
			continue
		}
		errorData, ok := data["error"].(map[string]interface{})
		if ok && errorData["code"] == "cancelled" {
			seenCancellation = true
		}
	}
	if !seenCancellation {
		t.Fatal("kill with a partial receipt emitted no cancellation event")
	}
}

const slowStart = time.Minute

func waitForSingleRegistryRow(t *testing.T, registryRoot string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		entries, err := os.ReadDir(registryRoot)
		if err == nil {
			for _, e := range entries {
				name := e.Name()
				if filepath.Ext(name) == ".json" {
					return name[:len(name)-len(".json")]
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no registry row appeared under %s within %s", registryRoot, timeout)
	return ""
}

func waitForRegistryState(t *testing.T, registryRoot, engagementID, want string, timeout time.Duration) {
	t.Helper()
	path := filepath.Join(registryRoot, engagementID+".json")
	deadline := time.Now().Add(timeout)
	var last string
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			var row struct {
				State string `json:"state"`
			}
			if json.Unmarshal(data, &row) == nil {
				last = row.State
				if row.State == want {
					return
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("registry row for %s never reached state %q within %s (last seen: %q)", engagementID, want, timeout, last)
}

func waitForLease(t *testing.T, registryRoot, engagementID string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		lease, err := supervisor.LoadLease(registryRoot, engagementID)
		if err == nil && lease != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("lease for %s never appeared within %s", engagementID, timeout)
}

func readKillTestEvents(t *testing.T, logDir string) []map[string]interface{} {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(logDir, "events.jsonl"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read events.jsonl: %v", err)
	}
	var out []map[string]interface{}
	for _, line := range splitLines(data) {
		if len(line) == 0 {
			continue
		}
		var m map[string]interface{}
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatalf("unmarshal event line: %v", err)
		}
		out = append(out, m)
	}
	return out
}

func splitLines(data []byte) [][]byte {
	var lines [][]byte
	start := 0
	for i, b := range data {
		if b == '\n' {
			lines = append(lines, data[start:i])
			start = i + 1
		}
	}
	if start < len(data) {
		lines = append(lines, data[start:])
	}
	return lines
}

func waitForLeaseReceipt(t *testing.T, logDir, id string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(filepath.Join(logDir, "events.jsonl"))
		if err == nil {
			for _, line := range bytes.Split(data, []byte("\n")) {
				var e map[string]interface{}
				if json.Unmarshal(line, &e) == nil && e["engagement_id"] == id && e["event_type"] == "lease_renewed" {
					return
				}
			}
		}
		time.Sleep(time.Millisecond * 5)
	}
	t.Fatal("synchronous lease_renewed receipt never appeared")
}
