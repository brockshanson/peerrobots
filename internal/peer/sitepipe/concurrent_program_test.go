package sitepipe

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func testHelperFolder(path string) error { return os.MkdirAll(path, 0o700) }

func TestConcurrentSiteHelper(t *testing.T) {
	want := bytes.Repeat([]byte("helper"), 64<<10)
	proctest.Run(t, 3, nil, func(p *proctest.Process) {
		for round := range 20 {
			root := filepath.Join(p.Dir, fmt.Sprint(round))
			p.Barrier()
			start := make(chan struct{})
			done := make(chan error, 4)
			for range cap(done) {
				go func() {
					<-start
					path, err := placeProgram(root, want, testHelperFolder)
					if err == nil {
						var got []byte
						got, err = fsutil.ReadFile(path)
						if err == nil && !bytes.Equal(want, got) {
							err = fmt.Errorf("helper has %d of %d bytes", len(got), len(want))
						}
					}
					done <- err
				}()
			}
			close(start)
			for range cap(done) {
				if err := <-done; err != nil {
					t.Errorf("round %d: %v", round, err)
				}
			}
			p.Barrier()
			files, err := filepath.Glob(filepath.Join(root, "*", "*"))
			if err != nil || len(files) != 1 || filepath.Base(files[0]) != programName {
				t.Fatalf("helper directory contents: %v, %v", files, err)
			}
			p.Barrier()
			if p.Index == 0 {
				if err := os.RemoveAll(root); err != nil {
					t.Fatal(err)
				}
			}
		}
	}, nil)
}

func TestConcurrentHelperRefreshAndSweep(t *testing.T) {
	want := bytes.Repeat([]byte("reused"), 128<<10)
	proctest.Run(t, 2, nil, func(p *proctest.Process) {
		for round := range 24 {
			root := filepath.Join(p.Dir, fmt.Sprint(round))
			if p.Index == 0 {
				path, err := placeProgram(root, want, testHelperFolder)
				if err != nil {
					t.Fatal(err)
				}
				then := time.Now().Add(-keepOld - time.Hour)
				if err := os.Chtimes(filepath.Dir(path), then, then); err != nil {
					t.Fatal(err)
				}
			}
			p.Barrier()
			data := want
			if p.Index == 1 {
				data = bytes.Repeat([]byte("new"), 256<<10)
			}
			path, err := placeProgram(root, data, testHelperFolder)
			if err != nil {
				t.Fatal(err)
			}
			p.Barrier()
			if got, err := fsutil.ReadFile(path); err != nil || !bytes.Equal(got, data) {
				t.Fatalf("round %d: refreshed helper has %d bytes: %v", round, len(got), err)
			}
			p.Barrier()
			if p.Index == 0 {
				if err := os.RemoveAll(root); err != nil {
					t.Fatal(err)
				}
			}
		}
	}, nil)
}
