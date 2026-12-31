// hire_gate_test.go — the two refusals ahead of the one verb that writes
// the shared beads ledger: dirty/untagged builds are refused for
// shared-state writes, and with no `bd` on PATH the refusal names the
// missing neighbour and the remedy, before any provider launch or
// worktree creation.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
	"github.com/peerrobots/peerrobots/internal/testutil/beadtest"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

// Without hireWorkersHere the test binary would start itself as the worker.
func hireWorkersHere(t *testing.T) {
	t.Helper()
	old := startHireWorkerProcess
	t.Cleanup(func() { startHireWorkerProcess = old })
	startHireWorkerProcess = func(cmd *exec.Cmd) error {
		runHireWorker(cmd.Args[len(cmd.Args)-1:], nil, cmd.Stderr.(*os.File))
		return nil
	}
}

func TestHireDefaultsToLocal(t *testing.T) {
	for _, tc := range []struct {
		tag    string
		voices int
	}{{"", 1}, {"v1.0.0", 1}, {"v1.0.0", 2}} {
		t.Run(tc.tag+"-voices-"+strconv.Itoa(tc.voices), func(t *testing.T) {
			setStamp(t, tc.tag, "abc123def", "false")
			launcher, out, errout, root := briefHarness(t, true, "local change")
			t.Setenv("PEER_HIRE_NO_BEAD", "")
			t.Setenv(bead.ActorEnv, "")
			t.Setenv("BD_ACTOR", "unrelated")
			marker := installRecordingBD(t)
			hireWorkersHere(t)
			wantRows := tc.voices
			if tc.voices > 1 {
				wantRows++
			}
			runHire([]string{"codex", "local change", "--voices", strconv.Itoa(tc.voices)}, out, errout)
			if launcher.calls != tc.voices {
				t.Fatalf("started %d voices, want %d: %s", launcher.calls, tc.voices, readFile(t, errout.Name()))
			}
			requireNoBDCalls(t, marker)
			rows, err := filepath.Glob(filepath.Join(root, "registry", "eng_*.json"))
			if err != nil || len(rows) != wantRows {
				t.Fatalf("saved rows = %v, %v", rows, err)
			}
			for _, path := range rows {
				id := strings.TrimSuffix(filepath.Base(path), ".json")
				row, err := registry.Load(filepath.Join(root, "registry"), id)
				if err != nil || !row.SkipsSharedLedger() || row.BeadActor != "" {
					t.Fatalf("%s is not a local hire: %+v, %v", id, row, err)
				}
			}
			if got := readFile(t, out.Name()); strings.Contains(got, "none") {
				t.Fatalf("a local hire printed a bead line: %q", got)
			}
		})
	}
}

func TestHireTrackingNeverFallsBackToLocal(t *testing.T) {
	for name, tc := range map[string]struct {
		args   []string
		actor  string
		noBead string
		want   int
	}{
		"actor flag":                 {args: []string{"--actor", "team/reviewer"}, want: exitRefused},
		"actor environment":          {actor: "team/reviewer", want: exitRefused},
		"parent":                     {args: []string{"--parent", "fixture-1"}, want: exitRefused},
		"actor flag against opt-out": {args: []string{"--actor", "team/reviewer"}, noBead: "1", want: exitUsage},
		"parent against opt-out":     {args: []string{"--parent", "fixture-1"}, noBead: "1", want: exitUsage},
		"actor flag with dev build":  {args: []string{"--actor", "team/reviewer", "--dev-build"}, want: exitUsage},
		"blank actor":                {args: []string{"--actor", " "}, want: exitUsage},
		"blank parent":               {args: []string{"--parent", ""}, want: exitUsage},
	} {
		t.Run(name, func(t *testing.T) {
			setStamp(t, "v1.0.0", "abc123def", "false")
			launcher, out, errout, _ := briefHarness(t, true, "tracked change")
			t.Setenv("PEER_HIRE_NO_BEAD", tc.noBead)
			t.Setenv(bead.ActorEnv, tc.actor)
			t.Setenv("PATH", t.TempDir())
			if code := runHire(append([]string{"codex", "tracked change"}, tc.args...), out, errout); code != tc.want || launcher.calls != 0 {
				t.Fatalf("exit = %d, want %d; launches = %d; stderr: %s", code, tc.want, launcher.calls, readFile(t, errout.Name()))
			}
		})
	}
}

// hireArgs is a validly-shaped hire invocation. Every test below runs with PATH set to an empty
// directory: the gate refuses before PATH matters, and under a mutated/absent gate the flow then
// dies on exec resolution instead of reaching a REAL bd write or codex launch.
var hireArgs = []string{"codex", "--actor", "team/reviewer", "test brief"}

func TestHireGate_UnstampedBuildRefused(t *testing.T) {
	setStamp(t, "", "", "")
	t.Setenv("PEER_HIRE_NO_BEAD", "")
	t.Setenv("PATH", t.TempDir())
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHire(hireArgs, stdout, stderr); got != exitRefused {
		t.Fatalf("exit = %d, want refused %d; stderr: %s", got, exitRefused, readFile(t, stderr.Name()))
	}
	msg := readFile(t, stderr.Name())
	if !strings.Contains(msg, "unstamped") || !strings.Contains(msg, "needs a tagged release") || !strings.Contains(msg, "leave out --actor") {
		t.Fatalf("refusal %q must name the unstamped state, shared-state rule, and local path", msg)
	}
}

func TestHire_CopilotNativeWindowsRefusalUsesRefusedExit(t *testing.T) {
	oldResolve := resolveHireLauncher
	t.Cleanup(func() { resolveHireLauncher = oldResolve })
	resolveHireLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return nil, "", "", &seats.HireRefusal{Seat: "copilot", Platform: "windows", Reason: seats.HireRefusalNativeWindowsUnfenced}
	}
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHire([]string{"copilot", "brief"}, stdout, stderr); got != exitRefused {
		t.Fatalf("exit = %d, want refused %d; stderr: %s", got, exitRefused, readFile(t, stderr.Name()))
	}
	if message := readFile(t, stderr.Name()); !strings.Contains(message, "native_windows_unfenced") {
		t.Fatalf("refusal must preserve its typed reason: %q", message)
	}
}

func TestHireDevBuild_ReleaseRefusedBeforeLedger(t *testing.T) {
	setStamp(t, "v1.0.0", "abc123def", "false")
	launcher, stdout, stderr, root := briefHarness(t, true, "test brief")
	t.Setenv("PEER_HIRE_NO_BEAD", "")
	t.Setenv("PATH", t.TempDir())
	if got := runHire([]string{"codex", "--dev-build", "test brief"}, stdout, stderr); got != exitUsage {
		t.Fatalf("exit = %d, want usage %d; stderr: %s", got, exitUsage, readFile(t, stderr.Name()))
	}
	if msg := readFile(t, stderr.Name()); !strings.Contains(msg, "this is a release") {
		t.Fatalf("release refusal %q must say that a release build uses the ledger", msg)
	}
	if launcher.calls != 0 {
		t.Fatalf("release refusal launched %d provider calls", launcher.calls)
	}
	for _, path := range []string{filepath.Join(root, "registry"), filepath.Join(root, "events", "events.jsonl")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("release refusal created %s: %v", path, err)
		}
	}
}

func TestHireDevBuild_AcceptsEveryNonReleaseBuild(t *testing.T) {
	for _, tc := range []struct {
		name, version, commit, dirty string
	}{
		{name: "unstamped"},
		{name: "untagged", version: "v1.0.0-1-gabc123", commit: "abc123def", dirty: "false"},
		{name: "dirty", version: "v1.0.0", commit: "abc123def", dirty: "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setStamp(t, tc.version, tc.commit, tc.dirty)
			launcher, stdout, stderr, _ := briefHarness(t, true, "test brief")
			t.Setenv("PEER_HIRE_NO_BEAD", "")
			t.Setenv("PEER_HIRE_ACTOR", "")
			t.Setenv("BD_ACTOR", "")
			marker := installRecordingBD(t)
			if got := runHire([]string{"codex", "--dev-build", "test brief"}, stdout, stderr); got != exitProviderFailed {
				t.Fatalf("dev-build exit = %d, want provider failure %d; stderr: %s", got, exitProviderFailed, readFile(t, stderr.Name()))
			}
			if launcher.calls != 1 {
				t.Fatalf("dev-build provider calls = %d, want one", launcher.calls)
			}
			if msg := readFile(t, stderr.Name()); !strings.Contains(msg, " ("+tc.name+"), no bead") {
				t.Fatalf("dev-build receipt %q does not name %s", msg, tc.name)
			}
			requireNoBDCalls(t, marker)
			if msg := readFile(t, stderr.Name()); strings.Contains(msg, "actor_required") {
				t.Fatalf("--dev-build unexpectedly required an actor: %q", msg)
			}
		})
	}
}

func TestHireDevBuild_PlannedIsUsageError(t *testing.T) {
	setStamp(t, "v1.0.0-1-gabc123", "abc123def", "false")
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHire([]string{"--planned", "--json", "--dev-build", "codex", "test brief"}, stdout, stderr); got != exitUsage {
		t.Fatalf("exit = %d, want usage %d; stderr: %s", got, exitUsage, readFile(t, stderr.Name()))
	}
	if msg := readFile(t, stderr.Name()); !strings.Contains(msg, "--planned and --dev-build cannot be combined") {
		t.Fatalf("planned refusal %q must name both incompatible flags", msg)
	}
}

func TestHireDevBuild_ParentIsUsageError(t *testing.T) {
	setStamp(t, "v1.0.0-1-gabc123", "abc123def", "false")
	t.Setenv("PEER_HIRE_NO_BEAD", "")
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHire([]string{"codex", "--dev-build", "--parent", "parent-1", "test brief"}, stdout, stderr); got != exitUsage {
		t.Fatalf("exit = %d, want usage %d; stderr: %s", got, exitUsage, readFile(t, stderr.Name()))
	}
	if msg := readFile(t, stderr.Name()); !strings.Contains(msg, "--dev-build cannot be combined with --actor or --parent") {
		t.Fatalf("parent refusal %q must name the incompatible flags", msg)
	}
}

func TestHireDevBuild_SkipsLedgerAndRecordsBuildOnStartedEvent(t *testing.T) {
	setStamp(t, "v1.2.3-4-gabc123", "abc123def", "false")
	launcher, stdout, stderr, root := briefHarness(t, true, "dev build brief")
	t.Setenv("PEER_HIRE_NO_BEAD", "")
	t.Setenv("PEER_HIRE_ACTOR", "")
	t.Setenv("BD_ACTOR", "")
	marker := installRecordingBD(t)

	if got := runHire([]string{"codex", "--dev-build", "dev build brief"}, stdout, stderr); got != exitProviderFailed {
		t.Fatalf("exit = %d, want provider failure %d; stderr: %s", got, exitProviderFailed, readFile(t, stderr.Name()))
	}
	if launcher.calls != 1 {
		t.Fatalf("provider calls = %d, want one local-only engagement", launcher.calls)
	}
	if msg := readFile(t, stderr.Name()); !strings.Contains(msg, "dev build v1.2.3-4-gabc123 (untagged), no bead") {
		t.Fatalf("stderr %q does not carry the dev-build receipt", msg)
	}
	if got := strings.TrimSpace(readFile(t, stdout.Name())); got != "" {
		t.Fatalf("stdout = %q, want nothing: there is no bead and no answer", got)
	}
	requireNoBDCalls(t, marker)
	if msg := readFile(t, stderr.Name()); strings.Contains(msg, "actor_required") {
		t.Fatalf("--dev-build unexpectedly required an actor: %q", msg)
	}

	raw, err := os.ReadFile(filepath.Join(root, "events", "events.jsonl"))
	if err != nil {
		t.Fatalf("read started event: %v", err)
	}
	var started map[string]interface{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var event map[string]interface{}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("decode event: %v", err)
		}
		if event["event_type"] == "engagement_started" {
			started = event
			break
		}
	}
	if started == nil {
		t.Fatal("dev build emitted no engagement_started event")
	}
	data, ok := started["data"].(map[string]interface{})
	if !ok {
		t.Fatalf("started data = %#v", started["data"])
	}
	if data["ledger"] != "skipped-dev-build" {
		t.Fatalf("started ledger = %#v, want skipped-dev-build", data["ledger"])
	}
	build, ok := data["build"].(map[string]interface{})
	if !ok || build["stamped"] != true || build["dirty"] != false || build["release"] != false || build["version"] != "v1.2.3-4-gabc123" {
		t.Fatalf("started build = %#v, want stamped untagged build facts", build)
	}
	engagementID, _ := started["engagement_id"].(string)
	row, err := registry.Load(filepath.Join(root, "registry"), engagementID)
	if err != nil {
		t.Fatalf("read durable ledger mode: %v", err)
	}
	if row.Ledger != registry.LedgerSkippedDevBuild {
		t.Fatalf("durable ledger = %q, want %q", row.Ledger, registry.LedgerSkippedDevBuild)
	}
}

func TestHireDevBuild_UnstampedStartedEventUsesNonemptyVersion(t *testing.T) {
	setStamp(t, "", "", "")
	launcher, stdout, stderr, root := briefHarness(t, true, "unstamped brief")
	t.Setenv("PEER_HIRE_NO_BEAD", "")
	if got := runHire([]string{"codex", "--dev-build", "unstamped brief"}, stdout, stderr); got != exitProviderFailed {
		t.Fatalf("exit = %d, want provider failure %d; stderr: %s", got, exitProviderFailed, readFile(t, stderr.Name()))
	}
	if launcher.calls != 1 {
		t.Fatalf("provider calls = %d, want one", launcher.calls)
	}
	raw, err := os.ReadFile(filepath.Join(root, "events", "events.jsonl"))
	if err != nil {
		t.Fatalf("read started event: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var event map[string]interface{}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("decode event: %v", err)
		}
		if event["event_type"] != "engagement_started" {
			continue
		}
		data, _ := event["data"].(map[string]interface{})
		build, _ := data["build"].(map[string]interface{})
		if build["version"] != "development" {
			t.Fatalf("unstamped build version = %#v, want development", build["version"])
		}
		return
	}
	t.Fatal("unstamped dev build emitted no engagement_started event")
}

func lifecycleFixtureRow(t *testing.T, root, id string, ledger registry.LedgerMode) *registry.Row {
	t.Helper()
	beadID := "bead-fixture"
	row := statusTestRow(id, registry.StateInvoking)
	row.Verb = "hire"
	row.FenceBasis = fence.BasisNoInvocation
	row.BeadID = &beadID
	row.BeadActor = "operator/fixture"
	row.Ledger = ledger
	if err := registry.Create(filepath.Join(root, "registry"), row); err != nil {
		t.Fatalf("create fixture row: %v", err)
	}
	return row
}

func requireNoopLifecycleRunner(t *testing.T, opts engage.HireOptions) {
	t.Helper()
	if _, ok := opts.BeadRunner.(bead.NoopRunner); !ok {
		t.Fatalf("runner = %T, want NoopRunner for stored local-only row", opts.BeadRunner)
	}
	if opts.BeadActor != "" {
		t.Fatalf("actor = %q, want no actor for stored local-only row", opts.BeadActor)
	}
}

func TestHireDevBuild_LifecycleUsesStoredLocalLedgerMode(t *testing.T) {
	setStamp(t, "v1.0.0-1-gabc123", "abc123def", "false")
	for _, flag := range []bool{false, true} {
		for _, verb := range []string{"kill", "finish", "redispatch"} {
			t.Run(verb+"-dev-flag-"+map[bool]string{false: "absent", true: "present"}[flag], func(t *testing.T) {
				_, stdout, stderr, root := briefHarness(t, true, "test brief")
				t.Setenv("PEER_HIRE_NO_BEAD", "")
				t.Setenv("PEER_HIRE_ACTOR", "")
				row := lifecycleFixtureRow(t, root, "eng_local_"+verb+map[bool]string{false: "0", true: "1"}[flag], registry.LedgerSkippedDevBuild)
				called := false

				switch verb {
				case "kill":
					old := killParentHire
					t.Cleanup(func() { killParentHire = old })
					killParentHire = func(_ context.Context, opts engage.HireOptions, _ *pevent.Writer, parentID string, _ bool) (*engage.KillResult, error) {
						called = true
						if parentID != row.EngagementID {
							t.Fatalf("kill parent = %q, want %q", parentID, row.EngagementID)
						}
						requireNoopLifecycleRunner(t, opts)
						return &engage.KillResult{Outcome: "error"}, nil
					}
				case "finish":
					old := finishParentHire
					t.Cleanup(func() { finishParentHire = old })
					finishParentHire = func(_ context.Context, opts engage.HireOptions, _ *pevent.Writer, parentID string) (*engage.HireResult, error) {
						called = true
						if parentID != row.EngagementID {
							t.Fatalf("finish parent = %q, want %q", parentID, row.EngagementID)
						}
						requireNoopLifecycleRunner(t, opts)
						return &engage.HireResult{}, nil
					}
				case "redispatch":
					old := redispatchParentHire
					t.Cleanup(func() { redispatchParentHire = old })
					redispatchParentHire = func(_ context.Context, opts engage.HireOptions, _ driver.Launcher, _ *pevent.Writer, parentID string) (*engage.RedispatchResult, error) {
						called = true
						if parentID != row.EngagementID {
							t.Fatalf("redispatch parent = %q, want %q", parentID, row.EngagementID)
						}
						requireNoopLifecycleRunner(t, opts)
						return &engage.RedispatchResult{ParentEngagementID: "eng_replacement", OldParentEngagementID: row.EngagementID, BeadID: "noop-bead", Voices: []engage.HireMintVoice{{EngagementID: "eng_replacement_voice", Refused: true}}}, nil
					}
				}

				args := []string{verb}
				if flag {
					args = append(args, "--dev-build")
				}
				if verb == "redispatch" && flag {
					args = append(args, "--json")
				}
				args = append(args, row.EngagementID)
				got := runHire(args, stdout, stderr)
				if verb == "redispatch" {
					if got != exitTransactionError {
						t.Fatalf("redispatch exit = %d, want transaction error after all stubbed voices refuse; stderr: %s", got, readFile(t, stderr.Name()))
					}
				} else if got != exitOK {
					t.Fatalf("%s exit = %d, want ok; stderr: %s", verb, got, readFile(t, stderr.Name()))
				}
				if !called {
					t.Fatalf("%s did not reach engagement operation", verb)
				}
				if verb == "redispatch" {
					if flag {
						if stdout := readFile(t, stdout.Name()); !strings.Contains(stdout, `"bead_id":"none"`) || !strings.Contains(stdout, `"ledger":"skipped-dev-build"`) {
							t.Fatalf("redispatch JSON %q must report the local-only ledger", stdout)
						}
						if stderr := readFile(t, stderr.Name()); !strings.Contains(stderr, "dev build v1.0.0-1-gabc123 (untagged), no bead") {
							t.Fatalf("redispatch receipt %q does not disclose dev-build mode", stderr)
						}
					} else if stderr := readFile(t, stderr.Name()); strings.Contains(stderr, "bead") {
						t.Fatalf("redispatch text %q must not show the synthetic bead id", stderr)
					}
				}
			})
		}
	}
}

func TestHireDevBuild_LifecycleRefusesSharedLedgerRows(t *testing.T) {
	setStamp(t, "v1.0.0-1-gabc123", "abc123def", "false")
	for _, localOnly := range []struct {
		name string
		args []string
		env  string
	}{
		{name: "dev-build", args: []string{"--dev-build"}},
		{name: "internal-no-bead", env: "1"},
	} {
		for _, verb := range []string{"kill", "finish", "redispatch"} {
			t.Run(verb+"-"+localOnly.name, func(t *testing.T) {
				_, stdout, stderr, root := briefHarness(t, true, "test brief")
				t.Setenv("PEER_HIRE_NO_BEAD", localOnly.env)
				row := lifecycleFixtureRow(t, root, "eng_shared_"+verb, registry.LedgerSharedBeads)
				args := append([]string{verb}, localOnly.args...)
				if verb == "redispatch" {
					args = append(args, "--json")
				}
				args = append(args, row.EngagementID)
				if got := runHire(args, stdout, stderr); got != exitUsage {
					t.Fatalf("exit = %d, want usage %d; stderr: %s", got, exitUsage, readFile(t, stderr.Name()))
				}
				if msg := readFile(t, stderr.Name()); !strings.Contains(msg, "has bead bead-fixture") {
					t.Fatalf("shared-ledger refusal %q must name the existing bead", msg)
				}
				if verb == "redispatch" {
					var out struct {
						EngagementID string `json:"engagement_id"`
						Error        struct {
							Message string `json:"message"`
						} `json:"error"`
					}
					if err := json.Unmarshal([]byte(readFile(t, stdout.Name())), &out); err != nil {
						t.Fatalf("redispatch refusal JSON: %v; stdout=%q", err, readFile(t, stdout.Name()))
					}
					if out.EngagementID != row.EngagementID || !strings.Contains(out.Error.Message, "bead-fixture") {
						t.Fatalf("redispatch refusal JSON = %#v, want engagement and bead id", out)
					}
				}
			})
		}
	}
}

func installRecordingBD(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	marker := filepath.Join(dir, "calls")
	fakecli.Install(t, dir, "bd", fakecli.Config{Record: &fakecli.Record{Path: marker, Append: true, Text: "called\n"}})
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	beadtest.Trust(t, bead.SetTrust, ".")
	return marker
}

func requireNoBDCalls(t *testing.T, marker string) {
	t.Helper()
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("local-only hire invoked bd; marker=%s err=%v", marker, err)
	}
}

func TestHireReap_DevBuildParentSkipsSharedLedger(t *testing.T) {
	_, stdout, stderr, root := briefHarness(t, true, "test brief")
	t.Setenv("PEER_HIRE_NO_BEAD", "")
	marker := installRecordingBD(t)
	row := lifecycleFixtureRow(t, root, "eng_reap_dev_build", registry.LedgerSkippedDevBuild)

	if got := runHire([]string{"reap"}, stdout, stderr); got != exitOK {
		t.Fatalf("reap exit = %d, want ok %d; stderr: %s", got, exitOK, readFile(t, stderr.Name()))
	}
	requireNoBDCalls(t, marker)
	reloaded, err := registry.Load(filepath.Join(root, "registry"), row.EngagementID)
	if err != nil {
		t.Fatalf("load reaped parent: %v", err)
	}
	if reloaded.State != registry.StateError {
		t.Fatalf("reaped local-only parent state = %q, want error", reloaded.State)
	}
}

func TestHireReap_LocalOnlyReapPreservesTrackedParent(t *testing.T) {
	_, stdout, stderr, root := briefHarness(t, true, "test brief")
	t.Setenv("PEER_HIRE_NO_BEAD", "1")
	marker := installRecordingBD(t)
	row := lifecycleFixtureRow(t, root, "eng_reap_local_only_tracked", registry.LedgerSharedBeads)

	if got := runHire([]string{"reap"}, stdout, stderr); got != exitOK {
		t.Fatalf("reap exit = %d, want ok %d; stderr: %s", got, exitOK, readFile(t, stderr.Name()))
	}
	requireNoBDCalls(t, marker)
	reloaded, err := registry.Load(filepath.Join(root, "registry"), row.EngagementID)
	if err != nil {
		t.Fatalf("load reaped parent: %v", err)
	}
	if reloaded.State != registry.StateInvoking {
		t.Fatalf("a local-only reap must preserve a tracked parent untouched, got state %q", reloaded.State)
	}
	if msg := readFile(t, stderr.Name()); !strings.Contains(msg, "kept ") || !strings.Contains(msg, row.EngagementID) {
		t.Fatalf("stderr %q must name the preserved tracked parent", msg)
	}
}

func TestHireReap_CorruptRowSweepsSiblingAndExitsTransactionError(t *testing.T) {
	_, stdout, stderr, root := briefHarness(t, true, "test brief")
	row := lifecycleFixtureRow(t, root, "eng_reap_healthy_sibling", registry.LedgerSkippedDevBuild)
	const corruptID = "000-corrupt"
	if err := os.WriteFile(filepath.Join(root, "registry", corruptID+".json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := runHire([]string{"reap"}, stdout, stderr); got != exitTransactionError {
		t.Fatalf("reap exit = %d, want transaction error %d; stderr: %s", got, exitTransactionError, readFile(t, stderr.Name()))
	}
	reloaded, err := registry.Load(filepath.Join(root, "registry"), row.EngagementID)
	if err != nil {
		t.Fatalf("load healthy sibling: %v", err)
	}
	if reloaded.State != registry.StateError {
		t.Fatalf("healthy sibling state = %q, want error after sweep", reloaded.State)
	}
	if message := readFile(t, stderr.Name()); !strings.Contains(message, corruptID) || !strings.Contains(message, "could not read") {
		t.Fatalf("stderr did not report corrupt row: %q", message)
	}
}

func TestHireDevBuild_LifecycleReleaseRefusal(t *testing.T) {
	setStamp(t, "v1.0.0", "abc123def", "false")
	for _, verb := range []string{"kill", "finish", "redispatch"} {
		t.Run(verb, func(t *testing.T) {
			stdout, stderr := withFakeStdio(t, t.TempDir(), "")
			if got := runHire([]string{verb, "--dev-build", "eng_missing"}, stdout, stderr); got != exitUsage {
				t.Fatalf("exit = %d, want usage %d; stderr: %s", got, exitUsage, readFile(t, stderr.Name()))
			}
			if msg := readFile(t, stderr.Name()); !strings.Contains(msg, "this is a release") {
				t.Fatalf("release refusal %q must name the ledger", msg)
			}
		})
	}
}

func TestHireDevBuild_HelpNamesTheSanctionedAndInternalForms(t *testing.T) {
	body, ok := helpBody("hire")
	if !ok {
		t.Fatal("missing hire help")
	}
	for _, want := range []string{"--dev-build", "no bead", "tagged build"} {
		if !strings.Contains(body, want) {
			t.Fatalf("hire help does not name %q", want)
		}
	}
}

func TestHireGate_DirtyBuildRefused(t *testing.T) {
	setStamp(t, "v1.0.0", "abc123def", "true")
	t.Setenv("PEER_HIRE_NO_BEAD", "")
	t.Setenv("PATH", t.TempDir())
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHire(hireArgs, stdout, stderr); got != exitRefused {
		t.Fatalf("exit = %d, want refused %d", got, exitRefused)
	}
	if msg := readFile(t, stderr.Name()); !strings.Contains(msg, "this build is modified") {
		t.Fatalf("refusal %q must name the dirty state", msg)
	}
}

func TestHireGate_UntaggedBuildRefused(t *testing.T) {
	setStamp(t, "v0.9.0-12-gabc123", "abc123def", "false")
	t.Setenv("PEER_HIRE_NO_BEAD", "")
	t.Setenv("PATH", t.TempDir())
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHire(hireArgs, stdout, stderr); got != exitRefused {
		t.Fatalf("exit = %d, want refused %d", got, exitRefused)
	}
	if msg := readFile(t, stderr.Name()); !strings.Contains(msg, "untagged") {
		t.Fatalf("refusal %q must name the untagged state", msg)
	}
}

func TestHireGate_NoBdOnPathRefusedWithNamedRemedy(t *testing.T) {
	setStamp(t, "v1.0.0", "abc123def", "false")
	t.Setenv("PEER_HIRE_NO_BEAD", "")
	t.Setenv("PATH", t.TempDir())
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHire(hireArgs, stdout, stderr); got != exitRefused {
		t.Fatalf("exit = %d, want refused %d; stderr: %s", got, exitRefused, readFile(t, stderr.Name()))
	}
	msg := readFile(t, stderr.Name())
	for _, want := range []string{"bd is not on PATH", "leave them out for a local hire"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("refusal %q must contain %q (the named neighbour and remedy)", msg, want)
		}
	}
}

func TestHireGate_SkippedWhenNoBead(t *testing.T) {
	setStamp(t, "", "", "")
	t.Setenv("PEER_HIRE_NO_BEAD", "1")
	t.Setenv("PATH", t.TempDir())
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHire([]string{"codex", "test brief"}, stdout, stderr); got == exitRefused {
		t.Fatalf("gate fired despite PEER_HIRE_NO_BEAD=1; stderr: %s", readFile(t, stderr.Name()))
	}
	if msg := readFile(t, stderr.Name()); strings.Contains(msg, "refusing hire") {
		t.Fatalf("stderr %q carries the gate refusal despite PEER_HIRE_NO_BEAD=1", msg)
	}
}

func TestHireOutsideRepoRefusesAndCreatesNothing(t *testing.T) {
	setStamp(t, "v1.0.0", "abc123def", "false")
	t.Setenv("PEER_HIRE_NO_BEAD", "1")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin, home := t.TempDir(), t.TempDir()
	fakecli.Install(t, bin, "copilot", fakecli.Config{})
	fakecli.Install(t, bin, "codex", fakecli.Config{})
	t.Setenv("PATH", bin+string(os.PathListSeparator)+filepath.Dir(git))
	t.Setenv("HOME", home)
	signIn := filepath.Join(home, ".copilot", "config.json")
	if err := errors.Join(os.MkdirAll(filepath.Dir(signIn), 0o700), os.WriteFile(signIn, []byte(`{"copilotTokens":{"https://github.com:nobody":"none"},"lastLoggedInUser":{"host":"https://github.com","login":"nobody"}}`), 0o600)); err != nil {
		t.Fatal(err)
	}
	for seat, more := range map[string][]string{"codex": nil, "copilot": {"--role", "no-such-role"}} {
		cwd := t.TempDir()
		t.Chdir(cwd)
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		if got := runHire(append([]string{seat, "test brief"}, more...), stdout, stderr); got != exitTransactionError {
			t.Errorf("%s: exit = %d, want %d", seat, got, exitTransactionError)
		}
		if msg := readFile(t, stderr.Name()); !strings.Contains(msg, "a hire needs a Git repository") || !strings.Contains(msg, "git init") {
			t.Errorf("%s: stderr %q doesn't say what to do", seat, msg)
		}
		if entries, err := os.ReadDir(cwd); err != nil || len(entries) != 0 {
			t.Errorf("%s: a refused hire left %v (%v)", seat, entries, err)
		}
	}
}
