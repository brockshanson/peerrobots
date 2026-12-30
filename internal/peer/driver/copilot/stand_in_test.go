package copilot

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envallow/envallowtest"
)

func TestCopilotVersionChecksRunOutsideTheProject(t *testing.T) {
	copilot := envallowtest.OnlyOutside(t, "copilot", "GitHub Copilot CLI 1.0.90")
	if raw, err := probeCopilotVersionAt(copilot); err != nil || raw == "" {
		t.Errorf("setup's check = %q, %v", raw, err)
	}
	if got := probeVersion(copilot); got == "" {
		t.Error("the driver's check ran in the project")
	}
}

func TestCopilotRefusesAStandInItCannotFollow(t *testing.T) {
	shim := envallowtest.AsdfStandIn(t, "copilot", "exit 1")
	var refusal *driver.SeatBinaryError
	if got, err := New(Config{Binary: shim}).resolveBinary(); !errors.As(err, &refusal) || refusal.Reason != driver.SeatBinaryShim {
		t.Errorf("Copilot = %q, %v", got, err)
	}
	node := envallowtest.AsdfStandIn(t, "node", "exit 1")
	t.Setenv("PATH", filepath.Dir(node)+":/usr/bin:/bin")
	loader := filepath.Join(t.TempDir(), "npm-loader.js")
	if err := os.WriteFile(loader, []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := linkScriptInterpreter(runtime.GOOS, loader, "", t.TempDir()); !errors.As(err, &refusal) || refusal.Seat != "copilot node" {
		t.Errorf("Node = %q, %v", got, err)
	}
	git := envallowtest.AsdfStandIn(t, "git", "exit 1")
	t.Setenv("PATH", filepath.Dir(git))
	if err := linkHireBuildTools(t.TempDir()); !errors.As(err, &refusal) || refusal.Reason != driver.SeatBinaryShim {
		t.Errorf("a hire's git: %v", err)
	}
}
