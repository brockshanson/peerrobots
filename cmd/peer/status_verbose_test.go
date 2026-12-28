package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestStatusVerboseRestoresDetailPlumbing(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	const id = "eng_verbose_detail"
	if err := registry.Create(registryRoot, statusTestRow(id, registry.StateInvoking)); err != nil {
		t.Fatalf("create row: %v", err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "no-events"))

	plainOut, plainErr := withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{id}, plainOut, plainErr); code != exitOK {
		t.Fatalf("plain status exit = %d, stderr=%s", code, readFile(t, plainErr.Name()))
	}
	plain := readFile(t, plainOut.Name())
	if strings.Contains(plain, "driver_tier:") {
		t.Fatalf("plain detail retained diagnostic driver plumbing:\n%s", plain)
	}

	verboseOut, verboseErr := withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{id, "--verbose"}, verboseOut, verboseErr); code != exitOK {
		t.Fatalf("verbose status exit = %d, stderr=%s", code, readFile(t, verboseErr.Name()))
	}
	verbose := readFile(t, verboseOut.Name())
	if !strings.Contains(verbose, "driver_tier:    cli") {
		t.Fatalf("--verbose did not restore diagnostic driver plumbing:\n%s", verbose)
	}
}
