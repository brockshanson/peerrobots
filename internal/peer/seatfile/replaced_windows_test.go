package seatfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
)

func TestReadSurvivesAnotherPeerReplacingTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "record")
	if err := fsutil.WriteFile(path, []byte("text"), 0o600); err != nil {
		t.Fatal(err)
	}
	stop, stopped := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				stopped <- nil
				return
			default:
				if err := fsutil.WriteFile(path, []byte("text"), 0o600); err != nil {
					stopped <- err
					return
				}
			}
		}
	}()
	failed := 0
	var last error
	for range 5000 {
		if got, err := Read(dir, "record"); err != nil || string(got) != "text" {
			failed, last = failed+1, err
		}
	}
	close(stop)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if failed > 0 {
		t.Errorf("%d of 5000 reads failed: %v", failed, last)
	}
	if _, err := Read(dir, "missing"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
}
