package stateroot

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNoRepoFallbackDurableConfig(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config")
	getenv := func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return config
		}
		return ""
	}
	user := func() (string, error) { return filepath.Join(dir, "system-config"), nil }
	if got := noRepoFallback(string(filepath.Separator), getenv, user); got != filepath.Join(config, "peerrobots", "state") {
		t.Fatalf("root launch state lost durable config: %q", got)
	}
	if got := noRepoFallback(dir, getenv, user); got != "" {
		t.Fatalf("writable cwd unexpectedly relocated: %q", got)
	}
	if got := noRepoFallback(filepath.Join(dir, "absent"), func(string) string { return "" }, user); got != filepath.Join(dir, "system-config", "peerrobots", "state") {
		t.Fatalf("unwritable cwd lost OS config fallback: %q", got)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != "" {
			t.Fatalf("writability probe left artifact: %s", e.Name())
		}
	}
}

func TestResolverFallbackUsesInjectedProfile(t *testing.T) {
	root := t.TempDir()
	get := func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return root
		}
		return ""
	}
	r := Resolver{Getenv: get, Getwd: func() (string, error) { return string(filepath.Separator), nil }, Git: func(string) (string, error) { return "", os.ErrNotExist }}
	if got := r.Resolve(); got != filepath.Join(root, "peerrobots", "state") {
		t.Fatalf("resolver ignored injected config root: %q", got)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatal("read-only root resolution mutated user config")
	}
}
