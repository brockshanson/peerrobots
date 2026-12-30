package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
)

// TestMain keeps the agy tests off this host's codex, CI and check records.
func TestMain(m *testing.M) {
	probeCodex = probe("codex-cli " + codex.CodexVersionMeasured())
	copilotVersion, _, _ := copilot.Measurement()
	probeCopilot = probe("GitHub Copilot CLI " + copilotVersion + ".")
	checkCIRehearsal = func(bool, string) int { return 0 }
	checkReleaseChecks = func([]string, string) int { return 0 }
	os.Exit(m.Run())
}

func withCodexProbe(t *testing.T, raw string) {
	t.Helper()
	old := probeCodex
	probeCodex = probe(raw)
	t.Cleanup(func() { probeCodex = old })
}

func TestRun_CodexDriftRefusesThenOverrideSucceeds(t *testing.T) {
	withCodexProbe(t, "codex-cli 9.9.9")
	if rc := run(nil, probe(matchingPin()), t.TempDir()); rc != 1 {
		t.Fatalf("run(codex drifted, no override) = %d, want 1", rc)
	}
	if rc := run([]string{"--allow-agy-drift"}, probe(matchingPin()), t.TempDir()); rc != 1 {
		t.Fatalf("run(codex drifted, only the agy flag) = %d, want 1: one seat's override must not clear the other", rc)
	}
	root := t.TempDir()
	if rc := run([]string{"--allow-codex-drift"}, probe(matchingPin()), root); rc != 0 {
		t.Fatalf("run(codex drifted, --allow-codex-drift) = %d, want 0", rc)
	}
	log, err := os.ReadFile(filepath.Join(root, ".agents", "release-preflight-log.jsonl"))
	if err != nil || !strings.Contains(string(log), `"seat":"codex"`) || !strings.Contains(string(log), `"installed":"9.9.9"`) {
		t.Fatalf("override not audited as a codex entry: %q (%v)", log, err)
	}
}

func TestRun_CodexAbsentRefuses(t *testing.T) {
	withCodexProbe(t, "")
	if rc := run(nil, probe(matchingPin()), t.TempDir()); rc != 1 {
		t.Fatalf("run(codex absent) = %d, want 1", rc)
	}
}

func TestRun_CodexMatchPasses(t *testing.T) {
	withCodexProbe(t, "codex-cli "+codex.CodexVersionMeasured())
	if rc := run(nil, probe(matchingPin()), t.TempDir()); rc != 0 {
		t.Fatalf("run(both match) = %d, want 0", rc)
	}
}
