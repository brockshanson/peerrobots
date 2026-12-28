package seatpaths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSavedExecutableAndStaleFallback(t *testing.T) {
	root := t.TempDir()
	getenv := func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return root
		}
		return ""
	}
	exe := filepath.Join(root, "offline-codex")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	path, err := ConfigPath(getenv, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(path, map[string]string{"codex": exe, "agy": "relative"}); err != nil {
		t.Fatal(err)
	}
	if got := Command("codex", getenv); got != exe {
		t.Fatalf("saved executable not used: %q", got)
	}
	if got := Command("agy", getenv); got != "agy" {
		t.Fatalf("relative path escaped validation: %q", got)
	}
	os.Remove(exe)
	if got := Command("codex", getenv); got != "codex" {
		t.Fatalf("stale saved executable suppressed PATH fallback: %q", got)
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := Command("codex", getenv); got != "codex" {
		t.Fatalf("corrupt saved paths suppressed PATH fallback: %q", got)
	}
}
