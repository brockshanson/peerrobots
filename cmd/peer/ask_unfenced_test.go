package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractAskUnfencedFlags(t *testing.T) {
	on, rest, err := extractAskUnfencedFlags([]string{"gemini", "--unfenced", "brief", "--confirm-unfenced", "--", "--unfenced"})
	if err != nil || !on || strings.Join(rest, " ") != "gemini brief -- --unfenced" {
		t.Fatal(on, rest, err)
	}
	for _, args := range [][]string{{"--unfenced"}, {"--confirm-unfenced"}} {
		if _, _, err := extractAskUnfencedFlags(args); err == nil {
			t.Fatalf("%v accepted alone", args)
		}
	}
	if on, _, err := extractAskUnfencedFlags([]string{"codex", "b"}); on || err != nil {
		t.Fatal("unfenced without the flags", on, err)
	}
}

func TestAskAtWorktreeRootOverride(t *testing.T) {
	override := filepath.Join(t.TempDir(), "ask-at-elsewhere")
	t.Setenv("PEERROBOTS_DIR", "")
	t.Setenv("PEER_ASK_AT_WORKTREE_ROOT", override)
	if got := askAtWorktreeRootFromEnv(os.Getenv); got != override {
		t.Fatalf("override ignored: %s", got)
	}
	worker := map[string]string{}
	for _, kv := range workerStateEnv(os.Environ(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()) {
		k, v, _ := strings.Cut(kv, "=")
		worker[k] = v
	}
	if got := askAtWorktreeRootFromEnv(func(k string) string { return worker[k] }); got != override {
		t.Fatalf("a detached worker resolves the --at root to %s, not %s, so it would never remove the worktree", got, override)
	}
	root := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", root)
	if got := askAtWorktreeRootFromEnv(os.Getenv); got != filepath.Join(root, "ask-at") {
		t.Fatalf("PEERROBOTS_DIR must win: %s", got)
	}
}
