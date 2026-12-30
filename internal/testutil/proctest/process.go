package proctest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

type Process struct {
	Dir          string
	Index        int
	count, round int
	t            *testing.T
}

// Barrier keeps a fast worker from finishing a round before its competitors start.
func (p *Process) Barrier() {
	p.t.Helper()
	p.round++
	dir := filepath.Join(filepath.Dir(p.Dir), "round-"+strconv.Itoa(p.round))
	if err := os.MkdirAll(filepath.Join(dir, strconv.Itoa(p.Index)), 0o700); err != nil {
		p.t.Fatal(err)
	}
	for deadline := time.Now().Add(40 * time.Second); ; time.Sleep(time.Millisecond) {
		ready, err := os.ReadDir(dir)
		if err != nil {
			p.t.Fatal(err)
		}
		if len(ready) == p.count {
			return
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("round %d: only %d of %d processes arrived", p.round, len(ready), p.count)
		}
	}
}

// Run re-executes just this test. Only the parent prepares and inspects the shared files.
func Run(t *testing.T, count int, prepare func(string), work func(*Process), check func(string)) {
	t.Helper()
	const root = "PEERROBOTS_PROCESS_TEST_DIR"
	if dir := os.Getenv(root); dir != "" {
		id, err := strconv.Atoi(os.Getenv("PEERROBOTS_PROCESS_TEST_ID"))
		if err != nil {
			t.Fatal(err)
		}
		p := Process{Dir: dir, Index: id, count: count, t: t}
		p.Barrier()
		work(&p)
		return
	}
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if prepare != nil {
		prepare(dir)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	run := "^" + strings.ReplaceAll(regexp.QuoteMeta(t.Name()), "/", "$/^") + "$"
	done := make(chan error, count)
	for i := range count {
		go func() {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run="+run)
			scratch := filepath.Dir(dir)
			cmd.Env = append(os.Environ(), root+"="+dir, "PEERROBOTS_PROCESS_TEST_ID="+strconv.Itoa(i),
				"PEERROBOTS_DIR="+filepath.Join(scratch, "default"), "TMPDIR="+scratch, "TEMP="+scratch, "TMP="+scratch)
			out, err := cmd.CombinedOutput()
			if err == nil && strings.Contains(string(out), "no tests to run") {
				err = fmt.Errorf("did not select %s", t.Name())
			}
			if err != nil {
				err = fmt.Errorf("process %d: %w\n%s", i, err, out)
			}
			done <- err
		}()
	}
	for range count {
		if err := <-done; err != nil {
			cancel()
			t.Error(err)
		}
	}
	if !t.Failed() && check != nil {
		check(dir)
	}
}
