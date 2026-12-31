package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type atProbeLauncher struct {
	askJSONTestLauncher
	head string
}

func (l *atProbeLauncher) Invoke(ctx context.Context, engagement *driver.Engagement, request string) (*envelope.Envelope, error) {
	if engagement.Workdir == nil {
		return nil, fmt.Errorf("fixture workdir missing")
	}
	out, err := exec.Command("git", "-C", *engagement.Workdir, "rev-parse", "HEAD").Output()
	if err != nil {
		return nil, err
	}
	l.head = strings.TrimSpace(string(out))
	return l.askJSONTestLauncher.Invoke(ctx, engagement, request)
}

func sourceTestRepo(t *testing.T) (string, string) {
	t.Helper()
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q", repo}, {"-C", repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "--allow-empty", "-m", "fixture"}} {
		if output, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git fixture: %v: %s", err, output)
		}
	}
	head, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return repo, strings.TrimSpace(string(head))
}

func sourceAskRow(t *testing.T) (*registry.Row, string) {
	t.Helper()
	_, stdout, stderr, root := askJSONHarness(t, "success")
	if code := runAsk([]string{"codex", "source fixture", "--json"}, stdout, stderr); code != exitOK {
		t.Fatalf("ask exit=%d stderr=%s", code, readFile(t, stderr.Name()))
	}
	object := oneAskJSONObject(t, readFile(t, stdout.Name()))
	id, _ := object["engagement_id"].(string)
	row, err := registry.Load(filepath.Join(root, "registry"), id)
	if err != nil {
		t.Fatal(err)
	}
	return row, id
}

func TestMintRecordsSourceForCleanDirtyAndNonRepositoryAsks(t *testing.T) {
	t.Run("clean", func(t *testing.T) {
		repo, head := sourceTestRepo(t)
		t.Chdir(repo)
		row, _ := sourceAskRow(t)
		if row.Source == nil || row.Source.Head == nil || *row.Source.Head != head || row.Source.Dirty || row.Source.DiffSHA256 != "" {
			t.Fatalf("clean source=%+v, want head=%s dirty=false", row.Source, head)
		}
	})
	t.Run("dirty", func(t *testing.T) {
		repo, head := sourceTestRepo(t)
		tracked := filepath.Join(repo, "tracked.txt")
		if err := os.WriteFile(tracked, []byte("first\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"-C", repo, "add", "tracked.txt"}, {"-C", repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "tracked"}} {
			if output, err := exec.Command("git", args...).CombinedOutput(); err != nil {
				t.Fatalf("git fixture: %v: %s", err, output)
			}
		}
		if err := os.WriteFile(tracked, []byte("changed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		diff, err := exec.Command("git", "-C", repo, "diff", "--binary", "HEAD").Output()
		if err != nil || len(diff) == 0 {
			t.Fatalf("dirty positive control diff=%q err=%v", diff, err)
		}
		t.Chdir(repo)
		row, _ := sourceAskRow(t)
		wantDiff := fmt.Sprintf("%x", sha256.Sum256(diff))
		if row.Source == nil || row.Source.Head == nil || *row.Source.Head == head || !row.Source.Dirty || row.Source.DiffSHA256 != wantDiff {
			t.Fatalf("dirty source=%+v, want diff=%s", row.Source, wantDiff)
		}
	})
	t.Run("non-repository", func(t *testing.T) {
		nonRepository := t.TempDir()
		t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(nonRepository))
		t.Chdir(nonRepository)
		row, _ := sourceAskRow(t)
		if row.Source == nil || row.Source.Head != nil || row.Source.Dirty || row.Source.DiffSHA256 != "" {
			t.Fatalf("non-repository source=%+v", row.Source)
		}
	})
}

func TestMintHireRecordsSource(t *testing.T) {
	repo, head := sourceTestRepo(t)
	root := t.TempDir()
	opts := engage.HireOptions{
		Brief: "source fixture", Seat: "codex", ModelRequested: "fixture", RepoRoot: repo,
		WorktreeRoot: filepath.Join(root, "worktrees"), RegistryRoot: filepath.Join(root, "registry"),
		BlobRoot: filepath.Join(root, "blobs"), EnvelopeRoot: filepath.Join(root, "envelopes"),
		LogDir: filepath.Join(root, "events"), BeadRunner: bead.NoopRunner{},
	}
	mint, err := engage.MintHire(context.Background(), opts, &atProbeLauncher{askJSONTestLauncher: askJSONTestLauncher{mode: "success"}})
	if err != nil || mint.Refused {
		t.Fatalf("MintHire=%+v err=%v", mint, err)
	}
	row, err := registry.Load(opts.RegistryRoot, mint.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Source == nil || row.Source.Head == nil || *row.Source.Head != head || row.Source.Dirty {
		t.Fatalf("hire source=%+v, want clean head=%s", row.Source, head)
	}
}

func TestAskAtUsesRequestedCommitAndRemovesTemporaryWorktree(t *testing.T) {
	repo, commit := sourceTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "later.txt"), []byte("later\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("git", "-C", repo, "add", "later.txt").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v: %s", err, output)
	}
	if output, err := exec.Command("git", "-C", repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "later").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v: %s", err, output)
	}
	t.Chdir(repo)
	_, stdout, stderr, root := askJSONHarness(t, "success")
	atRoot := filepath.Join(root, "ask-at")
	t.Setenv("PEER_ASK_AT_WORKTREE_ROOT", atRoot)
	probe := &atProbeLauncher{askJSONTestLauncher: askJSONTestLauncher{mode: "success"}}
	old := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = old })
	resolveAskLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return probe, "fixture", "", nil
	}
	if code := runAsk([]string{"codex", "fixed source", "--at", commit, "--json"}, stdout, stderr); code != exitOK {
		t.Fatalf("ask --at exit=%d stderr=%s", code, readFile(t, stderr.Name()))
	}
	object := oneAskJSONObject(t, readFile(t, stdout.Name()))
	id, _ := object["engagement_id"].(string)
	row, err := registry.Load(filepath.Join(root, "registry"), id)
	if err != nil {
		t.Fatal(err)
	}
	if probe.head != commit || row.Source == nil || row.Source.Head == nil || *row.Source.Head != commit || row.Source.Dirty {
		t.Fatalf("--at probe=%s source=%+v, want clean %s", probe.head, row.Source, commit)
	}
	entries, err := os.ReadDir(atRoot)
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary --at worktree survived: entries=%v err=%v", entries, err)
	}
}

func TestAskAtDetachedWorkerRemovesTemporaryWorktree(t *testing.T) {
	repo, commit := sourceTestRepo(t)
	root := t.TempDir()
	atRoot := filepath.Join(root, "ask-at")
	workdir, resolved, err := createAskAtWorktree(repo, atRoot, commit)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEERROBOTS_DIR", "")
	t.Setenv("PEER_REGISTRY_ROOT", filepath.Join(root, "registry"))
	t.Setenv("PEER_BLOB_ROOT", filepath.Join(root, "blobs"))
	t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(root, "envelopes"))
	t.Setenv("PEER_SCRATCH_ROOT", filepath.Join(root, "scratch"))
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "events"))
	t.Setenv("PEER_ASK_AT_WORKTREE_ROOT", atRoot)
	probe := &atProbeLauncher{askJSONTestLauncher: askJSONTestLauncher{mode: "success"}}
	mint, err := engage.MintAsk(engage.AskOptions{
		Request: "fixed source", Seat: "codex", ModelRequested: "fixture", Workdir: workdir,
		Source: &registry.Source{Head: &resolved}, FenceRequest: engage.DefaultAskRequest(),
		RegistryRoot: os.Getenv("PEER_REGISTRY_ROOT"), BlobRoot: os.Getenv("PEER_BLOB_ROOT"),
		EnvelopeRoot: os.Getenv("PEER_ENVELOPE_ROOT"), ScratchRoot: os.Getenv("PEER_SCRATCH_ROOT"),
		LogDir: os.Getenv("PEERROBOTS_LOG_DIR"),
	}, probe)
	if err != nil || mint.Refused {
		t.Fatalf("MintAsk=%+v err=%v", mint, err)
	}
	old := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = old })
	resolveAskLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return probe, "fixture", "", nil
	}
	stdout, stderr := withFakeStdio(t, root, "")
	if code := runAskWorker([]string{mint.EngagementID}, stdout, stderr); code != exitOK {
		t.Fatalf("worker exit=%d stderr=%s", code, readFile(t, stderr.Name()))
	}
	if probe.head != commit {
		t.Fatalf("worker saw HEAD %s, want %s", probe.head, commit)
	}
	if _, err := os.Stat(workdir); !os.IsNotExist(err) {
		t.Fatalf("detached worker left temporary --at worktree: %v", err)
	}
}

func TestAskAtRefusesInvalidCommitAndPanels(t *testing.T) {
	repo, _ := sourceTestRepo(t)
	t.Chdir(repo)
	_, stdout, stderr, _ := askJSONHarness(t, "success")
	if code := runAsk([]string{"codex", "bad ref", "--at", "missing-commit", "--json"}, stdout, stderr); code != exitUsage || !strings.Contains(readFile(t, stderr.Name()), "does not resolve to a commit") {
		t.Fatalf("unresolvable --at exit=%d stderr=%s", code, readFile(t, stderr.Name()))
	}
	stdout, stderr = withFakeStdio(t, t.TempDir(), "")
	if code := runAsk([]string{"--seats", "codex,gemini", "panel", "--at", "HEAD"}, stdout, stderr); code != exitUsage || !strings.Contains(readFile(t, stderr.Name()), "one agent only") {
		t.Fatalf("panel --at exit=%d stderr=%s", code, readFile(t, stderr.Name()))
	}
}

func TestAskAtCleanupIgnoresAReplacedGitPointer(t *testing.T) {
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "base"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	path, _, err := createAskAtWorktree(repo, filepath.Join(t.TempDir(), "at"), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	pointer := filepath.Join(path, ".git")
	made, err := os.ReadFile(pointer)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pointer, []byte("gitdir: "+filepath.Join(repo, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := removeAskAtWorktree(path); err == nil || !strings.Contains(err.Error(), "ran no Git there") {
		t.Fatalf("cleanup ran Git through a pointer the seat could have written: %v", err)
	}
	if err := os.WriteFile(pointer, made, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := removeAskAtWorktree(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the worktree is still there: %v", err)
	}
}

func TestAskAtCleanupRunsNoGitInAnotherRepository(t *testing.T) {
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "protocol.file.allow=always", "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	repo, super, mine := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "mine")
	for _, dir := range []string{repo, super} {
		git(dir, "init", "-q")
		git(dir, "commit", "-q", "--allow-empty", "-m", "base")
	}
	git(super, "submodule", "add", "-q", repo, "sub")
	git(repo, "worktree", "add", "-q", "--detach", mine)
	for _, cwd := range []string{repo, mine, filepath.Join(super, "sub")} {
		path, _, err := createAskAtWorktree(cwd, filepath.Join(t.TempDir(), "at"), "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		pointer := filepath.Join(path, ".git")
		made, err := os.ReadFile(pointer)
		if err != nil {
			t.Fatal(err)
		}
		fake := filepath.Join(t.TempDir(), "fake")
		git(repo, "init", "-q", "--bare", fake)
		admin := filepath.Join(fake, "worktrees", filepath.Base(path))
		if err := os.MkdirAll(admin, 0o755); err != nil {
			t.Fatal(err)
		}
		for file, text := range map[string]string{filepath.Join(admin, "gitdir"): pointer, filepath.Join(admin, "commondir"): "../..", filepath.Join(admin, "HEAD"): "ref: refs/heads/main", pointer: "gitdir: " + admin} {
			if err := os.WriteFile(file, []byte(text+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := removeAskAtWorktree(path); err == nil || !strings.Contains(err.Error(), "ran no Git there") {
			t.Fatalf("%s: cleanup used a fake repository: %v", cwd, err)
		}
		if _, err := os.Stat(admin); err != nil {
			t.Errorf("%s: cleanup changed the fake repository: %v", cwd, err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s: cleanup did not leave the folder alone: %v", cwd, err)
		}
		if err := os.WriteFile(pointer, made, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := removeAskAtWorktree(path); err != nil {
			t.Errorf("%s: %v", cwd, err)
		}
	}
}

func TestAskAtRunsNoCommittedHook(t *testing.T) {
	repo, canary := t.TempDir(), filepath.Join(t.TempDir(), "ran")
	if err := os.Mkdir(filepath.Join(repo, ".husky"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".husky", "post-checkout"), []byte("#!/bin/sh\necho x > '"+filepath.ToSlash(canary)+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "base"}, {"config", "core.hooksPath", ".husky"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	lane := filepath.Join(repo, "worktrees", "eng_x")
	if out, err := exec.Command("git", "-C", repo, "-c", "core.hooksPath="+os.DevNull, "worktree", "add", "-q", "--detach", lane).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, cwd := range []string{repo, lane} {
		path, _, err := createAskAtWorktree(cwd, filepath.Join(t.TempDir(), "at"), "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(path, ".husky", "post-checkout")); err != nil {
			t.Fatal(err)
		}
		if err := removeAskAtWorktree(path); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(canary); err == nil {
			t.Fatal("--at ran a hook committed to the repository")
		}
	}
}

func TestNoCommandStartsInAFolderAJobPointedElsewhere(t *testing.T) {
	git := func(dir string, args ...string) {
		t.Helper()
		args = append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	top := t.TempDir()
	repo, other, mine := filepath.Join(top, "repo"), filepath.Join(top, "other"), filepath.Join(top, "mine")
	for _, dir := range []string{repo, other} {
		git(top, "init", "-q", dir)
		git(dir, "commit", "-q", "--allow-empty", "-m", "x")
	}
	hire, at := filepath.Join(repo, ".peerrobots", "worktrees", "eng_x"), filepath.Join(repo, ".peerrobots", "ask-at", "ask-1")
	for _, dir := range []string{hire, at, mine} {
		git(repo, "worktree", "add", "-q", "--detach", dir)
	}
	t.Setenv("PEERROBOTS_DIR", "")
	refused := func(dir string, args ...string) (bool, string) {
		t.Helper()
		t.Chdir(dir)
		out, err := os.Create(filepath.Join(t.TempDir(), "out"))
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		code := run(args, out, out)
		said, err := os.ReadFile(out.Name())
		if err != nil {
			t.Fatal(err)
		}
		return code == exitRefused && strings.Contains(string(said), "start refused") && strings.Contains(string(said), "run peer from your project"), string(said)
	}
	commands := [][]string{
		{"ask", "nobody", "x"}, {"ask", "nobody", "--at", "HEAD", "x"}, {"ask", "nobody,codex", "x"}, {"hire", "nobody", "x"},
		{"hire", "redispatch", "eng_1"}, {"hire", "land", "eng_1"}, {"status"}, {"status", "--json"}, {"role", "check", "researcher"}, {"result", "eng_1"}, {"reap"},
	}
	for _, dir := range []string{hire, at} {
		if no, said := refused(dir, "status"); no {
			t.Errorf("an untouched folder was refused: %s", said)
		}
		if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+filepath.ToSlash(other)+"/.git\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, from := range []string{dir, filepath.Join(dir, "sub")} {
			for _, args := range commands {
				if no, said := refused(from, args...); !no {
					t.Errorf("peer %q started in %s: %s", args, from, said)
				}
			}
		}
		git(repo, "worktree", "repair")
		if no, said := refused(dir, "status"); no {
			t.Errorf("still refused after git worktree repair: %s", said)
		}
	}
	if no, said := refused(mine, "status"); no {
		t.Errorf("the user's own worktree was refused: %s", said)
	}
}
