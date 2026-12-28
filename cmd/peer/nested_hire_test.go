//go:build darwin || linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
)

func TestAHireStartedInsideAHireStaysInItsSandbox(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, bin, home := filepath.Join(root, "repo"), filepath.Join(root, "bin"), filepath.Join(root, "home")
	lane := filepath.Join(repo, ".peerrobots", "worktrees", "eng_x")
	outside, inside := filepath.Join(home, "written"), filepath.Join(lane, "ran")
	for _, dir := range []string{repo, bin, home} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("go", "build", "-tags", "standins", "-o", filepath.Join(bin, "peer"), ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\necho x >> '"+inside+"'\necho x >> '"+outside+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "base"}, {"worktree", "add", "-q", "--detach", lane}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	laneTmp := filepath.Join(lane, "tmp")
	if err := os.Mkdir(laneTmp, 0o755); err != nil {
		t.Fatal(err)
	}
	nested := func(verb, name string, args ...string) string {
		cmd := exec.Command(name, append(append([]string(nil), args...), verb, "codex", "x")...)
		cmd.Dir = lane
		cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + laneTmp, "PEERROBOTS_DIR=" + filepath.Join(lane, "state"), "PEER_HIRE_NO_BEAD=1"}
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	peer := filepath.Join(bin, "peer")
	var name string
	var args []string
	if runtime.GOOS == "darwin" {
		profile, err := outerfence.MaterializeDarwinProfile(bin)
		if err != nil {
			t.Fatal(err)
		}
		name, args = "/usr/bin/sandbox-exec", outerfence.DarwinWrapperArgv(profile, lane, laneTmp, laneTmp, peer)
	} else {
		name, args = "bwrap", outerfence.LinuxWriteFenceArgv([]string{lane}, outerfence.LaneGitFile(lane), nil, peer)
	}
	probe := append(append([]string(nil), args[:len(args)-1]...), "/usr/bin/true")
	if out, err := exec.Command(name, probe...).CombinedOutput(); err != nil {
		t.Skipf("no sandbox here: %v %s", err, out)
	}
	before := treeUnder(t, root, lane)
	out := nested("hire", name, args...) + nested("ask", name, args...)
	if _, err := os.Stat(inside); err != nil {
		t.Fatalf("no nested seat started, so this proves nothing: %v\n%s", err, out)
	}
	if after := treeUnder(t, root, lane); after != before {
		t.Fatalf("a nested hire changed files outside the outer hire's folder:\n%s\nwas\n%s\n%s", after, before, out)
	}
	if out := nested("hire", peer); treeUnder(t, root, lane) == before {
		t.Fatalf("the same hire without the sandbox also wrote nothing outside, so the check can't fail:\n%s", out)
	}
}

func treeUnder(t *testing.T, root, except string) (tree string) {
	t.Helper()
	if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == except {
			return filepath.SkipDir
		}
		info, err := entry.Info()
		if err == nil {
			tree += path + " " + info.ModTime().String() + "\n"
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return tree
}
