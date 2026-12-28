package gemini

import (
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"os"
	"path/filepath"
	"testing"
)

func TestSetupAgyPathAndExplicitOverride(t *testing.T) {
	root := t.TempDir()
	saved := filepath.Join(root, "saved-agy")
	explicit := filepath.Join(root, "explicit-agy")
	for _, p := range []string{saved, explicit} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	override := ""
	get := func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return root
		}
		if k == "PEER_AGY_BIN" {
			return override
		}
		return ""
	}
	path, _ := seatpaths.ConfigPath(get, nil)
	if err := seatpaths.Write(path, map[string]string{"agy": saved}); err != nil {
		t.Fatal(err)
	}
	lookup := func(string) (string, error) {
		t.Fatal("PATH consulted before saved executable")
		return "", os.ErrNotExist
	}
	b, err := resolveAgyWith(get, lookup)
	resolved, _ := filepath.EvalSymlinks(saved)
	if err != nil || b.Path != resolved || b.Source != agySourceSetup || b.sourceClause() != "agy from setup-recorded executable" {
		t.Fatalf("saved agy executable not bound: %+v %v", b, err)
	}
	override = explicit
	b, err = resolveAgyWith(get, lookup)
	resolved, _ = filepath.EvalSymlinks(explicit)
	if err != nil || b.Path != resolved || b.Source != agySourceEnv {
		t.Fatalf("PEER_AGY_BIN did not override saved path: %+v %v", b, err)
	}
	override = "invalid-relative"
	if _, err := resolveAgyWith(get, lookup); err == nil {
		t.Fatal("invalid explicit override fell back to saved executable")
	}
}
