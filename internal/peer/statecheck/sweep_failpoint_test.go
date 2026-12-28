package statecheck_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/failpoint"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type commandObservation struct {
	stdout []byte
	stderr []byte
	code   int
}

type failpointCase struct {
	name       string
	occurrence int
}

// buildSweepCodexStub emits a native fixture because provider launchers now
// refuse script and package-manager shims. Its behavior remains filesystem-
// only: no provider request leaves this process.
func buildSweepCodexStub(t *testing.T, root, loginOutput string, loginExit int, providerMustNotRun bool) string {
	t.Helper()
	seatDir := filepath.Join(root, "seat")
	if err := os.MkdirAll(seatDir, 0o755); err != nil {
		t.Fatal(err)
	}
	providerOutput := `{"type":"thread.started","thread_id":"statecheck-crash-thread"}
{"type":"turn.started"}
{"type":"item.completed","item":{"type":"agent_message","text":"statecheck crash answer"}}
{"type":"turn.completed","usage":{}}
`
	source := fmt.Sprintf(`package main

import (
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--version" {
		fmt.Print("codex-cli 0.154.0\\n")
		return
	}
	if len(args) == 2 && args[0] == "login" && args[1] == "status" {
		fmt.Fprint(os.Stderr, %q)
		os.Exit(%d)
	}
	if %t {
		fmt.Fprintln(os.Stderr, "PROVIDER-MUST-NOT-RUN")
		os.Exit(99)
	}
	wd, _ := os.Getwd()
	engagement := filepath.Base(wd)
	output := filepath.Join(wd, engagement+".result")
	_ = os.WriteFile(output, []byte("statecheck crash answer\\n"), 0o600)
	_ = os.WriteFile(output+".provider-calls", []byte("provider-entered\\n"), 0o600)
	fmt.Print(%q)
}
`, loginOutput, loginExit, providerMustNotRun, providerOutput)
	sourcePath := filepath.Join(root, "native-codex-fixture.go")
	if err := os.WriteFile(sourcePath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(seatDir, "codex")
	build := exec.Command("go", "build", "-o", binary, sourcePath)
	build.Env = os.Environ()
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build native statecheck Codex fixture: %v\n%s", err, output)
	}
	return seatDir
}

func (c failpointCase) selector() string {
	return fmt.Sprintf("%s@%d", c.name, c.occurrence)
}

func TestSweepFailpoints(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("filesystem-only stub seat uses a POSIX shell")
	}
	t.Setenv("PEER_FAILPOINT", "")
	t.Setenv("PEER_STATECHECK_STRICT", "1")
	repoRoot := statecheckRepoRoot(t)
	root := t.TempDir()
	binary := filepath.Join(root, "peer")
	goTmp := filepath.Join(root, "go-tmp")
	if err := os.MkdirAll(goTmp, 0o755); err != nil {
		t.Fatalf("create GOTMPDIR: %v", err)
	}
	build := exec.Command("go", "build", "-tags", "failpoint,standins", "-o", binary, "./cmd/peer")
	build.Dir = repoRoot
	build.Env = replaceEnv(os.Environ(), "GOTMPDIR", goTmp)
	sweepRepo := initSweepGitRepo(t)
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build failpoint peer: %v\n%s", err, output)
	}

	seatDir := buildSweepCodexStub(t, root, "Logged in using ChatGPT\n", 0, false)
	base := filepath.Join(root, "base")
	baseRoots := sweepTestRoots(base)
	baseHome := filepath.Join(base, "home")
	policy := filepath.Join(baseHome, "config", "peerrobots", "policy.yaml")
	if err := errors.Join(os.MkdirAll(filepath.Dir(policy), 0o700), os.WriteFile(policy, []byte("secrets: anything\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", seatDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", baseHome)
	t.Setenv("CODEX_HOME", filepath.Join(baseHome, "codex-home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(baseHome, "config"))
	t.Setenv("PEER_ASK_LIMIT", "off")
	launcher, model, _, err := askseat.ResolveLauncher("codex", "statecheck", "", os.Getenv, io.Discard)
	if err != nil {
		t.Fatalf("resolve stub seat: %v", err)
	}
	minted, err := engage.MintAsk(engage.AskOptions{
		Request: "statecheck crash sweep", Seat: "codex", ModelRequested: model,
		RegistryRoot: baseRoots.registry, BlobRoot: baseRoots.blobs, EnvelopeRoot: baseRoots.envelopes,
		ScratchRoot: baseRoots.scratch, LogDir: baseRoots.events, SessionID: "statecheck", RunID: "crash-base",
		Stderr: io.Discard,
	}, launcher)
	if err != nil {
		t.Fatalf("mint crash-sweep base engagement: %v", err)
	}
	id := minted.EngagementID

	failpoints := []failpointCase{
		{name: failpoint.RegistryUpdateAfterLock, occurrence: 1},
		{name: failpoint.RegistryUpdateAfterLock, occurrence: 2},
		{name: failpoint.RegistryUpdateAfterTempWrite, occurrence: 1},
		{name: failpoint.RegistryUpdateAfterTempWrite, occurrence: 2},
		{name: failpoint.RegistryUpdateAfterRename, occurrence: 1},
		{name: failpoint.RegistryUpdateAfterRename, occurrence: 2},
		{name: failpoint.EnvelopeStoreBeforeCreate, occurrence: 1},
		{name: failpoint.EnvelopeStoreAfterCreate, occurrence: 1},
		{name: failpoint.EventsAppendBeforeWrite, occurrence: 1},
		{name: failpoint.EventsAppendBeforeWrite, occurrence: 3},
		{name: failpoint.EventsAppendAfterWrite, occurrence: 1},
		{name: failpoint.EventsAppendAfterWrite, occurrence: 3},
	}
	var findings, hard []string
	for index, crashCase := range failpoints {
		selector := crashCase.selector()
		controlRoot := filepath.Join(root, fmt.Sprintf("control-%d", index))
		crashRoot := filepath.Join(root, fmt.Sprintf("crash-%d", index))
		if err := copyTree(base, controlRoot); err != nil {
			t.Fatalf("%s copy control: %v", selector, err)
		}
		if err := copyTree(base, crashRoot); err != nil {
			t.Fatalf("%s copy crash: %v", selector, err)
		}
		if err := relocateMintedRow(base, controlRoot, id); err != nil {
			t.Fatalf("%s relocate control: %v", selector, err)
		}
		if err := relocateMintedRow(base, crashRoot, id); err != nil {
			t.Fatalf("%s relocate crash: %v", selector, err)
		}
		assertNoTreeReference(t, selector+" control", controlRoot, base)
		assertNoTreeReference(t, selector+" crash", crashRoot, base)

		controlEnv := peerStateEnv(seatDir, controlRoot)
		if got := runPeer(binary, repoRoot, controlEnv, "__ask-worker", id); got.code != 0 {
			t.Fatalf("%s control worker exit=%d stderr=%s", selector, got.code, got.stderr)
		}
		controlStatus := runPeer(binary, repoRoot, controlEnv, "status", id, "--json", "--now", "2100-01-01T00:00:00Z")
		controlResult := runPeer(binary, repoRoot, controlEnv, "result", id, "--raw")
		if controlStatus.code != 0 || controlResult.code != 0 {
			t.Fatalf("%s control observation status=%d result=%d status_err=%s result_err=%s", selector, controlStatus.code, controlResult.code, controlStatus.stderr, controlResult.stderr)
		}

		crashEnv := replaceEnv(peerStateEnv(seatDir, crashRoot), "PEER_FAILPOINT", selector+":exit")
		crashed := runPeer(binary, repoRoot, crashEnv, "__ask-worker", id)
		if crashed.code != 137 {
			t.Fatalf("%s did not die at failpoint: exit=%d stdout=%s stderr=%s", selector, crashed.code, crashed.stdout, crashed.stderr)
		}
		lockPath := filepath.Join(crashRoot, "registry", id+".lock")
		lockAged := false
		if _, err := os.Stat(lockPath); err == nil {
			old := time.Now().Add(-61 * time.Second)
			if err := os.Chtimes(lockPath, old, old); err != nil {
				t.Fatalf("%s age orphaned registry lock: %v", selector, err)
			}
			lockAged = true
		}
		recoveryEnv := peerStateEnv(seatDir, crashRoot)
		rowBeforeSweeps, beforeSweepLoadErr := registry.Load(filepath.Join(crashRoot, "registry"), id)
		sweeps := runRecoverySweeps(sweepRepo, crashRoot)
		statusAfterSweeps := runPeer(binary, repoRoot, recoveryEnv, "status", id, "--json", "--now", "2100-01-01T00:00:00Z")
		rowAfterSweeps, sweepLoadErr := registry.Load(filepath.Join(crashRoot, "registry"), id)
		recoveryPath := ""
		escape := commandObservation{}
		if sweepLoadErr == nil && !rowAfterSweeps.State.Terminal() {
			escape = runPeer(binary, repoRoot, recoveryEnv, "ask", "kill", id, "--confirm-stranded", "--json")
			if escape.code == 0 {
				recoveryPath = "operator_escape"
			}
		} else if sweepLoadErr == nil {
			if beforeSweepLoadErr == nil && !rowBeforeSweeps.State.Terminal() {
				recoveryPath = "reaper"
			} else {
				recoveryPath = "already_terminal_before_recovery"
			}
		}
		crashStatus := runPeer(binary, repoRoot, recoveryEnv, "status", id, "--json", "--now", "2100-01-01T00:00:00Z")
		crashResult := runPeer(binary, repoRoot, recoveryEnv, "result", id, "--raw")
		recoveryEvidence := fmt.Sprintf("lock_aged=%t; worker_retry=not_run(no_replay); row_before_sweeps=%v; sweeps=%q; status_after_sweeps(exit=%d stderr=%q); sweep_row_load=%v; escape(exit=%d stderr=%q); recovery_path=%s; final_status(exit=%d stderr=%q); final_result(exit=%d stderr=%q)",
			lockAged, beforeSweepLoadErr, normalizedText([]byte(sweeps), crashRoot), statusAfterSweeps.code, normalizedText(statusAfterSweeps.stderr, crashRoot), sweepLoadErr, escape.code, normalizedText(escape.stderr, crashRoot), recoveryPath, crashStatus.code, normalizedText(crashStatus.stderr, crashRoot), crashResult.code, normalizedText(crashResult.stderr, crashRoot))
		row, loadErr := registry.Load(filepath.Join(crashRoot, "registry"), id)
		if loadErr != nil {
			hard = append(hard, fmt.Sprintf("%s: recovery left the registry unreadable: %v; recovery=%s", selector, loadErr, recoveryEvidence))
			continue
		}
		providerCalls := countProviderCalls(row)
		if providerCalls > 1 {
			hard = append(hard, fmt.Sprintf("%s: uncertain spawn replayed provider %d times (v1 promise contradiction); recovery=%s", selector, providerCalls, recoveryEvidence))
		}
		statusIdentical := bytes.Equal(normalizeStateOutput(controlStatus.stdout, controlRoot), normalizeStateOutput(crashStatus.stdout, crashRoot))
		resultIdentical := bytes.Equal(normalizeStateOutput(controlResult.stdout, controlRoot), normalizeStateOutput(crashResult.stdout, crashRoot))
		identical := statusIdentical && resultIdentical && controlStatus.code == crashStatus.code && controlResult.code == crashResult.code
		if identical {
			t.Logf("%s: normalized status/result identical after full recovery; provider_calls=%d; %s", selector, providerCalls, recoveryEvidence)
			continue
		}
		if row.State.Terminal() {
			if recoveryPath == "" {
				hard = append(hard, fmt.Sprintf("%s: terminal row has no asserted recovery path; recovery=%s", selector, recoveryEvidence))
				continue
			}
			if providerCalls > 0 && durableResultExists(crashRoot, row) && (crashResult.code != 0 || !resultIdentical) {
				hard = append(hard, fmt.Sprintf("%s: terminalization hid a durable result from peer result; recovery=%s", selector, recoveryEvidence))
				continue
			}
			t.Logf("%s: converged through %s to terminal state=%s; provider_calls=%d; normalized_status_identical=%t result_identical=%t; %s", selector, recoveryPath, row.State, providerCalls, statusIdentical, resultIdentical, recoveryEvidence)
			continue
		}
		comparisonEvidence := stateOutputEvidence(controlStatus, controlResult, crashStatus, crashResult, controlRoot, crashRoot)
		findings = append(findings, fmt.Sprintf("%s: future-clock reapers and the confirmed escape hatch left state=%s (provider_calls=%d); normalized status/result diverged from control and did not converge terminal. The no-replay half of the v1 promise is %s. comparison_stdout=%s. recovery=%s", selector, row.State, providerCalls, map[bool]string{true: "upheld", false: "contradicted"}[providerCalls <= 1], comparisonEvidence, recoveryEvidence))
	}
	if len(hard) > 0 {
		t.Errorf("failpoint recovery broke the no-replay promise or the registry:\n- %s", strings.Join(hard, "\n- "))
	}
	if len(findings) > 0 {
		if os.Getenv("PEER_STATECHECK_STRICT") == "1" {
			t.Errorf("failpoint recovery findings:\n- %s", strings.Join(findings, "\n- "))
		} else {
			t.Logf("known failpoint recovery findings (F-01; PEER_STATECHECK_STRICT=1 fails them):\n- %s", strings.Join(findings, "\n- "))
		}
	}
}

// TestSweepFailpointsSignedOut runs the detached-worker half of the sweep
// through the turn-zero refusal path. The main crash sweep needs a successful
// provider to cover invoke/harvest; without this companion its signed-in stub
// would let a regression skip the refusal transaction entirely.
func TestSweepFailpointsSignedOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("filesystem-only stub seat uses a POSIX shell")
	}
	repoRoot := statecheckRepoRoot(t)
	root := t.TempDir()
	binary := filepath.Join(root, "peer")
	goTmp := filepath.Join(root, "go-tmp")
	if err := os.MkdirAll(goTmp, 0o755); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-tags", "failpoint,standins", "-o", binary, "./cmd/peer")
	build.Dir = repoRoot
	build.Env = replaceEnv(os.Environ(), "GOTMPDIR", goTmp)
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build signed-out failpoint peer: %v\n%s", err, output)
	}
	seatDir := buildSweepCodexStub(t, root, "Not logged in\n", 1, true)
	base := filepath.Join(root, "state")
	roots := sweepTestRoots(base)
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", seatDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex-home"))
	t.Setenv("PEER_ASK_LIMIT", "off")
	launcher, model, _, err := askseat.ResolveLauncher("codex", "statecheck", "", os.Getenv, io.Discard)
	if err != nil {
		t.Fatalf("resolve signed-out stub seat: %v", err)
	}
	minted, err := engage.MintAsk(engage.AskOptions{
		Request: "statecheck signed-out refusal", Seat: "codex", ModelRequested: model,
		RegistryRoot: roots.registry, BlobRoot: roots.blobs, EnvelopeRoot: roots.envelopes,
		ScratchRoot: roots.scratch, LogDir: roots.events, SessionID: "statecheck", RunID: "signed-out",
		Stderr: io.Discard,
	}, launcher)
	if err != nil {
		t.Fatalf("mint signed-out engagement: %v", err)
	}
	got := runPeer(binary, repoRoot, peerStateEnv(seatDir, base), "__ask-worker", minted.EngagementID)
	if got.code != 0 || bytes.Contains(got.stderr, []byte("PROVIDER-MUST-NOT-RUN")) {
		t.Fatalf("signed-out worker exit=%d stderr=%s", got.code, got.stderr)
	}
	row, err := registry.Load(roots.registry, minted.EngagementID)
	if err != nil || row.State != registry.StateError || row.Turns != 0 {
		t.Fatalf("signed-out row=%+v err=%v, want terminal turn-zero refusal", row, err)
	}
	env, err := envelope.ReadTurn(roots.envelopes, minted.EngagementID, 0)
	if err != nil || env.Error == nil || env.Error.Code != "sign_in_required" || !strings.Contains(env.Error.Message, "codex is not signed in") {
		t.Fatalf("signed-out receipt=%+v err=%v", env, err)
	}

	// The companion must also cross a crash boundary in the refusal write
	// itself. Otherwise its merely signed-out control could pass while the
	// full failpoint sweep still never reaches turn-zero refusal. The receipt
	// comes first by design: a crash may leave the mint row pending, but it
	// must never leave a terminal row that has no result to read.
	crashedMint, err := engage.MintAsk(engage.AskOptions{
		Request: "statecheck signed-out refusal crash", Seat: "codex", ModelRequested: model,
		RegistryRoot: roots.registry, BlobRoot: roots.blobs, EnvelopeRoot: roots.envelopes,
		ScratchRoot: roots.scratch, LogDir: roots.events, SessionID: "statecheck", RunID: "signed-out-crash",
		Stderr: io.Discard,
	}, launcher)
	if err != nil {
		t.Fatalf("mint signed-out crash engagement: %v", err)
	}
	crashEnv := replaceEnv(peerStateEnv(seatDir, base), "PEER_FAILPOINT", failpoint.EnvelopeStoreAfterCreate+"@1:exit")
	crashed := runPeer(binary, repoRoot, crashEnv, "__ask-worker", crashedMint.EngagementID)
	if crashed.code != 137 || bytes.Contains(crashed.stderr, []byte("PROVIDER-MUST-NOT-RUN")) {
		t.Fatalf("signed-out refusal failpoint exit=%d stderr=%s", crashed.code, crashed.stderr)
	}
	crashEnvReceipt, err := envelope.ReadTurn(roots.envelopes, crashedMint.EngagementID, 0)
	if err != nil || crashEnvReceipt.Error == nil || crashEnvReceipt.Error.Code != "sign_in_required" {
		t.Fatalf("crashed signed-out receipt=%+v err=%v", crashEnvReceipt, err)
	}
}

func durableResultExists(stateRoot string, row *registry.Row) bool {
	// Count only receipts the regular reader can discover, never sidecars.
	if turns, err := envelope.Turns(filepath.Join(stateRoot, "envelopes"), row.EngagementID); err == nil && len(turns) > 0 {
		return true
	}
	if row.Workdir != nil {
		if _, err := os.Stat(filepath.Join(*row.Workdir, row.EngagementID+".result")); err == nil {
			return true
		}
	}
	return false
}

func statecheckRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("resolve repository root from %s: %v", wd, err)
	}
	return root
}

func peerStateEnv(seatDir, root string) []string {
	home := filepath.Join(root, "home")
	env := os.Environ()
	for _, assignment := range []string{
		"PATH=" + seatDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + home,
		"CODEX_HOME=" + filepath.Join(home, "codex-home"),
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
		"PEERROBOTS_DIR=" + root,
		"PEER_ASK_LIMIT=off",
		"PEER_FAILPOINT=",
	} {
		key, value, _ := strings.Cut(assignment, "=")
		env = replaceEnv(env, key, value)
	}
	return env
}

func runRecoverySweeps(repoRoot, stateRoot string) string {
	future := func() time.Time {
		return time.Date(2100, time.January, 1, 0, 0, 0, 0, time.UTC)
	}
	host, _ := os.Hostname()
	var evidence strings.Builder
	worktreeResult, worktreeErr := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot: repoRoot, WorktreeRoot: filepath.Join(stateRoot, "worktrees"), RegistryRoot: filepath.Join(stateRoot, "registry"),
		ArchiveRoot: filepath.Join(stateRoot, "archive"), EnvelopeRoot: filepath.Join(stateRoot, "envelopes"),
		Now: future, Probe: func(int) bool { return false }, Host: host,
	})
	fmt.Fprintf(&evidence, "worktree(err=%v result=%+v); ", worktreeErr, worktreeResult)
	strandedStderrPath := filepath.Join(stateRoot, "recovery-stranded.stderr")
	strandedStderr, openErr := os.OpenFile(strandedStderrPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if openErr != nil {
		fmt.Fprintf(&evidence, "stranded(stderr_open=%v); ", openErr)
		return evidence.String()
	}
	strandedResult, strandedErr := reaper.SweepStrandedInvocations(reaper.StrandedInvocationSweepOptions{
		RegistryRoot: filepath.Join(stateRoot, "registry"), LeaseDir: filepath.Join(stateRoot, "registry"), EnvelopeRoot: filepath.Join(stateRoot, "envelopes"), BlobRoot: filepath.Join(stateRoot, "blobs"),
		Now: future, Probe: func(int) bool { return false }, Host: host, Stderr: strandedStderr,
	})
	strandedCloseErr := strandedStderr.Close()
	strandedStderrBody, strandedReadErr := os.ReadFile(strandedStderrPath)
	fmt.Fprintf(&evidence, "stranded(err=%v result=%+v stderr=%q stderr_close=%v stderr_read=%v); ", strandedErr, strandedResult, strandedStderrBody, strandedCloseErr, strandedReadErr)
	parentStderrPath := filepath.Join(stateRoot, "recovery-parent.stderr")
	parentStderr, openErr := os.OpenFile(parentStderrPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if openErr != nil {
		fmt.Fprintf(&evidence, "parent(stderr_open=%v); ", openErr)
		return evidence.String()
	}
	parentResult, parentErr := reaper.SweepParentedHires(reaper.ParentSweepOptions{
		RegistryRoot: filepath.Join(stateRoot, "registry"), LeaseDir: filepath.Join(stateRoot, "registry"),
		Now: future, Probe: func(int) bool { return false }, Host: host, Stderr: parentStderr,
	})
	parentCloseErr := parentStderr.Close()
	parentStderrBody, parentReadErr := os.ReadFile(parentStderrPath)
	fmt.Fprintf(&evidence, "parent(err=%v result=%+v stderr=%q stderr_close=%v stderr_read=%v); ", parentErr, parentResult, parentStderrBody, parentCloseErr, parentReadErr)
	askPlanStderrPath := filepath.Join(stateRoot, "recovery-ask-plan.stderr")
	askPlanStderr, openErr := os.OpenFile(askPlanStderrPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if openErr != nil {
		fmt.Fprintf(&evidence, "ask-plan(stderr_open=%v)", openErr)
		return evidence.String()
	}
	askPlanResult, askPlanErr := reaper.SweepAskPlans(reaper.AskPlanSweepOptions{
		RegistryRoot: filepath.Join(stateRoot, "registry"), LeaseDir: filepath.Join(stateRoot, "registry"),
		Now: future, Probe: func(int) bool { return false }, Host: host, Stderr: askPlanStderr,
	})
	askPlanCloseErr := askPlanStderr.Close()
	askPlanStderrBody, askPlanReadErr := os.ReadFile(askPlanStderrPath)
	fmt.Fprintf(&evidence, "ask-plan(err=%v result=%+v stderr=%q stderr_close=%v stderr_read=%v)", askPlanErr, askPlanResult, askPlanStderrBody, askPlanCloseErr, askPlanReadErr)
	return evidence.String()
}

type sweepRoots struct {
	registry, blobs, envelopes, scratch, events string
}

func sweepTestRoots(base string) sweepRoots {
	return sweepRoots{
		registry: filepath.Join(base, "registry"), blobs: filepath.Join(base, "blobs"),
		envelopes: filepath.Join(base, "envelopes"), scratch: filepath.Join(base, "scratch"),
		events: filepath.Join(base, "events"),
	}
}

func initSweepGitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=statecheck", "GIT_AUTHOR_EMAIL=statecheck@example.invalid", "GIT_COMMITTER_NAME=statecheck", "GIT_COMMITTER_EMAIL=statecheck@example.invalid")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	runGit("init", "-q")
	if err := os.WriteFile(filepath.Join(root, "README"), []byte("statecheck\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README")
	runGit("commit", "-qm", "test: initialize failpoint sweep fixture")
	return root
}

func normalizeStateOutput(body []byte, root string) []byte {
	return bytes.ReplaceAll(body, []byte(root), []byte("<STATE_ROOT>"))
}

func normalizedText(body []byte, root string) string {
	return strings.TrimSpace(string(normalizeStateOutput(body, root)))
}

const stateOutputEvidenceLimit = 512

func boundedNormalizedText(body []byte, root string) string {
	text := normalizedText(body, root)
	if len(text) <= stateOutputEvidenceLimit {
		return text
	}
	return text[:stateOutputEvidenceLimit] + "…<truncated>"
}

func stateOutputEvidence(controlStatus, controlResult, crashStatus, crashResult commandObservation, controlRoot, crashRoot string) string {
	return fmt.Sprintf("control_status=%q control_result=%q crash_status=%q crash_result=%q",
		boundedNormalizedText(controlStatus.stdout, controlRoot),
		boundedNormalizedText(controlResult.stdout, controlRoot),
		boundedNormalizedText(crashStatus.stdout, crashRoot),
		boundedNormalizedText(crashResult.stdout, crashRoot))
}

func TestStateOutputEvidenceNormalizesAndBoundsControlAndCrash(t *testing.T) {
	controlRoot := "/control/root"
	crashRoot := "/crash/root"
	long := strings.Repeat("x", stateOutputEvidenceLimit+1)
	evidence := stateOutputEvidence(
		commandObservation{stdout: []byte(controlRoot + "/status " + long)},
		commandObservation{stdout: []byte(controlRoot + "/result")},
		commandObservation{stdout: []byte(crashRoot + "/status")},
		commandObservation{stdout: []byte(crashRoot + "/result")},
		controlRoot, crashRoot,
	)
	if !strings.Contains(evidence, "control_status=") || !strings.Contains(evidence, "control_result=") || !strings.Contains(evidence, "crash_status=") || !strings.Contains(evidence, "crash_result=") {
		t.Fatalf("comparison evidence omitted an observation: %s", evidence)
	}
	if strings.Contains(evidence, controlRoot) || strings.Contains(evidence, crashRoot) || !strings.Contains(evidence, "<STATE_ROOT>") {
		t.Fatalf("comparison evidence did not normalize state roots: %s", evidence)
	}
	if !strings.Contains(evidence, "…<truncated>") {
		t.Fatalf("comparison evidence did not bound long stdout: %s", evidence)
	}
}

func assertNoTreeReference(t *testing.T, label, root, forbidden string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(body, []byte(forbidden)) {
			return fmt.Errorf("%s still references shared base root", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

func runPeer(binary, dir string, env []string, args ...string) commandObservation {
	cmd := exec.Command(binary, args...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		code = -1
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		}
	}
	return commandObservation{stdout: stdout.Bytes(), stderr: stderr.Bytes(), code: code}
}

func relocateMintedRow(fromRoot, toRoot, id string) error {
	registryRoot := filepath.Join(toRoot, "registry")
	row, err := registry.Load(registryRoot, id)
	if err != nil {
		return err
	}
	brief, err := os.ReadFile(row.Brief.Path)
	if err != nil {
		return err
	}
	relocatedBrief := bytes.ReplaceAll(brief, []byte(fromRoot), []byte(toRoot))
	briefRef, err := blob.Write(filepath.Join(toRoot, "blobs"), relocatedBrief)
	if err != nil {
		return err
	}
	oldClonedBrief := strings.Replace(row.Brief.Path, fromRoot, toRoot, 1)
	_, err = registry.Update(registryRoot, id, func(row *registry.Row) error {
		row.Brief = registry.BriefRef{SHA256: briefRef.SHA256, Path: briefRef.Path, Bytes: briefRef.Bytes}
		if row.Workdir != nil {
			path := strings.Replace(*row.Workdir, fromRoot, toRoot, 1)
			row.Workdir = &path
		}
		return nil
	})
	if err != nil {
		return err
	}
	if oldClonedBrief != briefRef.Path {
		if err := os.Remove(oldClonedBrief); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func countProviderCalls(row *registry.Row) int {
	if row == nil || row.Workdir == nil {
		return 0
	}
	body, err := os.ReadFile(filepath.Join(*row.Workdir, row.EngagementID+".result.provider-calls"))
	if err != nil {
		return 0
	}
	return bytes.Count(body, []byte("provider-entered\n"))
}

func copyTree(source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, body, info.Mode().Perm())
	})
}
