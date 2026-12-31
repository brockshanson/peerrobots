//go:build linux

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPromisePeersRecordsStayInTheProject(t *testing.T) {
	programs := matrixReady(t)
	w := newMatrixWorld(t, programs, "open")
	peer := func(args ...string) (string, error) {
		cmd := exec.Command(filepath.Join(programs, "bin", "peer"), args...)
		cmd.Dir = w.project
		cmd.Env = slices.DeleteFunc(w.env(w.path), func(v string) bool { return strings.HasPrefix(v, "PEERROBOTS_DIR=") })
		var diag bytes.Buffer
		cmd.Stderr = &diag
		err := cmd.Run()
		return diag.String(), err
	}
	ask := []string{"ask", "codex", "say hello"}
	if diag, err := peer(ask...); err != nil {
		t.Fatalf("an ordinary ask: %v\n%s", err, diag)
	}
	project, err := filepath.EvalSymlinks(w.project)
	if err != nil {
		t.Fatal(err)
	}
	records := filepath.Join(project, ".peerrobots")
	for _, name := range []string{".", "registry", "blobs", "envelopes", "events", "events/events.jsonl"} {
		t.Run(name, func(t *testing.T) {
			at, kept, outside := filepath.Join(records, name), filepath.Join(w.root, "kept"), t.TempDir()
			target := outside
			if filepath.Ext(name) != "" {
				target = filepath.Join(outside, "new")
			}
			if err := os.Rename(at, kept); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, at); err != nil {
				t.Fatal(err)
			}
			diag, err := peer(ask...)
			if err == nil || strings.Count(diag, "doesn't write its records through a link, and "+at+" is one") != 1 {
				t.Errorf("%v\n%s", err, diag)
			}
			if left, err := os.ReadDir(outside); err != nil || len(left) != 0 {
				t.Errorf("outside holds %v, %v", left, err)
			}
			if err := os.Remove(at); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(kept, at); err != nil {
				t.Fatal(err)
			}
			if diag, err := peer(ask...); err != nil {
				t.Errorf("after the link is gone: %v\n%s", err, diag)
			}
		})
	}
}
