package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
)

func probe(v string) func() string {
	return func() string { return v }
}

func matchingPin() string {
	return gemini.CheckAgyVersion("").Pin
}

func TestRun_RefusesOnDrift_ThenOverrideFlagSucceeds(t *testing.T) {
	drifted := gemini.CheckAgyVersion("9.9.9")
	if !drifted.Drifted {
		t.Fatalf("test fixture assumption broken: %q should be drifted", "9.9.9")
	}

	root := t.TempDir()
	if rc := run(nil, probe("9.9.9"), root); rc != 1 {
		t.Fatalf("run(no override, drifted) = %d, want 1 (refusal)", rc)
	}

	root2 := t.TempDir()
	if rc := run([]string{"--allow-agy-drift"}, probe("9.9.9"), root2); rc != 0 {
		t.Fatalf("run(--allow-agy-drift, drifted) = %d, want 0", rc)
	}
}

func TestRun_MatchNeverRefuses(t *testing.T) {
	root := t.TempDir()
	if rc := run(nil, probe(matchingPin()), root); rc != 0 {
		t.Fatalf("run(matching pin) = %d, want 0", rc)
	}
	if _, err := os.Stat(filepath.Join(root, ".agents", "release-preflight-log.jsonl")); err == nil {
		t.Fatalf("expected no audit log written on a clean match")
	}
}

func TestRun_AbsentRefusesUnlessOverridden(t *testing.T) {
	root := t.TempDir()
	if rc := run(nil, probe(""), root); rc != 1 {
		t.Fatalf("run(absent, no override) = %d, want 1", rc)
	}

	root2 := t.TempDir()
	if rc := run([]string{"--allow-agy-drift"}, probe(""), root2); rc != 0 {
		t.Fatalf("run(absent, override) = %d, want 0", rc)
	}
}

func TestRun_TimeoutTreatedAsAbsent(t *testing.T) {
	slowAbsent := func() string {
		time.Sleep(20 * time.Millisecond)
		return ""
	}
	root := t.TempDir()
	if rc := run(nil, slowAbsent, root); rc != 1 {
		t.Fatalf("run(timeout-as-absent, no override) = %d, want 1", rc)
	}
}

func TestRun_DriftIsAudited(t *testing.T) {
	root := t.TempDir()
	if rc := run([]string{"--allow-agy-drift"}, probe("9.9.9"), root); rc != 0 {
		t.Fatalf("run() = %d, want 0", rc)
	}
	blob, err := os.ReadFile(filepath.Join(root, ".agents", "release-preflight-log.jsonl"))
	if err != nil {
		t.Fatalf("expected an audit log entry, got error: %v", err)
	}
	got := string(blob)
	for _, want := range []string{`"drifted":true`, `"override_used":true`, `"installed":"9.9.9"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("audit log %q missing %q", got, want)
		}
	}
}

func TestRun_EnvVarOverrideHasNoEffect(t *testing.T) {
	t.Setenv("PEER_RELEASE_ALLOW_AGY_DRIFT", "1")
	root := t.TempDir()
	if rc := run(nil, probe("9.9.9"), root); rc != 1 {
		t.Fatalf("run(drifted, env var set, NO flag) = %d, want 1 — the env var must have NO effect", rc)
	}
}

func TestRun_UnwritableAuditLogRefusesEvenWithOverride(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix-only by design: a chmod-read-only dir is still writable on windows")
	}
	root := t.TempDir()
	agentsDir := filepath.Join(root, ".agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.Chmod(agentsDir, 0o500); err != nil {
		t.Fatalf("setup: chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(agentsDir, 0o755) })

	if os.Geteuid() == 0 {
		t.Skip("running as root: a read-only directory mode does not block root's writes, so this refusal cannot be exercised")
	}

	rc := run([]string{"--allow-agy-drift"}, probe("9.9.9"), root)
	if rc != 1 {
		t.Fatalf("run(override, unwritable .agents) = %d, want 1 (audit failure refuses even with override)", rc)
	}
	if _, err := os.Stat(filepath.Join(agentsDir, "release-preflight-log.jsonl")); err == nil {
		t.Fatalf("expected no audit log file to have been written")
	}
}

func demosOK(bool) error  { return nil }
func demosBad(bool) error { return errors.New("1 frame(s) drifted") }

func TestRunWith_CheckDemosOff_IgnoresDemosResult(t *testing.T) {
	root := t.TempDir()
	called := false
	checkDemos := func(bool) error { called = true; return errors.New("1 frame(s) drifted") }
	if rc := runWith(nil, probe(matchingPin()), root, checkDemos); rc != 0 {
		t.Fatalf("runWith(no --check-demos, failing checkDemos) = %d, want 0 — the flag is opt-in", rc)
	}
	if called {
		t.Fatalf("runWith(no --check-demos) invoked checkDemos anyway — the flag must gate the call, not just the exit code")
	}
}

func TestRunWith_CheckDemosAdvisory_FailureDoesNotRefuse(t *testing.T) {
	root := t.TempDir()
	if rc := runWith([]string{"--check-demos"}, probe(matchingPin()), root, demosBad); rc != 0 {
		t.Fatalf("runWith(--check-demos, no --live, failing) = %d, want 0 (advisory only)", rc)
	}
}

func TestRunWith_CheckDemosLive_FailureRefuses(t *testing.T) {
	root := t.TempDir()
	if rc := runWith([]string{"--check-demos", "--live"}, probe(matchingPin()), root, demosBad); rc != 1 {
		t.Fatalf("runWith(--check-demos, --live, failing) = %d, want 1 (blocking)", rc)
	}
}

func TestRunWith_CheckDemosLive_PassSucceeds(t *testing.T) {
	root := t.TempDir()
	if rc := runWith([]string{"--check-demos", "--live"}, probe(matchingPin()), root, demosOK); rc != 0 {
		t.Fatalf("runWith(--check-demos, --live, passing) = %d, want 0", rc)
	}
}

func TestRunWith_CheckDemosLive_AgyDriftStillRefuses(t *testing.T) {
	root := t.TempDir()
	if rc := runWith([]string{"--check-demos", "--live"}, probe("9.9.9"), root, demosOK); rc != 1 {
		t.Fatalf("runWith(drifted pin, --check-demos --live, demos passing) = %d, want 1 (agy drift still refuses)", rc)
	}
}

func TestRunWith_CheckDemos_PassesLiveThrough(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"--check-demos"}, false},
		{[]string{"--check-demos", "--live"}, true},
	} {
		got := !tc.want
		check := func(live bool) error { got = live; return nil }
		if rc := runWith(tc.args, probe(matchingPin()), t.TempDir(), check); rc != 0 {
			t.Fatalf("runWith(%v) = %d, want 0", tc.args, rc)
		}
		if got != tc.want {
			t.Fatalf("runWith(%v) passed live=%v to checkDemos, want %v", tc.args, got, tc.want)
		}
	}
}
