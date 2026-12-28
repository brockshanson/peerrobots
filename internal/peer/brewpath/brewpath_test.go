package brewpath

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func keg(t *testing.T, root, version, link string) string {
	t.Helper()
	bin := filepath.Join(root, "Cellar", "peer", version, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(bin, "peer")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if link != "" {
		if err := os.MkdirAll(filepath.Join(root, "opt"), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(root, "opt", "peer"))
		if err := os.Symlink(filepath.Join("..", "Cellar", "peer", link), filepath.Join(root, "opt", "peer")); err != nil {
			t.Fatal(err)
		}
	}
	return exe
}

func TestStable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Homebrew does not run on native Windows")
	}
	root := t.TempDir()
	exe := keg(t, root, "1.0.0", "1.0.0")
	if got, want := Stable(exe), filepath.Join(root, "opt", "peer", "bin", "peer"); got != want {
		t.Fatalf("linked keg: got %q, want %q", got, want)
	}

	other := keg(t, root, "1.0.1", "1.0.1")
	if got := Stable(exe); got != exe {
		t.Fatalf("opt points elsewhere: got %q, want unchanged %q", got, exe)
	}
	if got, want := Stable(other), filepath.Join(root, "opt", "peer", "bin", "peer"); got != want {
		t.Fatalf("current keg: got %q, want %q", got, want)
	}

	unlinked := keg(t, t.TempDir(), "1.0.0", "")
	for _, p := range []string{
		unlinked,
		"relative/Cellar/peer/1.0.0/bin/peer",
		filepath.Join(root, "Cellar", "peer"),
		filepath.Join(root, "Cellar", "peer", "1"),
		filepath.Join(t.TempDir(), "bin", "peer"),
	} {
		if got := Stable(p); got != p {
			t.Errorf("Stable(%q) = %q, want unchanged", p, got)
		}
	}
}

func TestStableResolvesLinuxBinSymlinkBackToOptPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Homebrew does not run on native Windows")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	keg(t, root, "1.0.0", "1.0.0")
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "Cellar", "peer", "1.0.0", "bin", "peer"), filepath.Join(root, "bin", "peer")); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(root, "bin", "peer"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := Stable(resolved), filepath.Join(root, "opt", "peer", "bin", "peer"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
