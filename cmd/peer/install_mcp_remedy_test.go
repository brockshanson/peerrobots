package main

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

var looksLikeInternalReference = regexp.MustCompile(`(?:PeerRobots|peerrobots)-[a-z0-9]{2,6}\b|/(?:Users|home)/[^/\s]+`)

func TestInstallMCPPortableNoConfig(t *testing.T) {
	previousExecutable := installMCPExecutable
	installMCPExecutable = func() (string, error) { return "/opt/peer/bin/peer", nil }
	t.Cleanup(func() { installMCPExecutable = previousExecutable })

	root := t.TempDir()
	config := filepath.Join(root, "private", "servers.json")
	t.Setenv("PEER_MCP_DOTFILES_CONFIG", config)
	for _, dry := range []bool{false, true} {
		out, errout := withFakeStdio(t, t.TempDir(), "")
		args := []string{}
		want := exitRefused
		if dry {
			args = []string{"--dry-run"}
			want = exitOK
		}
		if code := runInstallMCP(args, out, errout); code != want {
			t.Fatalf("exit=%d want=%d", code, want)
		}
		text := readFile(t, errout.Name())
		for _, expected := range []string{"peer-setup detect", "peer-setup plan --preset claude", "Nothing was changed."} {
			if !strings.Contains(text, expected) {
				t.Fatalf("missing remedy %q: %s", expected, text)
			}
		}
		for _, private := range []string{root, "mcpinstall"} {
			if strings.Contains(text, private) {
				t.Fatalf("private detail leaked: %s", text)
			}
		}
		if m := looksLikeInternalReference.FindString(text); m != "" {
			t.Fatalf("internal reference or home path leaked (%q): %s", m, text)
		}
		if body := readFile(t, out.Name()); body != "" {
			t.Fatalf("instruction claimed output: %s", body)
		}
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("created config state: %v %v", entries, err)
	}
}
func TestInstallMCPExistingConfig(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "servers.json")
	t.Setenv("PEER_MCP_DOTFILES_CONFIG", config)
	initial := []byte(`{
 "global": {"fixture": {"command":"fixture"}},
 "project": {
  "fixture": {"command":"fixture"}
 }
}`)
	os.WriteFile(config, initial, 0600)
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := runInstallMCP([]string{"--dry-run", "--runtime", "json"}, out, errout); code != exitOK {
		t.Fatalf("dry-run=%d %s", code, readFile(t, errout.Name()))
	}
	after, _ := os.ReadFile(config)
	if string(after) != string(initial) {
		t.Fatal("dry-run wrote config")
	}
	for _, dry := range []bool{false, true} {
		args := []string{}
		want := exitRefused
		if dry {
			args = []string{"--dry-run"}
			want = exitOK
		}
		if code := runInstallMCP(args, out, errout); code != want {
			t.Fatalf("manual config exit=%d want=%d", code, want)
		}
		after, _ := os.ReadFile(config)
		if string(after) != string(initial) {
			t.Fatal("public install mutated private config")
		}
	}
}

func TestInstallMCPUsesHomebrewOptPathNotVersionedKeg(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Homebrew does not run on native Windows")
	}
	root := t.TempDir()
	kegBin := filepath.Join(root, "Cellar", "peer", "1.0.0", "bin")
	if err := os.MkdirAll(kegBin, 0o755); err != nil {
		t.Fatal(err)
	}
	kegPeer := filepath.Join(kegBin, "peer")
	if err := os.WriteFile(kegPeer, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "opt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "Cellar", "peer", "1.0.0"), filepath.Join(root, "opt", "peer")); err != nil {
		t.Fatal(err)
	}
	optPeer := filepath.Join(root, "opt", "peer", "bin", "peer")

	previousExecutable := installMCPExecutable
	installMCPExecutable = func() (string, error) { return kegPeer, nil }
	t.Cleanup(func() { installMCPExecutable = previousExecutable })
	t.Setenv("PEER_MCP_DOTFILES_CONFIG", filepath.Join(t.TempDir(), "servers.json"))

	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := runInstallMCP([]string{"--dry-run"}, out, errout); code != exitOK {
		t.Fatalf("exit=%d want=%d", code, exitOK)
	}
	text := readFile(t, errout.Name())
	if !strings.Contains(text, optPeer) {
		t.Fatalf("snippet missing opt path %q: %s", optPeer, text)
	}
	if strings.Contains(text, kegPeer) {
		t.Fatalf("snippet leaked versioned keg path %q: %s", kegPeer, text)
	}
}

func TestInstallMCPUnknownRuntimeExitsUsage(t *testing.T) {
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := runInstallMCP([]string{"--dry-run", "--runtime", "bogus"}, out, errout); code != exitUsage {
		t.Fatalf("exit=%d want %d", code, exitUsage)
	}
	if text := readFile(t, errout.Name()); !strings.Contains(text, "unknown runtime \"bogus\"") || !strings.Contains(text, "codex") {
		t.Fatalf("refusal does not name the choices: %s", text)
	}
}
