package copilot

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/seatstore"
)

func TestStoredCopilotRunsItsOwnPackageAndNode(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	config, data := filepath.Join(root, "config"), filepath.Join(root, "data")
	getenv := func(k string) string {
		return map[string]string{"XDG_CONFIG_HOME": config, "XDG_DATA_HOME": data}[k]
	}
	pkg := filepath.Join(root, "pkg")
	node := filepath.Join(root, nativeFixtureExecutable("node"))
	for path, body := range map[string][]byte{
		filepath.Join(pkg, "index.js"): []byte("#!/usr/bin/env node\n"),
		filepath.Join(pkg, "lib.js"):   []byte("lib"),
		node:                           nativeFixtureBytes("stored node"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s, err := seatstore.Open(getenv)
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.Stage("copilot", seatstore.Source{Dir: pkg, Command: "index.js", Node: node})
	if err != nil {
		t.Fatal(err)
	}
	e, err := st.Keep(copilotVersionMeasured)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: e.Dir()}) })

	t.Setenv("PATH", t.TempDir())
	runner := &fakeRunner{stdout: fixture(t, "resume-turn1-1.0.121.jsonl")}
	d := testDriver(t, runner)
	base := d.cfg.Environ()
	d.cfg.Binary = ""
	d.cfg.Environ = func() []string {
		return append(base, "XDG_CONFIG_HOME="+config, "XDG_DATA_HOME="+data)
	}
	turn := engagement()
	first, err := d.Invoke(context.Background(), turn, "first")
	if err != nil {
		t.Fatal(err)
	}
	if first.Error != nil {
		t.Fatalf("a stored Copilot was refused: %+v", *first.Error)
	}
	if runtime.GOOS != "windows" && runner.args[0] != e.CommandPath() {
		t.Fatalf("ran %q, want the stored package at %q", runner.args[0], e.CommandPath())
	}

	lib := filepath.Join(e.Tree(), "lib.js")
	if err := agyfreeze.Unfreeze(lib); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lib, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lib, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner.name = ""
	turn.Continuation = &driver.EngagementContinuation{Kind: "session", ID: first.Continuation.ID}
	next, err := d.Resume(context.Background(), turn, "second")
	if err != nil {
		t.Fatal(err)
	}
	if runner.name != "" || next.Error == nil || !strings.Contains(next.Error.Message, "the stored copy changed") {
		t.Fatalf("a later turn ran a changed package: ran %q, error %+v", runner.name, next.Error)
	}
}
