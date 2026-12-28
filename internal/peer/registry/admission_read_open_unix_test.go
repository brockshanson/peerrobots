//go:build darwin || linux

package registry

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestAdmissionTokenReaderRefusesSymlinkAndRacedFIFO(t *testing.T) {
	root, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	if e = os.WriteFile(filepath.Join(root.Name(), "token"), []byte("123.456\n"), 0600); e != nil {
		t.Fatal(e)
	}
	b, e := readRootLockToken(root, "token")
	if e != nil || string(b) != "123.456\n" {
		t.Fatal("regular token positive control", string(b), e)
	}
	if e = os.Symlink("token", filepath.Join(root.Name(), "link")); e != nil {
		t.Fatal(e)
	}
	if _, e := readRootLockToken(root, "link"); e == nil {
		t.Fatal("token reader followed a replaced symlink")
	}

	ready := make(chan struct{})
	hookErr := make(chan error, 1)
	beforeRootTokenOpenHook = func() {
		if e := root.Remove("token"); e != nil {
			hookErr <- e
			close(ready)
			return
		}
		e := syscall.Mkfifo(filepath.Join(root.Name(), "token"), 0600)
		hookErr <- e
		close(ready)
	}
	defer func() { beforeRootTokenOpenHook = nil }()
	done := make(chan error, 1)
	go func() { _, e := readRootLockToken(root, "token"); done <- e }()
	<-ready
	if e := <-hookErr; e != nil {
		t.Fatal(e)
	}
	blocked := false
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("FIFO token was admitted")
		}
	case <-time.After(100 * time.Millisecond):
		blocked = true
		// O_RDWR|O_NONBLOCK always opens a FIFO without needing another participant.
		// It releases a mutant's blocked read-open, so failure is a named assertion,
		// never a test timeout or abandoned goroutine.
		writer, e := root.OpenFile("token", os.O_RDWR|syscall.O_NONBLOCK, 0)
		if e != nil {
			t.Fatal(e)
		}
		select {
		case e := <-done:
			if e == nil {
				writer.Close()
				t.Fatal("FIFO token was admitted")
			}
		case <-time.After(time.Second):
			writer.Close()
			t.Fatal("controlled writer failed to release token open")
		}
		writer.Close()
	}
	if blocked {
		t.Fatal("token open blocked on raced FIFO until a writer arrived")
	}
}
