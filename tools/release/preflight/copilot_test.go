package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
)

func withCopilotProbe(t *testing.T, raw string) {
	t.Helper()
	old := probeCopilot
	probeCopilot = probe(raw)
	t.Cleanup(func() { probeCopilot = old })
}

func TestRun_CopilotDriftRefusesThenOverrideSucceeds(t *testing.T) {
	withCopilotProbe(t, "GitHub Copilot CLI 9.9.9.")
	if rc := run(nil, probe(matchingPin()), t.TempDir()); rc != 1 {
		t.Fatalf("run(copilot drifted, no override) = %d, want 1", rc)
	}
	if rc := run([]string{"--allow-agy-drift"}, probe(matchingPin()), t.TempDir()); rc != 1 {
		t.Fatalf("run(copilot drifted, agy override) = %d, want 1", rc)
	}
	if rc := run([]string{"--allow-copilot-drift"}, probe(matchingPin()), t.TempDir()); rc != 0 {
		t.Fatalf("run(copilot drifted, override) = %d, want 0", rc)
	}
	root := t.TempDir()
	if rc := run([]string{"--allow-copilot-drift"}, probe(matchingPin()), root); rc != 0 {
		t.Fatalf("run(copilot drifted, audited override) = %d, want 0", rc)
	}
	log, err := os.ReadFile(filepath.Join(root, ".agents", "release-preflight-log.jsonl"))
	if err != nil || !strings.Contains(string(log), `"seat":"copilot"`) || !strings.Contains(string(log), `"installed":"9.9.9"`) {
		t.Fatalf("override not audited as a copilot entry: %q (%v)", log, err)
	}
}

func TestRun_CopilotDetectedVersionPasses(t *testing.T) {
	version, _, _ := copilot.Measurement()
	withCopilotProbe(t, version)
	if rc := run(nil, probe(matchingPin()), t.TempDir()); rc != 0 {
		t.Fatalf("run(copilot as DetectCopilotVersion returns it) = %d, want 0", rc)
	}
}

func TestRun_CopilotMatchPasses(t *testing.T) {
	version, _, _ := copilot.Measurement()
	withCopilotProbe(t, "GitHub Copilot CLI "+version+".")
	if rc := run(nil, probe(matchingPin()), t.TempDir()); rc != 0 {
		t.Fatalf("run(copilot match) = %d, want 0", rc)
	}
}
