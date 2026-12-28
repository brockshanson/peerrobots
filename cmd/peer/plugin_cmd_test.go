package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoPluginPayloadDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(wd, "..", "..", "plugin", "payload")
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("plugin/payload not found at %s: %v", dir, err)
	}
	return dir
}

func TestPluginEmit_ClaudeHostWritesExpectedFiles(t *testing.T) {
	payload := repoPluginPayloadDir(t)
	out := filepath.Join(t.TempDir(), "peer-plugin")

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	code := runPlugin([]string{"emit", "--host", "claude", "--payload", payload, "--out", out}, stdout, stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, want %d; stderr: %s", code, exitOK, readFile(t, stderr.Name()))
	}
	for _, rel := range []string{
		filepath.Join(".claude-plugin", "plugin.json"),
		".mcp.json",
		filepath.Join("hooks", "hooks.json"),
		filepath.Join("commands", "ask.md"),
		filepath.Join("commands", "hire.md"),
		filepath.Join("commands", "status.md"),
		filepath.Join("scripts", "session-reconcile.sh"),
		"bridge-version.json",
	} {
		if _, err := os.Stat(filepath.Join(out, rel)); err != nil {
			t.Errorf("expected %s: %v", rel, err)
		}
	}
}

func TestPluginEmit_WithMarketplaceWritesMarketplaceJSON(t *testing.T) {
	payload := repoPluginPayloadDir(t)
	root := t.TempDir()
	out := filepath.Join(root, "plugins", "peer")

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	code := runPlugin([]string{
		"emit", "--host", "claude", "--payload", payload, "--out", out,
		"--marketplace", root,
	}, stdout, stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, want %d; stderr: %s", code, exitOK, readFile(t, stderr.Name()))
	}
	data := readFile(t, filepath.Join(root, ".claude-plugin", "marketplace.json"))
	if !strings.Contains(data, `"source": "./plugins/peer"`) {
		t.Errorf("marketplace.json missing expected relative source, got: %s", data)
	}
}

func TestPluginEmit_MarketplaceRejectedForNonClaudeHost(t *testing.T) {
	payload := repoPluginPayloadDir(t)
	root := t.TempDir()
	out := filepath.Join(root, "plugins", "peer")

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	code := runPlugin([]string{
		"emit", "--host", "does-not-exist", "--payload", payload, "--out", out,
		"--marketplace", root,
	}, stdout, stderr)
	if code == exitOK {
		t.Fatal("expected a non-OK exit for an unknown host")
	}
}

func TestPluginEmit_MissingRequiredFlagsIsUsageError(t *testing.T) {
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	code := runPlugin([]string{"emit", "--host", "claude"}, stdout, stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want exitUsage %d; stderr: %s", code, exitUsage, readFile(t, stderr.Name()))
	}
}

func TestPluginEmit_UnknownSubcommandIsUsageError(t *testing.T) {
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	code := runPlugin([]string{"nope"}, stdout, stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want exitUsage %d", code, exitUsage)
	}
}
