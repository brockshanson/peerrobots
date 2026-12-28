package main

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestRunAskWorker_RefusesAHarnessRowBeforeResolving(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")

	row := &registry.Row{
		EngagementID: "eng_historical_harness_guard_001",
		Verb:         "harness",
		Seat:         "claude",
		DriverTier:   "session",
		State:        registry.StateMinting,
	}
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(root, "envelopes"))
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "events"))

	origResolve := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = origResolve })
	resolveAskLauncher = func(seat, explicitModel, explicitEffort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
		t.Fatalf("resolveAskLauncher must never be called for a non-ask row (seat=%q)", seat)
		return nil, "", "", nil
	}

	stdout, stderr := withFakeStdio(t, root, "")
	got := runAskWorker([]string{row.EngagementID}, stdout, stderr)
	if got != exitTransactionError {
		t.Fatalf("exit = %d, want transaction error %d", got, exitTransactionError)
	}
	stderrText := readFile(t, stderr.Name())
	if !strings.Contains(stderrText, "non-ask row") || !strings.Contains(stderrText, `"harness"`) {
		t.Fatalf("stderr = %q, want a refusal naming the non-ask verb", stderrText)
	}
}

func TestRunAskWorker_GenuineAskRowStillResolves(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")

	row := &registry.Row{
		EngagementID:   "eng_genuine_ask_claude_guard_001",
		Verb:           "ask",
		Seat:           "claude",
		DriverTier:     "process",
		State:          registry.StateMinting,
		ModelRequested: "opus",
	}
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(root, "envelopes"))
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "events"))

	origResolve := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = origResolve })
	called := false
	resolveAskLauncher = func(seat, explicitModel, explicitEffort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
		called = true
		return nil, "", "", fmt.Errorf("test: intentionally refuses to build a real launcher")
	}

	stdout, stderr := withFakeStdio(t, root, "")
	runAskWorker([]string{row.EngagementID}, stdout, stderr)
	if !called {
		t.Fatalf("resolveAskLauncher was never called for a genuine ask row; stderr=%q", readFile(t, stderr.Name()))
	}
}
