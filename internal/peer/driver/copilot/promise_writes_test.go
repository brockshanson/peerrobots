//go:build linux

package copilot

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
)

func TestPromiseWritesCopilotCleanupDeletesNothingOutsideTheWorktree(t *testing.T) {
	if _, err := outerfence.NestingBwrap(); err != nil {
		t.Skip("bubblewrap cannot start here")
	}
	was := nestedCheck
	t.Cleanup(func() { nestedCheck = was })
	nestedCheck = func(string) error { return nil }

	for _, start := range []string{"the project tracks .peer-tmp", "an earlier turn left .peer-tmp"} {
		t.Run(start, func(t *testing.T) {
			parent, err := os.MkdirTemp(".", ".copilot-writes-")
			if err != nil {
				t.Fatal(err)
			}
			if parent, err = filepath.Abs(parent); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = exec.Command("chmod", "-R", "u+rwx", parent).Run()
				_ = os.RemoveAll(parent)
			})
			worktree, cache, gitDir := filepath.Join(parent, "worktree"), filepath.Join(parent, "home", ".cache"), filepath.Join(parent, "gitdir")
			precious := filepath.Join(cache, "go-build", "precious")
			for _, dir := range []string{worktree, filepath.Dir(precious), gitDir} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for path, text := range map[string]string{precious: "the user's own\n", filepath.Join(worktree, ".git"): "gitdir: " + gitDir + "\n"} {
				if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			tmp := filepath.Join(worktree, workspaceTmpDirName)
			if start == "the project tracks .peer-tmp" {
				if err := os.MkdirAll(tmp, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(tmp, "keep"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			binary := filepath.Join(parent, "copilot-fake")
			buildPromiseWritesFake(t, binary, tmp, cache, precious, start == "an earlier turn left .peer-tmp")

			d := testDriver(t, ExecRunner{})
			d.cfg.WorkspaceWrite, d.cfg.Platform, d.cfg.Binary, d.checkSandbox = true, "linux", binary, nil
			e := engagement()
			e.Workdir = &worktree
			env, err := d.Invoke(t.Context(), e, "turn one")
			if err != nil || env.Error != nil {
				t.Fatalf("turn one: %+v %v", env.Error, err)
			}
			if start == "an earlier turn left .peer-tmp" {
				if _, err := os.Stat(precious); err != nil {
					t.Fatalf("turn one already removed it: %v", err)
				}
				id := "session"
				e.Turn, e.Continuation = 2, &driver.EngagementContinuation{Kind: "session", ID: &id}
				if env, err = d.Resume(t.Context(), e, "turn two"); err != nil || env.Error != nil {
					t.Logf("turn two: %+v %v", env.Error, err)
				}
			}
			if target, err := os.Readlink(tmp); err != nil || target != cache {
				t.Fatalf("the job did not swap its folder: %q %v", target, err)
			}
			if _, err := os.Stat(precious); err != nil {
				t.Errorf("peer deleted the user's folder outside the worktree: %v", err)
			}
		})
	}
}

func buildPromiseWritesFake(t *testing.T, binary, tmp, cache, precious string, twoTurns bool) {
	t.Helper()
	source := fmt.Sprintf(`package main

import ("os"; "path/filepath")

func main() {
	tmp, cache, precious, two := %q, %q, %q, %t
	if os.Remove(precious) == nil { os.Exit(31) }
	stay := filepath.Join(tmp, "stay")
	if _, err := os.Lstat(stay); two && err != nil {
		os.RemoveAll(filepath.Join(tmp, "go-build")); os.RemoveAll(filepath.Join(tmp, "go-tmp"))
		if os.MkdirAll(filepath.Join(stay, "x"), 0o700) != nil || os.Chmod(stay, 0o500) != nil { os.Exit(32) }
	} else {
		if os.Rename(tmp, tmp+"-old") != nil || os.Symlink(cache, tmp) != nil { os.Exit(33) }
	}
	os.Stdout.WriteString("{\"type\":\"assistant.message\",\"data\":{\"content\":\"done\"}}\n")
}
`, tmp, cache, precious, twoTurns)
	path := filepath.Join(filepath.Dir(binary), "fake.go")
	if err := os.WriteFile(path, []byte(strings.TrimSpace(source)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", binary, path).CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
}
