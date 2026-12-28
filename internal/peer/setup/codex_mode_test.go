package setup

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDetect_ReportsCodexWindowsSandboxMode(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("[windows]\nsandbox = \"unelevated\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := Detect(testEnv(t, home, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	var codex *HostDetection
	for i := range d.Hosts {
		if d.Hosts[i].ID == "codex" {
			codex = &d.Hosts[i]
		}
	}
	if codex == nil {
		t.Fatal("no codex host in detection")
	}
	if runtime.GOOS != "windows" {
		if codex.SandboxMode != "" {
			t.Fatalf("off windows SandboxMode = %q, want empty", codex.SandboxMode)
		}
		return
	}
	if codex.SandboxMode != "unelevated" {
		t.Fatalf("SandboxMode = %q, want unelevated", codex.SandboxMode)
	}
	if !strings.Contains(strings.Join(codex.Notes, "\n"), "net and services are not enforced") {
		t.Fatalf("notes do not explain the mode: %q", codex.Notes)
	}
}

func TestCodexSandboxModeNote_EveryModeClaimsOnlyWhatWasMeasured(t *testing.T) {
	for mode, want := range map[string]string{
		"unelevated": "writes are limited",
		"elevated":   "has not measured",
		"":           "run codex once",
		"future":     "does not know",
	} {
		if got := codexSandboxModeNote(mode); !strings.Contains(got, want) {
			t.Errorf("mode %q note = %q, want it to say %q", mode, got, want)
		}
	}
}
