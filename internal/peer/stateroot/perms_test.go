package stateroot

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func permOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestEnsureCreatesPrivateRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	root := filepath.Join(t.TempDir(), "state")
	t.Setenv("PEERROBOTS_DIR", root)
	if err := MkdirAll(filepath.Join(root, "events"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := permOf(t, root); got != 0o700 {
		t.Fatalf("state root mode = %o, want 700", got)
	}
	if got := permOf(t, filepath.Join(root, ".gitignore")); got != 0o600 {
		t.Fatalf("ignore mode = %o, want 600", got)
	}
}

func TestEnsureTightensExistingRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	root := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEERROBOTS_DIR", root)
	if err := Ensure(); err != nil {
		t.Fatal(err)
	}
	if got := permOf(t, root); got != 0o700 {
		t.Fatalf("pre-existing 755 state root left at %o, want 700", got)
	}
}
