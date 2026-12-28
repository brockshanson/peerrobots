package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

func readDirNames(t *testing.T, dir string) ([]string, error) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

func setAskKeyRoot(t *testing.T, root string) {
	t.Helper()
	t.Setenv("PEER_ASK_KEY_ROOT", filepath.Join(root, "ask-keys"))
}

func TestAskIdempotencyKeyRetryWhileInFlightAttaches(t *testing.T) {
	_, out1, errout1, root := askJSONHarness(t, "success")
	setAskKeyRoot(t, root)
	oldStart := startAskWorkerProcess
	t.Cleanup(func() { startAskWorkerProcess = oldStart })
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	startAskWorkerProcess = func(*exec.Cmd) error {
		once.Do(func() { close(entered) })
		<-release
		return nil
	}
	args := []string{"codex", "brief", "--json", "--detach", "--idempotency-key", "inflight-1"}
	done := make(chan int, 1)
	go func() { done <- runAsk(args, out1, errout1) }()
	<-entered

	out2, errout2 := withFakeStdio(t, t.TempDir(), "")
	code := runAsk(args, out2, errout2)
	if code != exitUsage {
		t.Fatalf("in-flight retry exit=%d want=%d stderr=%s", code, exitUsage, readFile(t, errout2.Name()))
	}
	got := oneAskJSONObject(t, readFile(t, out2.Name()))
	if got["kind"] != "cli_error" {
		t.Fatalf("in-flight retry did not report cli_error: %#v", got)
	}
	if code, _ := got["error"].(map[string]interface{})["code"].(string); code != "idempotency_key_refused" {
		t.Fatalf("in-flight retry error code = %q, want idempotency_key_refused: %#v", code, got)
	}
	attachedID, _ := got["engagement_id"].(string)
	if attachedID == "" {
		t.Fatalf("in-flight retry did not attach to the original engagement: %#v", got)
	}

	close(release)
	if first := <-done; first != exitOK {
		t.Fatalf("first call exit=%d want=%d stderr=%s", first, exitOK, readFile(t, errout1.Name()))
	}
	firstResult := oneAskJSONObject(t, readFile(t, out1.Name()))
	if firstResult["engagement_id"] != attachedID {
		t.Fatalf("in-flight retry attached to %q, first call's own id is %v", attachedID, firstResult["engagement_id"])
	}
	entries, err := readDirNames(t, filepath.Join(root, "registry"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("in-flight retry left %d registry rows, want 1: %v", len(entries), entries)
	}
}

func TestAskIdempotencyKeyRetryAfterCompletionReplays(t *testing.T) {
	_, out1, errout1, root := askJSONHarness(t, "success")
	setAskKeyRoot(t, root)
	oldStart := startAskWorkerProcess
	t.Cleanup(func() { startAskWorkerProcess = oldStart })
	spawns := 0
	startAskWorkerProcess = func(*exec.Cmd) error { spawns++; return nil }

	args := []string{"codex", "brief", "--json", "--detach", "--idempotency-key", "retry-1"}
	if code := runAsk(args, out1, errout1); code != exitOK {
		t.Fatalf("first call exit=%d stderr=%s", code, readFile(t, errout1.Name()))
	}
	first := oneAskJSONObject(t, readFile(t, out1.Name()))

	out2, errout2 := withFakeStdio(t, t.TempDir(), "")
	if code := runAsk(args, out2, errout2); code != exitOK {
		t.Fatalf("second call exit=%d stderr=%s", code, readFile(t, errout2.Name()))
	}
	second := oneAskJSONObject(t, readFile(t, out2.Name()))

	if !reflect.DeepEqual(first, second) {
		t.Fatalf("retry did not replay the first result:\nfirst  %#v\nsecond %#v", first, second)
	}
	if spawns != 1 {
		t.Fatalf("retry with the same idempotency_key started %d workers, want 1", spawns)
	}
	entries, err := readDirNames(t, filepath.Join(root, "registry"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("retry admitted %d registry rows, want 1: %v", len(entries), entries)
	}
}

func TestAskIdempotencyKeyReusedWithDifferentArgumentsRefuses(t *testing.T) {
	_, out1, errout1, root := askJSONHarness(t, "success")
	setAskKeyRoot(t, root)
	oldStart := startAskWorkerProcess
	t.Cleanup(func() { startAskWorkerProcess = oldStart })
	spawns := 0
	startAskWorkerProcess = func(*exec.Cmd) error { spawns++; return nil }

	if code := runAsk([]string{"codex", "brief one", "--json", "--detach", "--idempotency-key", "shared-key"}, out1, errout1); code != exitOK {
		t.Fatalf("first call exit=%d stderr=%s", code, readFile(t, errout1.Name()))
	}
	out2, errout2 := withFakeStdio(t, t.TempDir(), "")
	code := runAsk([]string{"codex", "brief two", "--json", "--detach", "--idempotency-key", "shared-key"}, out2, errout2)
	if code != exitUsage {
		t.Fatalf("reused key exit=%d want=%d stderr=%s", code, exitUsage, readFile(t, errout2.Name()))
	}
	got := oneAskJSONObject(t, readFile(t, out2.Name()))
	if errCode, _ := got["error"].(map[string]interface{})["code"].(string); errCode != "idempotency_key_refused" {
		t.Fatalf("reused-key error code = %q, want idempotency_key_refused: %#v", errCode, got)
	}
	if spawns != 1 {
		t.Fatalf("reused key with different arguments started %d workers, want 1", spawns)
	}
	entries, err := readDirNames(t, filepath.Join(root, "registry"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("reused-key refusal admitted %d registry rows, want 1: %v", len(entries), entries)
	}
}

func TestAskWithoutIdempotencyKeyEachCallIsAdmitted(t *testing.T) {
	_, out1, errout1, root := askJSONHarness(t, "success")
	setAskKeyRoot(t, root)
	oldStart := startAskWorkerProcess
	t.Cleanup(func() { startAskWorkerProcess = oldStart })
	spawns := 0
	startAskWorkerProcess = func(*exec.Cmd) error { spawns++; return nil }

	args := []string{"codex", "brief", "--json", "--detach"}
	if code := runAsk(args, out1, errout1); code != exitOK {
		t.Fatalf("first call exit=%d stderr=%s", code, readFile(t, errout1.Name()))
	}
	out2, errout2 := withFakeStdio(t, t.TempDir(), "")
	if code := runAsk(args, out2, errout2); code != exitOK {
		t.Fatalf("second call exit=%d stderr=%s", code, readFile(t, errout2.Name()))
	}
	if spawns != 2 {
		t.Fatalf("two unkeyed asks started %d workers, want 2", spawns)
	}
	first := oneAskJSONObject(t, readFile(t, out1.Name()))
	second := oneAskJSONObject(t, readFile(t, out2.Name()))
	if first["engagement_id"] == second["engagement_id"] {
		t.Fatalf("two unkeyed asks got the same engagement id %v", first["engagement_id"])
	}
	entries, err := readDirNames(t, filepath.Join(root, "registry"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("two unkeyed asks left %d registry rows, want 2: %v", len(entries), entries)
	}
}

func TestAskIdempotencyKeyRequiresJSON(t *testing.T) {
	l, out, errout, root := askJSONHarness(t, "success")
	setAskKeyRoot(t, root)
	code := runAsk([]string{"codex", "brief", "--idempotency-key", "k"}, out, errout)
	if code != exitUsage {
		t.Fatalf("exit=%d want=%d stderr=%s", code, exitUsage, readFile(t, errout.Name()))
	}
	if l.calls != 0 {
		t.Fatalf("calls=%d, want 0", l.calls)
	}
}

func TestAskIdempotencyKeyPreAdmissionRefusalReleasesTheKey(t *testing.T) {
	root := t.TempDir()
	out1, errout1 := withFakeStdio(t, t.TempDir(), "")
	oldAsk := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = oldAsk })
	resolveAskLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return &askJSONTestLauncher{mode: "fence-refusal"}, model, effort, nil
	}
	for key, dir := range map[string]string{"PEER_REGISTRY_ROOT": "registry", "PEER_BLOB_ROOT": "blobs", "PEER_ENVELOPE_ROOT": "envelopes", "PEER_SCRATCH_ROOT": "scratch", "PEERROBOTS_LOG_DIR": "events"} {
		t.Setenv(key, filepath.Join(root, dir))
	}
	setAskKeyRoot(t, root)
	oldStart := startAskWorkerProcess
	t.Cleanup(func() { startAskWorkerProcess = oldStart })
	spawns := 0
	startAskWorkerProcess = func(*exec.Cmd) error { spawns++; return nil }

	args := []string{"codex", "brief", "--json", "--detach", "--idempotency-key", "refusal-then-retry"}
	if code := runAsk(args, out1, errout1); code != exitRefused {
		t.Fatalf("refused call exit=%d want=%d stderr=%s stdout=%s", code, exitRefused, readFile(t, errout1.Name()), readFile(t, out1.Name()))
	}
	if entries, err := readDirNames(t, filepath.Join(root, "ask-keys")); err != nil || len(entries) != 0 {
		t.Fatalf("a pre-admission refusal left %v claim files (err=%v), want none", entries, err)
	}

	resolveAskLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return &askJSONTestLauncher{mode: "success"}, model, effort, nil
	}
	out2, errout2 := withFakeStdio(t, t.TempDir(), "")
	if code := runAsk(args, out2, errout2); code != exitOK {
		t.Fatalf("retry after refusal exit=%d want=%d stderr=%s", code, exitOK, readFile(t, errout2.Name()))
	}
	if spawns != 1 {
		t.Fatalf("retry after a released key started %d workers, want 1", spawns)
	}
	retried := oneAskJSONObject(t, readFile(t, out2.Name()))
	if _, ok := retried["engagement_id"].(string); !ok {
		t.Fatalf("retry after a released key did not actually run: %#v", retried)
	}
}

func deadPID(t *testing.T) int {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-test.run=^$")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start reusable dead-pid helper: %v", err)
	}
	pid := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatalf("reap dead-pid helper: %v", err)
	}
	return pid
}

func TestClaimAskKeyTakesOverADeadClaimantWithNoEngagementID(t *testing.T) {
	root := t.TempDir()
	setAskKeyRoot(t, root)
	keyRoot := askKeyRootFromEnv(os.Getenv)
	if err := os.MkdirAll(keyRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("dead-bare"))
	path := filepath.Join(keyRoot, hex.EncodeToString(sum[:])+".json")
	stale, _ := json.Marshal(askKeyRecord{Version: 1, ArgsSHA256: "digest-a", ClaimantPID: deadPID(t)})
	if err := os.WriteFile(path, stale, 0o600); err != nil {
		t.Fatal(err)
	}
	outcome, err := claimAskKey(keyRoot, "dead-bare", "digest-a")
	if err != nil {
		t.Fatalf("claimAskKey: %v", err)
	}
	if outcome.Claim == nil || outcome.Replay != nil || outcome.Refusal != nil {
		t.Fatalf("dead claimant with no engagement id was not taken over: %#v", outcome)
	}
}

func TestClaimAskKeyRefusesADeadClaimantThatRecordedAnEngagementID(t *testing.T) {
	root := t.TempDir()
	setAskKeyRoot(t, root)
	keyRoot := askKeyRootFromEnv(os.Getenv)
	if err := os.MkdirAll(keyRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("dead-minted"))
	path := filepath.Join(keyRoot, hex.EncodeToString(sum[:])+".json")
	stale, _ := json.Marshal(askKeyRecord{Version: 1, ArgsSHA256: "digest-b", ClaimantPID: deadPID(t), EngagementID: "eng_dead"})
	if err := os.WriteFile(path, stale, 0o600); err != nil {
		t.Fatal(err)
	}
	outcome, err := claimAskKey(keyRoot, "dead-minted", "digest-b")
	if err != nil {
		t.Fatalf("claimAskKey: %v", err)
	}
	if outcome.Claim != nil || outcome.Replay != nil {
		t.Fatalf("dead claimant with a recorded engagement id was taken over or replayed instead of refused: %#v", outcome)
	}
	if outcome.Refusal == nil || outcome.Refusal.EngagementID != "eng_dead" {
		t.Fatalf("refusal did not name the recorded engagement id: %#v", outcome)
	}
}
