package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

type plannedLedger struct {
	creates, claims int
	probeErr        error
}

func (l *plannedLedger) ProbeLedger(context.Context) error { return l.probeErr }

func (l *plannedLedger) Create(context.Context, string, string, string, string) (string, error) {
	l.creates++
	return "fixture-bead", nil
}
func (l *plannedLedger) Claim(context.Context, string, string) error { l.claims++; return nil }
func (l *plannedLedger) Release(context.Context, string, string, string) error {
	return nil
}
func (l *plannedLedger) Comment(context.Context, string, string) error { return nil }
func (l *plannedLedger) Close(context.Context, string, string) error   { return nil }

func plannedHireFixture(t *testing.T, spawnErr error) *[]string {
	spawned, _ := plannedHireFixtureWithLedger(t, spawnErr)
	return spawned
}

func plannedHireFixtureWithLedger(t *testing.T, spawnErr error) (*[]string, *plannedLedger) {
	t.Helper()
	return plannedHireFixtureLedger(t, spawnErr)
}

func plannedHireFixtureLedger(t *testing.T, spawnErr error) (*[]string, *plannedLedger) {
	t.Helper()
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "--allow-empty", "-m", "test: fixture"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	t.Chdir(repo)
	t.Setenv("PEERROBOTS_DIR", filepath.Join(t.TempDir(), "state"))
	t.Setenv("PEER_MCP_HIRE_BASE", "HEAD")
	bd := fakecli.Install(t, t.TempDir(), "bd", fakecli.Config{ExitCode: 99})
	ledger := &plannedLedger{}
	oldDeps, oldResolve, oldSpawn := plannedHireDependencies, resolvePlannedHireLauncher, spawnPlannedHireWorker
	t.Cleanup(func() {
		plannedHireDependencies, resolvePlannedHireLauncher, spawnPlannedHireWorker = oldDeps, oldResolve, oldSpawn
	})
	plannedHireDependencies = &hireauth.Dependencies{CleanRelease: func() bool { return true }, LookPath: func(string) (string, error) { return bd, nil }, Runner: func(string, string) (bead.Runner, error) { return ledger, nil }}
	resolvePlannedHireLauncher = resolveHireDetachTestLauncher
	spawned := &[]string{}
	spawnPlannedHireWorker = func(id, _ string, _ hireauth.Config, _ registry.MCPExecution) error {
		*spawned = append(*spawned, id)
		return spawnErr
	}
	return spawned, ledger
}

func runPlannedHireJSON(t *testing.T, args ...string) (int, plannedHireStart) {
	t.Helper()
	code, out, _ := runPlannedHireRaw(t, args...)
	return code, out
}

func runPlannedHireRaw(t *testing.T, args ...string) (int, plannedHireStart, string) {
	t.Helper()
	dir := t.TempDir()
	o, e := withFakeStdio(t, dir, "")
	code := runHire(args, o, e)
	o.Close()
	e.Close()
	var out plannedHireStart
	raw := readFile(t, filepath.Join(dir, "stdout"))
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("stdout is not the hire_start object: %v\n%s", err, raw)
		}
	}
	return code, out, raw
}

var plannedHireCheckout, _ = filepath.Abs("../..")

func validateHireStart(t *testing.T, raw string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable for schema validation")
	}
	repo := plannedHireCheckout
	script := `const fs=require('fs');const Ajv=require('ajv/dist/2020');const add=require('ajv-formats');const ajv=new Ajv({strict:false});add(ajv);ajv.addSchema(JSON.parse(fs.readFileSync('schemas/peer-status.v1.json')));const v=ajv.compile(JSON.parse(fs.readFileSync('schemas/peer-hire-start.v1.json')));const r=JSON.parse(fs.readFileSync(0,'utf8'));if(!v(r))throw Error(JSON.stringify(v.errors));`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = repo
	cmd.Stdin = strings.NewReader(raw)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("hire_start object violates schemas/peer-hire-start.v1.json: %v %s\n%s", err, out, raw)
	}
}

func TestPlannedHireEffortFlagReachesResolver(t *testing.T) {
	plannedHireFixture(t, nil)
	var gotSeat, gotModel, gotEffort string
	resolvePlannedHireLauncher = func(seat, model, effort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
		gotSeat, gotModel, gotEffort = seat, model, effort
		return resolveHireDetachTestLauncher(seat, model, effort, getenv, stderr)
	}
	code, _ := runPlannedHireJSON(t, "--planned", "--json", "--model", "gpt-6.1-terra", "--effort", "medium", "codex", "--", "do the thing")
	if code != exitOK {
		t.Fatalf("hire exit=%d; --effort must be accepted by the planned-hire parser", code)
	}
	if gotSeat != "codex" || gotModel != "gpt-6.1-terra" || gotEffort != "medium" {
		t.Fatalf("resolver saw seat=%q model=%q effort=%q, want codex/gpt-6.1-terra/medium", gotSeat, gotModel, gotEffort)
	}
}

func TestPlannedHireObjectsMatchTheirSchema(t *testing.T) {
	plannedHireFixture(t, nil)
	_, _, started := runPlannedHireRaw(t, "--planned", "--json", "--voices", "2", "--model", "gpt-6.1-terra", "codex", "--", "do the thing")
	validateHireStart(t, started)
	t.Setenv("PEER_MCP_HIRE_BASE", "")
	_, _, refused := runPlannedHireRaw(t, "--planned", "--json", "codex", "--", "do the thing")
	validateHireStart(t, refused)
}

func TestPlannedHireStatusMatchesStatusSchema(t *testing.T) {
	plannedHireFixture(t, nil)
	code, started := runPlannedHireJSON(t, "--planned", "--json", "--model", "gpt-6.1-terra", "codex", "--", "do the thing")
	if code != exitOK {
		t.Fatalf("hire exit %d %+v", code, started)
	}
	dir := t.TempDir()
	o, e := withFakeStdio(t, dir, "")
	code = runStatus([]string{"--json", started.PlanID}, o, e)
	o.Close()
	e.Close()
	raw := readFile(t, filepath.Join(dir, "stdout"))
	if code != exitOK || !strings.Contains(raw, `"status_version": "v2:`) {
		t.Fatalf("status exit %d; want a v2 status_version for a hire row:\n%s", code, raw)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable for schema validation")
	}
	script := `const fs=require('fs');const Ajv=require('ajv/dist/2020');const add=require('ajv-formats');const ajv=new Ajv({strict:false});add(ajv);const v=ajv.compile(JSON.parse(fs.readFileSync('schemas/peer-status.v1.json')));const r=JSON.parse(fs.readFileSync(0,'utf8'));if(!v(r))throw Error(JSON.stringify(v.errors));`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = plannedHireCheckout
	cmd.Stdin = strings.NewReader(raw)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("status object for a hire row violates schemas/peer-status.v1.json: %v %s\n%s", err, out, raw)
	}
}

func TestPlannedHireUnconfiguredRefusesWithoutAdmission(t *testing.T) {
	t.Setenv("PEER_MCP_HIRE_BASE", "")
	code, out := runPlannedHireJSON(t, "--planned", "--json", "codex", "--", "do the thing")
	if code != exitRefused || out.Outcome != "unavailable" || out.Failure == nil || out.Failure.Code != "hire_configuration_unavailable" || out.Reservation != "not_reserved" || out.EngagementID != nil {
		t.Fatalf("exit %d object %+v", code, out)
	}
}

func TestPlannedHireUsage(t *testing.T) {
	for _, args := range [][]string{
		{"--planned", "codex", "--", "brief"},
		{"--planned", "--json", "--voices", "5", "codex", "--", "brief"},
		{"--planned", "--json", "codex"},
		{"--planned", "--json", "--parent", "bad id", "codex", "--", "brief"},
	} {
		if code, _ := runPlannedHireJSON(t, args...); code != exitUsage {
			t.Fatalf("%v exit %d, want usage", args, code)
		}
	}
}

func TestPlannedHireMultiVoiceFixtureIDRefusesBeforeEffects(t *testing.T) {
	spawned, ledger := plannedHireFixtureWithLedger(t, nil)
	t.Setenv("PEER_ENGAGEMENT_ID", seamEngagementID)

	code, out := runPlannedHireJSON(t, "--planned", "--json", "--voices", "2", "--model", "gpt-6.1-terra", "codex", "--", "do the thing")
	if code != exitTransactionError || out.Outcome != "unavailable" || out.Failure == nil || out.Failure.Code != "hire_identity_unavailable" {
		t.Fatalf("fixture-ID multi-voice hire = exit %d object %+v", code, out)
	}
	if len(*spawned) != 0 || ledger.creates != 0 || ledger.claims != 0 {
		t.Fatalf("refusal crossed an effect boundary: spawned=%v ledger=%+v", *spawned, ledger)
	}
	if _, err := os.Stat(os.Getenv("PEERROBOTS_DIR")); !os.IsNotExist(err) {
		t.Fatalf("refusal created state at %s: %v", os.Getenv("PEERROBOTS_DIR"), err)
	}
}

func TestPlannedHireStartsOneWorkerPerAdmittedVoice(t *testing.T) {
	for _, voices := range []string{"1", "2"} {
		t.Run(voices, func(t *testing.T) {
			spawned := plannedHireFixture(t, nil)
			code, out := runPlannedHireJSON(t, "--planned", "--json", "--voices", voices, "--model", "gpt-6.1-terra", "codex", "--", "do the thing")
			if code != exitOK || out.Kind != "hire_start" || out.Outcome != "started" || out.Partial || out.Reservation != "confirmed" {
				t.Fatalf("exit %d object %+v failure %+v", code, out, out.Failure)
			}
			want := 1
			if voices == "2" {
				want = 2
			}
			if len(out.Members) != want || len(*spawned) != want {
				t.Fatalf("members %+v spawned %v", out.Members, *spawned)
			}
			for i, m := range out.Members {
				if m.Dispatch != "spawned" || m.Row != "confirmed" || m.ID != (*spawned)[i] || m.Role == "judge" {
					t.Fatalf("member %d = %+v", i, m)
				}
			}
			if out.Admission == nil || !out.Admission.Admitted || out.Admission.ChargedUnits < want || out.HireAdmission == nil || out.BeadID == nil || *out.BeadID != "fixture-bead" {
				t.Fatalf("admission/custody projection %+v", out)
			}
			if voices == "1" && (out.EngagementID == nil || *out.EngagementID != out.PlanID) {
				t.Fatalf("single voice is not confirmed as its plan: %+v", out)
			}
		})
	}
}

func TestPlannedHireSpawnFailureIsSettledNotLive(t *testing.T) {
	plannedHireFixture(t, errors.New("spawn refused"))
	code, out := runPlannedHireJSON(t, "--planned", "--json", "--model", "gpt-6.1-terra", "codex", "--", "do the thing")
	if code != exitTransactionError || out.Outcome != "failed" || !out.Partial || out.Failure == nil || out.Failure.Code != "hire_start_unavailable" {
		t.Fatalf("exit %d object %+v", code, out)
	}
	if len(out.Members) != 1 || out.Members[0].Dispatch != "spawn_failed" || out.Members[0].Terminalization != "confirmed" {
		t.Fatalf("spawn failure left a live-looking member: %+v", out.Members)
	}
}

func TestPlannedHireRefusesWhenBeadsAreOff(t *testing.T) {
	t.Setenv("PEER_HIRE_NO_BEAD", "1")
	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	code := runHire([]string{"--planned", "--json", "--model", "gpt-6.1-terra", "codex", "--", "do the thing"}, stdout, stderr)
	stdout.Close()
	stderr.Close()
	if got := readFile(t, filepath.Join(dir, "stderr")); code != exitUsage || !strings.Contains(got, "unset PEER_HIRE_NO_BEAD") {
		t.Fatalf("exit %d, stderr %q", code, got)
	}
}

func TestPlannedHireNamesAnOldGitAsTheReason(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake git is a shell script")
	}
	spawned := plannedHireFixture(t, nil)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \" $* \" in *\" version \"*) echo 'git version 2.39.5'; exit;; esac\nexec '" + git + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	code, out := runPlannedHireJSON(t, "--planned", "--json", "--model", "gpt-6.1-terra", "codex", "--", "do the thing")
	if code != exitRefused || out.Outcome != "unavailable" || out.Partial || out.Failure == nil || out.Failure.Code != "git_unsupported" || out.Failure.Precondition != "git_2_40_or_newer" || out.Reservation != "not_reserved" {
		t.Fatalf("exit %d object %+v failure %+v", code, out, out.Failure)
	}
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "not charged: a hire needs Git 2.40 or newer") || len(*spawned) != 0 {
		t.Fatalf("warnings %q spawned %v", out.Warnings, *spawned)
	}
}

type plannedGemini struct{ hireDetachTestLauncher }

func (*plannedGemini) Seat() driver.SeatID { return "gemini" }

func TestAPlannedGeminiHireWorksOutsideATemporaryFolder(t *testing.T) {
	for _, seat := range []string{"gemini", "codex"} {
		plannedHireFixture(t, nil)
		resolvePlannedHireLauncher = func(seat, _, _ string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
			if seat == "gemini" {
				return &plannedGemini{}, "a-model", "", nil
			}
			return &hireDetachTestLauncher{}, "a-model", "", nil
		}
		moved, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		before := outsideTemp
		t.Cleanup(func() { outsideTemp = before })
		outsideTemp = func(string, func(string) string) string { return moved }
		var told string
		spawnPlannedHireWorker = func(_, _ string, cfg hireauth.Config, _ registry.MCPExecution) error {
			told = cfg.WorktreeRoot
			return nil
		}
		code, out := runPlannedHireJSON(t, "--planned", "--json", "--model", "a-model", seat, "--", "do the thing")
		if code != exitOK || len(out.Members) != 1 {
			t.Fatalf("%s: exit %d %+v", seat, code, out)
		}
		row, err := registry.Load(registryRootFromEnv(os.Getenv), out.Members[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if want := seat == "gemini"; (told == moved) != want || (filepath.Dir(*row.Workdir) == moved) != want {
			t.Errorf("%s: the worker looks in %s, the worktree is %s", seat, told, *row.Workdir)
		}
	}
}
