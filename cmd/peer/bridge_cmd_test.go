package main

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
)

func TestBridgeContractVersionPrintsRuntimeConstant(t *testing.T) {
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runBridge([]string{"contract-version"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want %d; stderr: %s", got, exitOK, readFile(t, stderr.Name()))
	}
	out := strings.TrimSpace(readFile(t, stdout.Name()))
	if out != bridge.ContractVersion {
		t.Fatalf("printed %q, want the runtime constant %q — a future skew-check hook depends on this being the same value peer bridge.ContractVersion holds", out, bridge.ContractVersion)
	}
}

func TestBridgeNoSubcommandIsUsageError(t *testing.T) {
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runBridge(nil, stdout, stderr); got != exitUsage {
		t.Fatalf("exit = %d, want exitUsage %d", got, exitUsage)
	}
}

func TestBridgeUnknownSubcommandIsUsageError(t *testing.T) {
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runBridge([]string{"nope"}, stdout, stderr); got != exitUsage {
		t.Fatalf("exit = %d, want exitUsage %d", got, exitUsage)
	}
}
