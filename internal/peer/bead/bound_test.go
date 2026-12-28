package bead

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func TestBoundRunnerPinsExecutableCwdAndRepository(t *testing.T) {
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	capture := filepath.Join(root, "argv.txt")
	exe := fakecli.Install(t, t.TempDir(), "fake-bd", fakecli.Config{Stdout: `{"id":"fixture-bead"}`, Record: &fakecli.Record{Path: capture, Cwd: true, Args: "lines"}})
	r, e := NewBoundCLIRunner(exe, root)
	if e != nil {
		t.Fatal(e)
	}
	id, e := r.Create(context.Background(), "fixture", "brief", "", "peer-hire")
	if e != nil || id != "fixture-bead" {
		t.Fatal(id, e)
	}
	b, e := os.ReadFile(capture)
	if e != nil {
		t.Fatal(e)
	}
	lines := strings.Split(string(b), "\n")
	if len(lines) < 5 || lines[0] != root || lines[1] != "-C" || lines[2] != root || lines[3] != "create" {
		t.Fatalf("ledger escaped binding %q", b)
	}
}
func TestBoundRunnerCapsAndSanitizes(t *testing.T) {
	for _, mode := range []string{"stdout", "stderr", "failed", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			cfg := fakecli.Config{Stderr: "SECRET", ExitCode: 1}
			if mode == "stdout" {
				cfg = fakecli.Config{StdoutBytes: 65537}
			}
			if mode == "stderr" {
				cfg = fakecli.Config{StderrBytes: 8193}
			}
			exe := fakecli.Install(t, root, "fake-bd", cfg)
			r, e := NewBoundCLIRunner(exe, root)
			if e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "canceled" {
				cancel()
			}
			e = r.Comment(ctx, "fixture", "text")
			if e == nil || strings.Contains(e.Error(), "SECRET") || strings.Contains(e.Error(), root) {
				t.Fatal("unsafe ledger failure", e)
			}
		})
	}
}
func TestBoundCreateIdentityIsOneCanonicalAcknowledgement(t *testing.T) {
	for _, body := range []string{`{"id":"--unclaim"}`, `{"id":"fixture"} trailing`, `{"id":"first","id":"second"}`, `{"metadata":{"id":"nested"}}`, `{"ID":"case"}`, `[]`, `{"id":42}`, `{"id":"bad id"}`} {
		t.Run(body, func(t *testing.T) {
			if id, e := boundCreateID(body); e == nil {
				t.Fatal("invalid acknowledgement", body, id)
			}
		})
	}
	for _, body := range []string{`{"id":"PeerRobots-owned"}`, `{"id":"a_b.c-2","ordinary":{"x":3}}`} {
		if id, e := boundCreateID(body); e != nil || id == "" {
			t.Fatal("valid object with ordinary fields", body, e)
		}
	}
	if extractID(`{"id":"--legacy"} trailing`) != "--legacy" {
		t.Fatal("legacy parser changed")
	}
}
func TestBoundInvalidIdentityNeverPerformsFollowup(t *testing.T) {
	root := t.TempDir()
	log := filepath.Join(root, "operations")
	exe := fakecli.Install(t, root, "bd", fakecli.Config{Stdout: `{"id":"--unclaim"}`, Record: &fakecli.Record{Path: log, Append: true, Args: "space"}})
	r, e := NewBoundCLIRunner(exe, root)
	if e != nil {
		t.Fatal(e)
	}
	if id, e := r.Create(context.Background(), "fixture", "fixture", "parent-safe", "peer-hire"); e == nil || id != "" {
		t.Fatal("bad create acknowledged", id, e)
	}
	b, e := os.ReadFile(log)
	if e != nil || strings.Count(string(b), "\n") != 1 || strings.Contains(string(b), "dep add") {
		t.Fatal("invalid acknowledgement caused dependency operation", string(b), e)
	}
	before := string(b)
	for _, op := range []func() error{func() error { return r.Claim(context.Background(), "--unclaim", "peer-hire") }, func() error { return r.Comment(context.Background(), "--close", "fixture") }, func() error { return r.Close(context.Background(), "--force", "fixture") }, func() error { return r.Release(context.Background(), "--unclaim", "peer-hire", "fixture") }} {
		if e := op(); e == nil {
			t.Fatal("invalid followup identity accepted")
		}
	}
	b, _ = os.ReadFile(log)
	if string(b) != before {
		t.Fatal("invalid identity reached claim/comment/close/release", string(b))
	}
}

func TestBoundParentRequiresExactReadOnlyRecord(t *testing.T) {
	for _, body := range []string{`{"id":"parent-ok"}`, `[{"id":"parent-ok","ordinary":true}]`, `[]`, `[{"id":"parent-ok"},{"id":"other"}]`, `{"id":"other"}`, `{"id":"parent-ok","id":"parent-ok"}`, `[{"id":"parent-ok"}] trailing`, `{"ID":"parent-ok"}`} {
		t.Run(body, func(t *testing.T) {
			root := t.TempDir()
			log := filepath.Join(root, "operations")
			exe := fakecli.Install(t, root, "bd", fakecli.Config{Stdout: body, Record: &fakecli.Record{Path: log, Args: "space"}})
			r, err := NewBoundCLIRunner(exe, root)
			if err != nil {
				t.Fatal(err)
			}
			err = r.(ParentReader).CheckParent(context.Background(), "parent-ok")
			want := body == `{"id":"parent-ok"}` || body == `[{"id":"parent-ok","ordinary":true}]`
			if (err == nil) != want {
				t.Fatal("parent identity", body, err)
			}
			b, _ := os.ReadFile(log)
			if string(b) != "-C "+root+" show parent-ok --json\n" {
				t.Fatal("not exact read-only query", string(b))
			}
		})
	}
}

// ProbeLedger is one exact read-only query, and only a project with a
// named database passes. The "no beads project" shape is what bd 1.1.0
// prints, on stderr with exit 1, for a repo without a ledger.
func TestBoundProbeLedgerIsReadOnlyAndNeedsADatabase(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		exit       int
		want       bool
	}{
		{"configured", `{"backend":"dolt","database":"Fixture"}`, 0, true},
		{"no project", `Error: cannot use -C directory: no beads project found`, 1, false},
		{"empty database", `{"backend":"dolt","database":""}`, 0, false},
		{"not json", `ok`, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			log := filepath.Join(root, "operations")
			exe := fakecli.Install(t, root, "bd", fakecli.Config{Stdout: tc.body, ExitCode: tc.exit, Record: &fakecli.Record{Path: log, Args: "space"}})
			r, err := NewBoundCLIRunner(exe, root)
			if err != nil {
				t.Fatal(err)
			}
			err = r.(LedgerProber).ProbeLedger(context.Background())
			if (err == nil) != tc.want {
				t.Fatalf("probe = %v, want ok=%v", err, tc.want)
			}
			b, _ := os.ReadFile(log)
			if string(b) != "-C "+root+" context --json\n" {
				t.Fatal("not the exact read-only query", string(b))
			}
		})
	}
}
