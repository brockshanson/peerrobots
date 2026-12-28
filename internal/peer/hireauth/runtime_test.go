package hireauth

import (
	"context"
	"errors"
	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func requireHireauthSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}
}

func runtimeFixture(t *testing.T) (Config, registry.MCPExecution, *bool) {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=fixture", "-c", "user.email=fixture@invalid", "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", "fixture"}} {
		c := exec.Command("git", args...)
		c.Dir = root
		if b, e := c.CombinedOutput(); e != nil {
			t.Fatal(e, string(b))
		}
	}
	c := exec.Command("git", "-C", root, "rev-parse", "HEAD")
	b, e := c.Output()
	if e != nil {
		t.Fatal(e)
	}
	base := string(b[:len(b)-1])
	exe := fakecli.Install(t, t.TempDir(), "bd", fakecli.Config{ExitCode: 99})
	clean := true
	cfg := Config{RepositoryRoot: root, RegistryRoot: filepath.Join(root, "reg"), WorktreeRoot: filepath.Join(root, "wt"), ArchiveRoot: filepath.Join(root, "archive"), BlobRoot: filepath.Join(root, "blobs"), EnvelopeRoot: filepath.Join(root, "env"), LogDir: filepath.Join(root, "log"), Dependencies: &Dependencies{CleanRelease: func() bool { return clean }, LookPath: func(string) (string, error) { return exe, nil }, Runner: func(string, string) (bead.Runner, error) { return bead.NoopRunner{}, nil }}}
	return cfg, registry.MCPExecution{RepositoryRoot: root, ArchiveRoot: cfg.ArchiveRoot, BaseRef: "HEAD", BaseCommit: base}, &clean
}
func TestRuntimeRequiresCanonicalCapabilityAndIdentity(t *testing.T) {
	cfg, x, clean := runtimeFixture(t)
	r, e := Prepare(context.Background(), cfg, x)
	if e != nil || r == nil || r.Runner() == nil || r.Execution() != x {
		t.Fatal("positive runtime", e)
	}
	if e = r.Recheck(context.Background()); e != nil {
		t.Fatal(e)
	}
	*clean = false
	if e = r.Recheck(context.Background()); !IsRefusal(e) {
		t.Fatal("release recheck failed open", e)
	}
	if _, e = Prepare(context.Background(), cfg, x); !IsRefusal(e) {
		t.Fatal("dirty build accepted", e)
	}
	*clean = true
	x.RepositoryRoot = t.TempDir()
	if _, e = Prepare(context.Background(), cfg, x); !IsRefusal(e) {
		t.Fatal("wrong repo accepted", e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = Prepare(ctx, cfg, r.Execution()); !IsRefusal(e) {
		t.Fatal("canceled accepted", e)
	}
}
func TestRuntimeRefusesRootReplacement(t *testing.T) {
	cfg, x, _ := runtimeFixture(t)
	os.MkdirAll(cfg.BlobRoot, 0700)
	r, e := Prepare(context.Background(), cfg, x)
	if e != nil {
		t.Fatal(e)
	}
	os.Remove(cfg.BlobRoot)
	requireHireauthSymlink(t, t.TempDir(), cfg.BlobRoot)
	if e = r.Recheck(context.Background()); !IsRefusal(e) {
		t.Fatal("changed physical binding accepted", e)
	}
}

func TestRuntimeRefusesRegularFileAndDanglingRoots(t *testing.T) {
	for _, mode := range []string{"file", "ancestor", "dangling"} {
		t.Run(mode, func(t *testing.T) {
			c, x, _ := runtimeFixture(t)
			path := filepath.Join(c.RepositoryRoot, "bad")
			if mode == "dangling" {
				requireHireauthSymlink(t, filepath.Join(c.RepositoryRoot, "absent"), path)
			} else {
				os.WriteFile(path, []byte("fixture"), 0600)
			}
			if mode == "ancestor" {
				path = filepath.Join(path, "child")
			}
			c.BlobRoot = path
			if _, e := Prepare(context.Background(), c, x); !IsRefusal(e) {
				t.Fatal("accepted nondirectory root", mode, e)
			}
		})
	}
}

func TestRuntimePlainCollisionUsesHealthyRetainedHireEvidence(t *testing.T) {
	cfg, _, _ := runtimeFixture(t)
	newID := func() string {
		id, e := idgen.NewEngagementID()
		if e != nil {
			t.Fatal(e)
		}
		return id
	}
	plan, voice, second, judge := newID(), newID(), newID(), newID()
	svc := askbudget.Service{}
	d, e := svc.AdmitPlan(context.Background(), cfg.RegistryRoot, askbudget.PlanRequest{ID: plan, Kind: askbudget.KindHire, Slots: []askbudget.Slot{{ID: voice, Role: "voice_0"}, {ID: second, Role: "voice_1"}, {ID: judge, Role: "judge"}}}, askbudget.Policy{Limit: 24, WindowSeconds: 3600})
	if e != nil || !d.Admitted {
		t.Fatal("admission positive", e)
	}
	if ticket, e := svc.Lookup(context.Background(), cfg.RegistryRoot, voice); e != nil || ticket == nil || ticket.Ticket.Kind != askbudget.KindHire {
		t.Fatal("retained hire positive", e)
	}
	for _, id := range []string{voice, plan} {
		row := &registry.Row{EngagementID: id, Name: "fixture", Verb: "hire", Seat: "codex", State: registry.StateMinting}
		if b, e := Recover(context.Background(), cfg, row); !IsRefusal(e) || b != nil {
			t.Fatal("retained hire collision became plain CLI", b, e)
		}
	}
}
