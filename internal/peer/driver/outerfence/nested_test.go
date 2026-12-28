//go:build !windows

package outerfence

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNestedBlockedNamesOnlyASandboxThatStopsAnother(t *testing.T) {
	for name, tc := range map[string]struct {
		script  string
		blocked bool
	}{
		"both start":         {"exit 0", false},
		"only the outer one": {`case "$*" in *bwrap*) echo "No permissions to create a new namespace" >&2; exit 1;; esac`, true},
		"neither starts":     {"exit 1", false},
	} {
		bwrap := filepath.Join(t.TempDir(), "bwrap")
		if err := os.WriteFile(bwrap, []byte("#!/bin/sh\n"+tc.script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := NestedBlocked(bwrap, "Gemini"); (err != nil) != tc.blocked {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := NestedBlocked("", "Gemini"); err != nil {
		t.Errorf("no bubblewrap: %v", err)
	}
}

func TestTheBubblewrapCopyIsUsedOnlyWhileItIsCurrent(t *testing.T) {
	dir := t.TempDir()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	system, ours := filepath.Join(dir, "bwrap"), filepath.Join(dir, "ours")
	wasSystem, wasCopy := systemBwrap, bwrapCopy
	t.Cleanup(func() { systemBwrap, bwrapCopy = wasSystem, wasCopy })
	systemBwrap, bwrapCopy = system, ours
	t.Setenv("PATH", dir)
	check := func(what, want string, wantErr error) {
		t.Helper()
		if got, err := NestingBwrap(); got != want || !errors.Is(err, wantErr) {
			t.Errorf("%s: %q %v", what, got, err)
		}
	}
	check("not installed", "", exec.ErrNotFound)
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+text+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(system, "exit 0 # 1")
	check("no copy", system, nil)
	write(ours, "exit 0 # 1")
	check("a current copy", ours, nil)
	write(system, "exit 0 # 2")
	check("an older copy", "", ErrBwrapOutdated)
	if err := NestingProblem("Gemini"); !errors.Is(err, ErrBwrapOutdated) {
		t.Errorf("an older copy: %v", err)
	}
	onPath := t.TempDir()
	if err := os.Symlink(ours, filepath.Join(onPath, "bwrap")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", onPath)
	check("an older copy that PATH finds first", "", ErrBwrapOutdated)
	t.Setenv("PATH", dir)
	if os.Geteuid() != 0 {
		if err := os.Chmod(ours, 0); err != nil {
			t.Fatal(err)
		}
		check("another person's copy", system, nil)
		if err := os.Chmod(ours, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	systemBwrap = "/elsewhere"
	check("a bubblewrap of the person's own", system, nil)
}

func TestABubblewrapThatDoesNotStartIsNeverSkipped(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	system, ours := filepath.Join(dir, "bwrap"), filepath.Join(dir, "ours")
	wasSystem, wasCopy := systemBwrap, bwrapCopy
	t.Cleanup(func() { systemBwrap, bwrapCopy = wasSystem, wasCopy })
	t.Setenv("PATH", dir)
	for _, name := range []string{system, ours} {
		if err := os.WriteFile(name, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for what, copied := range map[string]string{"the copy": ours, "the system's": filepath.Join(dir, "none")} {
		systemBwrap, bwrapCopy = system, copied
		if path, err := NestingBwrap(); path != "" || err != ErrBwrapBlocked || !BwrapRefused(err) {
			t.Errorf("%s: %q %v", what, path, err)
		}
		if err := NestingProblem("Gemini"); err != ErrBwrapBlocked {
			t.Errorf("%s: %v", what, err)
		}
	}
	systemBwrap, bwrapCopy = system, filepath.Join(dir, "none")
	if err := os.WriteFile(system, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := NestingBwrap(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(system); err != nil {
		t.Fatal(err)
	}
	if _, err := NestingBwrap(); err != ErrBwrapBlocked {
		t.Errorf("one that went away during the job: %v", err)
	}
	locked, folder := t.TempDir(), t.TempDir()
	if err := errors.Join(os.WriteFile(filepath.Join(locked, "bwrap"), nil, 0o600), os.Mkdir(filepath.Join(folder, "bwrap"), 0o700)); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := errors.Join(os.Mkdir(filepath.Join(locked, "sub"), 0o700), os.Symlink(filepath.Join(locked, "sub"), link)); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]error{locked: ErrBwrapBlocked, link + "/..": ErrBwrapBlocked, folder: exec.ErrNotFound, t.TempDir(): exec.ErrNotFound, filepath.Join(locked, "bwrap"): exec.ErrNotFound, "/" + strings.Repeat("x", 5000): ErrBwrapBlocked} {
		t.Setenv("PATH", path)
		if _, err := NestingBwrap(); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", path, err, want)
		}
	}
	if err := os.WriteFile(system, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Dir(dir))
	t.Setenv("PATH", filepath.Base(dir))
	if _, err := NestingBwrap(); !errors.Is(err, exec.ErrDot) || !BwrapRefused(err) {
		t.Errorf("one in a relative folder: %v", err)
	}
	if BwrapRefused(exec.ErrNotFound) {
		t.Error("a missing bubblewrap is another problem")
	}
}
