package seatfile

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestAdminDirSeesThroughWindowsSpellings(t *testing.T) {
	top := t.TempDir()
	job, repo := filepath.Join(top, "the job folder"), filepath.Join(top, "the main repo")
	inside, outside := filepath.Join(job, "fake", "worktrees", "x"), filepath.Join(repo, ".git", "worktrees", "x")
	for _, dir := range []string{inside, outside} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "gitdir"), []byte(filepath.Join(job, ".git")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	junction := func(to, name string) string {
		at := filepath.Join(top, name)
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", at, to).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v\n%s", err, out)
		}
		return at
	}
	short := func(path string) string {
		long, err := windows.UTF16PtrFromString(path)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]uint16, 1024)
		if _, err := windows.GetShortPathName(long, &buf[0], uint32(len(buf))); err != nil {
			t.Fatal(err)
		}
		return windows.UTF16ToString(buf)
	}
	spellings := func(root, junction string) map[string]string {
		return map[string]string{
			"plain": root, "capitals": strings.ToUpper(root), "short name": short(root), "junction": junction,
			"long prefix": `\\?\` + root, "device prefix": `\\.\` + root, "slashes": filepath.ToSlash(root),
			"network share": `\\localhost\` + strings.Replace(root, ":", "$", 1), "trailing dot": root + ".",
		}
	}
	try := func(pointer string) string {
		if err := os.WriteFile(filepath.Join(job, ".git"), []byte("gitdir: "+pointer+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return readAdminDir(job)
	}
	for name, root := range spellings(job, junction(job, "a")) {
		if got := try(root + `\fake\worktrees\x`); got != "" {
			t.Errorf("%s: accepted %q, which the seat wrote itself", name, got)
		}
	}
	for name, root := range spellings(repo, junction(repo, "b")) {
		if name == "network share" || name == "trailing dot" || name == "device prefix" {
			continue
		}
		if got := try(root + `\.git\worktrees\x`); got == "" {
			t.Errorf("%s: refused the real repository", name)
		}
	}
	KnowGit(job, filepath.ToSlash(short(outside)))
	want, err := RealPath(outside)
	if err != nil {
		t.Fatal(err)
	}
	try(outside)
	for name, root := range spellings(job, filepath.Join(top, "a")) {
		if name == "network share" || name == "trailing dot" || name == "device prefix" {
			continue
		}
		if got := AdminDir(root); got != want || !StillPointsHome(root) {
			t.Errorf("%s: AdminDir = %q, want the recorded %q; still points home = %t", name, got, want, StillPointsHome(root))
		}
	}
}
