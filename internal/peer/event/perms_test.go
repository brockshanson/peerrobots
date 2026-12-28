package event

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAppendWritesPrivateStream(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	root := filepath.Join(t.TempDir(), "state")
	t.Setenv("PEERROBOTS_DIR", root)
	w, err := NewWriter("", "sess", "run")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Append("eng-1", EngagementStarted, "agent", "role", map[string]interface{}{}); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{
		root:                 0o700,
		filepath.Dir(w.path): 0o700,
		w.path:               0o600,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode = %o, want %o", path, got, want)
		}
	}
}

func TestAppendTightensExistingStream(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	logDir := t.TempDir()
	path := filepath.Join(logDir, StreamFile)
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := NewWriter(logDir, "sess", "run")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Append("eng-1", EngagementStarted, "agent", "role", map[string]interface{}{}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("pre-existing 644 stream left at %o, want 600", got)
	}
}
