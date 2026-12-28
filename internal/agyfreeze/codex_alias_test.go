package agyfreeze

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestOnlyTheLinkOfOpenAIsInstallerIsLeftOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenAI's shell installer runs on macOS and Linux")
	}
	outside := filepath.Join(t.TempDir(), "bin")
	for name, tc := range map[string]struct {
		link, target string
		ok           bool
	}{
		"the installer's":      {"codex", "bin/codex", true},
		"out of the package":   {"codex", "../bin/codex", false},
		"an absolute path":     {"codex", filepath.Join(outside, "codex"), false},
		"another file":         {"codex", "codex-package.json", false},
		"a roundabout path":    {"codex", "bin/../bin/codex", false},
		"another name":         {"codex2", "bin/codex", false},
		"deeper in the folder": {"codex-resources/codex", "bin/codex", false},
	} {
		src := filepath.Join(t.TempDir(), "0.180.0")
		for _, file := range []string{"bin/codex", "codex-package.json", "codex-resources/a"} {
			writeTreeFixtureFile(t, filepath.Join(src, file))
		}
		requireAgyfreezeSymlink(t, tc.target, filepath.Join(src, tc.link))
		pin, err := StageTreeAndFreeze(src, "agyfreeze-tree-*")
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v, want accepted=%v", name, err, tc.ok)
		}
		if err != nil {
			continue
		}
		if _, err := os.Lstat(filepath.Join(pin.Root, tc.link)); !os.IsNotExist(err) {
			t.Errorf("%s: the link is in the copy (%v)", name, err)
		}
		if err := TeardownTree(pin); err != nil {
			t.Error(err)
		}
	}
	src := filepath.Join(t.TempDir(), "0.180.0")
	writeTreeFixtureFile(t, filepath.Join(outside, "codex"))
	writeTreeFixtureFile(t, filepath.Join(src, "a"))
	requireAgyfreezeSymlink(t, outside, filepath.Join(src, "bin"))
	requireAgyfreezeSymlink(t, "bin/codex", filepath.Join(src, "codex"))
	if _, err := StageTreeAndFreeze(src, "agyfreeze-tree-*"); err == nil {
		t.Error("a package whose bin folder is a link was copied")
	}
}

func writeTreeFixtureFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(path), 0o700); err != nil {
		t.Fatal(err)
	}
}
