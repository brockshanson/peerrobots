//go:build darwin || linux

package outerfence

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestTheQuickCheckSkipsWhatPeerCannotRead(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	if err := os.WriteFile(at("plain"), []byte("A=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at("locked"), []byte("A=1"), 0); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(at("pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	pipe, err := os.OpenFile(at("pipe"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pipe.Close() }()
	if err := os.Symlink(at("plain"), at("link")); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int{"plain": 1, ".": 1, "pipe": 0, "link": 0, "gone": 0, "locked": 0} {
		if name == "locked" && os.Getuid() == 0 {
			continue
		}
		if got := len(HiddenStep(at(name))); got != want {
			t.Errorf("%s: %d steps, want %d", name, got, want)
		}
	}
}
