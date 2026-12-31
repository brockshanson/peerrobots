package gemini

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

func TestGeminiKeepsItsFolderOutOfMacOSTemporaryFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("macOS paths are not whole paths on Windows")
	}
	home := filepath.FromSlash("/Users/a")
	env := func(name, value string) func(string) string {
		return func(k string) string { return map[string]string{"HOME": home, name: value}[k] }
	}
	inTemp, other := filepath.FromSlash("/private/tmp/p/.peerrobots/worktrees"), filepath.FromSlash("/private/tmp/q/.peerrobots/worktrees")
	moved := outsideTemp("darwin", inTemp, env("", ""))
	if filepath.Dir(filepath.Dir(moved)) != filepath.Join(home, ".peerrobots", "temporary") || filepath.Base(moved) != "worktrees" {
		t.Errorf("moved to %q", moved)
	}
	if outsideTemp("darwin", inTemp, env("", "")) != moved || outsideTemp("darwin", other, env("", "")) == moved {
		t.Error("each project must keep its own folder")
	}
	worker := func(k string) string {
		return map[string]string{"HOME": home, "PEERROBOTS_DIR": filepath.Dir(inTemp), stateroot.WorkerDir: filepath.Dir(inTemp)}[k]
	}
	if got := outsideTemp("darwin", inTemp, worker); got != moved {
		t.Errorf("a background job works in %q, want %q", got, moved)
	}
	for name, tc := range map[string]struct {
		goos, root string
		getenv     func(string) string
	}{
		"Linux":                       {"linux", inTemp, env("", "")},
		"a project elsewhere":         {"darwin", filepath.Join(home, "p", ".peerrobots", "worktrees"), env("", "")},
		"the user named a folder":     {"darwin", inTemp, env("PEERROBOTS_DIR", "/private/tmp/p/.peerrobots")},
		"the home folder is there":    {"darwin", inTemp, env("HOME", filepath.FromSlash("/private/tmp/home"))},
		"the home folder has no name": {"darwin", inTemp, func(string) string { return "" }},
	} {
		if got := outsideTemp(tc.goos, tc.root, tc.getenv); got != tc.root {
			t.Errorf("%s: moved to %q", name, got)
		}
	}
}

func TestGeminiHasOneFolderForBothNamesOfAProject(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("macOS paths are not whole paths on Windows")
	}
	base := t.TempDir()
	stubUserTempDirs(t, base)
	real, link := filepath.Join(base, "real"), filepath.Join(base, "link")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string { return map[string]string{"HOME": "/Users/a"}[k] }
	one, two := outsideTemp("darwin", filepath.Join(real, "new", "worktrees"), getenv), outsideTemp("darwin", filepath.Join(link, "new", "worktrees"), getenv)
	if one != two || filepath.Dir(filepath.Dir(one)) != "/Users/a/.peerrobots/temporary" {
		t.Errorf("%q and %q", one, two)
	}
}
