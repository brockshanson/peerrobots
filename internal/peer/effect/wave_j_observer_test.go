package effect

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

func requireEffectSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}
}

func TestOpenRegularRejectsWindowsJunction(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junction reparse points exist only on Windows")
	}
	root := t.TempDir()
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "outside.txt"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(root, "junction")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, target).CombinedOutput(); err != nil {
		t.Fatalf("create junction (required to exercise the safe-open guarantee): %v: %s", err, out)
	}
	info, err := os.Lstat(junction)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeIrregular == 0 {
		t.Fatalf("junction mode = %v, want ModeIrregular so this test exercises the Windows reparse-point representation", info.Mode())
	}
	file, err := seatfile.Open(root, filepath.Join("junction", "outside.txt"))
	if file != nil {
		file.Close()
	}
	if err == nil {
		t.Fatal("seatfile.Open followed a junction out of its root; all Windows reparse points must be refused")
	}
}

func fixture(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "main")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, a := range [][]string{{"init", "-q"}, {"config", "user.name", "Fixture"}, {"config", "user.email", "fixture@invalid"}} {
		c := exec.Command("git", append([]string{"-C", root}, a...)...)
		if out, e := c.CombinedOutput(); e != nil {
			t.Fatalf("git %s %v", out, e)
		}
	}
	os.WriteFile(filepath.Join(root, "a"), []byte("old\n"), 0600)
	for _, a := range [][]string{{"add", "a"}, {"commit", "-qm", "fixture"}} {
		c := exec.Command("git", append([]string{"-C", root}, a...)...)
		if out, e := c.CombinedOutput(); e != nil {
			t.Fatalf("git %s %v", out, e)
		}
	}
	lane := filepath.Join(base, "lane")
	if out, err := exec.Command("git", "-C", root, "worktree", "add", "-q", "-b", "lane", lane).CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %s %v", out, err)
	}
	return lane
}

func mainOf(lane string) string { return filepath.Join(filepath.Dir(lane), "main") }
func watch(repoRoot, workdir string, readonly bool, baseRef, excludeName string) *Observer {
	o := New(repoRoot, workdir, readonly, baseRef, excludeName)
	o.limit = 5 * time.Minute
	return o
}

func TestAnObservationStopsAtItsLimit(t *testing.T) {
	root := fixture(t)
	if got := New(mainOf(root), root, false, "", "").limit; got != 2*time.Second {
		t.Errorf("a job's own limit is %s; docs/reference/status-effects.md says two seconds", got)
	}
	o := watch(mainOf(root), root, false, "", "")
	if s := o.Observe(t.Context(), time.Now()); s.Availability != "available" {
		t.Fatalf("control: %+v", s)
	}
	o.limit = 0
	if s := o.Observe(t.Context(), time.Now()); s.Availability != "unavailable" || s.Added != nil {
		t.Errorf("no time left: %+v", s)
	}
}

func TestAnObservationReadsLineEndingsOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the counting stand-in for Git is a shell script")
	}
	root := fixture(t)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"$*\" >> '"+log+"'\nexec '"+git+"' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if s := watch(mainOf(root), root, false, "", "").Observe(t.Context(), time.Now()); s.Availability != "available" {
		t.Fatalf("%+v", s)
	}
	runs, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(runs), "core.autocrlf"); got != 1 {
		t.Errorf("read core.autocrlf %d times in one observation:\n%s", got, runs)
	}
}

func TestWaveJEffectContentClock(t *testing.T) {
	root := fixture(t)
	ctx := context.Background()
	at := time.Date(2026, 10, 17, 1, 0, 0, 0, time.UTC)
	o := watch(mainOf(root), root, false, "", "")
	os.WriteFile(filepath.Join(root, "a"), []byte("one\n"), 0600)
	first := o.Observe(ctx, at)
	if first.Availability != "available" || first.LastEffectAt != "" || first.Added == nil || *first.Added != 1 || *first.Deleted != 1 {
		t.Fatalf("initial dirt is baseline %+v", first)
	}
	if first.Basis != "head" {
		t.Fatalf("Basis = %q, want %q for an empty baseRef", first.Basis, "head")
	}
	same := o.Observe(ctx, at.Add(time.Second))
	if same.LastEffectAt != "" {
		t.Fatalf("read cadence invented effect %+v", same)
	}
	os.WriteFile(filepath.Join(root, "a"), []byte("two\n"), 0600)
	next := o.Observe(ctx, at.Add(2*time.Second))
	if next.LastEffectAt != at.Add(2*time.Second).Format(time.RFC3339Nano) || *next.Added != 1 || *next.Deleted != 1 {
		t.Fatalf("same-shape byte change invisible %+v", next)
	}
	os.WriteFile(filepath.Join(root, "new"), []byte("a\nb"), 0600)
	last := o.Observe(ctx, at.Add(3*time.Second))
	if last.Added == nil || *last.Added != 3 || *last.Deleted != 1 {
		t.Fatalf("untracked line count %+v", last)
	}
}
func TestWaveJEffectUncertaintyAndContainment(t *testing.T) {
	root := fixture(t)
	ctx := context.Background()
	at := time.Now()
	nested := filepath.Join(root, "scratch")
	os.Mkdir(nested, 0700)
	if s := watch(mainOf(root), nested, false, "", "").Observe(ctx, at); s.Availability != "unavailable" || s.Added != nil || s.LastEffectAt != "" {
		t.Fatalf("ancestor leakage %+v", s)
	}
	if s := watch(mainOf(root), root, true, "", "").Observe(ctx, at); s.Availability != "suppressed" || s.Added != nil {
		t.Fatalf("readonly residue %+v", s)
	}
	o := watch(mainOf(root), root, false, "", "")
	o.Observe(ctx, at)
	os.WriteFile(filepath.Join(root, "a"), []byte("binary\x00"), 0600)
	if s := o.Observe(ctx, at.Add(time.Second)); s.Availability != "unavailable" || s.Added != nil {
		t.Fatalf("binary fabricated shape %+v", s)
	}
	os.WriteFile(filepath.Join(root, "a"), []byte("recovered\n"), 0600)
	if s := o.Observe(ctx, at.Add(2*time.Second)); s.LastEffectAt != "" {
		t.Fatalf("recovery invented change clock %+v", s)
	}
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "no-git"))
	if s := watch(mainOf(root), root, false, "", "").Observe(ctx, at); s.Availability != "available" {
		t.Fatalf("environment redirected Git %+v", s)
	}
	requireEffectSymlink(t, filepath.Join(root, "a"), filepath.Join(root, "link"))
	if s := o.Observe(ctx, at); s.Availability != "unavailable" {
		t.Fatalf("symlink admitted %+v", s)
	}
	os.Remove(filepath.Join(root, "link"))
	os.RemoveAll(root)
	if s := o.Observe(ctx, at); s.Availability != "unavailable" {
		t.Fatalf("deleted worktree %+v", s)
	}
}

func gitOut(t *testing.T, root string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", root}, args...)...)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return string(out)
}

func TestSks6BasisSurvivesCapture(t *testing.T) {
	root := fixture(t)
	ctx := context.Background()
	at := time.Now()
	base := strings.TrimSpace(gitOut(t, root, "rev-parse", "HEAD"))

	os.WriteFile(filepath.Join(root, "a"), []byte("one\ntwo\nthree\n"), 0600)
	os.WriteFile(filepath.Join(root, "new"), []byte("x\ny\n"), 0600)

	headMode := watch(mainOf(root), root, false, "", "")
	baseMode := watch(mainOf(root), root, false, base, "")

	beforeHead := headMode.Observe(ctx, at)
	beforeBase := baseMode.Observe(ctx, at.Add(time.Second))
	if beforeHead.Added == nil || beforeBase.Added == nil || *beforeHead.Added != *beforeBase.Added || *beforeHead.Deleted != *beforeBase.Deleted {
		t.Fatalf("head/base disagree before any commit exists between them: head=%+v base=%+v", beforeHead, beforeBase)
	}
	if beforeBase.Basis != "base" {
		t.Fatalf("Basis = %q, want %q for a non-empty baseRef", beforeBase.Basis, "base")
	}

	gitOut(t, root, "add", "-A")
	gitOut(t, root, "commit", "-qm", "chore(hire): capture lane work (eng_test)")

	afterHead := headMode.Observe(ctx, at.Add(2*time.Second))
	if afterHead.Added == nil || *afterHead.Added != 0 || *afterHead.Deleted != 0 {
		t.Fatalf("head-mode after capture = %+v, want +0/-0 (demonstrates the bug: diffing against the worktree's own moving HEAD)", afterHead)
	}

	afterBase := baseMode.Observe(ctx, at.Add(3*time.Second))
	if afterBase.Added == nil || *afterBase.Added != *beforeBase.Added || *afterBase.Deleted != *beforeBase.Deleted {
		t.Fatalf("base-mode after capture = %+v, want unchanged from %+v — the captured work must not vanish from diff_shape", afterBase, beforeBase)
	}
	if afterBase.Basis != "base" {
		t.Fatalf("Basis = %q after capture, want %q", afterBase.Basis, "base")
	}
}

func TestSks6ExcludesOwnResultMarker(t *testing.T) {
	root := fixture(t)
	ctx := context.Background()
	at := time.Now()
	marker := "eng_test.result"

	for _, baseRef := range []string{"", strings.TrimSpace(gitOut(t, root, "rev-parse", "HEAD"))} {
		os.WriteFile(filepath.Join(root, marker), []byte("{\"ok\":true}\nmore\nlines\n"), 0600)
		s := watch(mainOf(root), root, false, baseRef, marker).Observe(ctx, at)
		if s.Availability != "available" || s.Added == nil || *s.Added != 0 || *s.Deleted != 0 {
			t.Fatalf("baseRef=%q: excluded marker still counted: %+v", baseRef, s)
		}
		os.Remove(filepath.Join(root, marker))
	}
}
