package codex

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

func TestWorkspaceWriteForcesGoCachesInsideWorktree(t *testing.T) {
	const (
		parentGoCache = "/parent/go-build"
		parentGoTmp   = "/parent/go-tmp"
	)
	workdir := t.TempDir()
	base := []string{
		"PATH=/bin",
		"TMPDIR=/parent/tmp",
		"GOCACHE=" + parentGoCache,
		"GOTMPDIR=" + parentGoTmp,
	}

	cases := []struct {
		name string
		run  func(*Driver, *driver.Engagement) (*envelope.Envelope, error)
	}{
		{
			name: "invoke",
			run: func(d *Driver, e *driver.Engagement) (*envelope.Envelope, error) {
				return d.Invoke(context.Background(), e, "use local Go caches")
			},
		},
		{
			name: "resume",
			run: func(d *Driver, e *driver.Engagement) (*envelope.Envelope, error) {
				thread := "recorded-thread"
				e.Continuation = &driver.EngagementContinuation{Kind: "thread", ID: &thread}
				return d.Resume(context.Background(), e, "use local Go caches again")
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fr := &fakeRunner{}
			d := New(Config{
				Runner:         fr,
				WorkspaceWrite: true,
				BlobRoot:       t.TempDir(),
				Environ:        func() []string { return append([]string(nil), base...) },
			})
			e := &driver.Engagement{EngagementID: "go-cache-" + tc.name, Turn: 1, Workdir: &workdir}

			env, err := tc.run(d, e)
			if err != nil {
				t.Fatalf("workspace-write %s: %v", tc.name, err)
			}
			if env == nil || env.Status != envelope.StatusSuccess || env.Error != nil {
				t.Fatalf("workspace-write %s envelope = %+v, want successful runner result", tc.name, env)
			}
			if v := verifyEnvAllowlist(fr.gotEnv); !v.OK {
				t.Fatalf("workspace-write %s passed an unallowlisted environment: %s", tc.name, v.Reason)
			}

			want := map[string]string{
				"TMPDIR":   filepath.Join(workdir, workspaceTmpDirName),
				"GOCACHE":  filepath.Join(workdir, workspaceTmpDirName, "go-build"),
				"GOTMPDIR": filepath.Join(workdir, workspaceTmpDirName, "go-tmp"),
			}
			got := environmentValues(t, fr.gotEnv)
			for name, value := range want {
				if got[name] != value {
					t.Errorf("workspace-write %s %s=%q, want %q", tc.name, name, got[name], value)
				}
			}
			if got["GOCACHE"] == parentGoCache || got["GOTMPDIR"] == parentGoTmp {
				t.Fatalf("workspace-write %s passed through parent Go cache paths: %v", tc.name, got)
			}
			if _, err := os.Stat(filepath.Join(workdir, workspaceTmpDirName)); !os.IsNotExist(err) {
				t.Fatalf("workspace-write %s left cache root behind after cleanup: %v", tc.name, err)
			}
		})
	}

	t.Run("read-only invoke drops parent Go caches", func(t *testing.T) {
		fr := &fakeRunner{}
		d := New(Config{
			Runner:   fr,
			BlobRoot: t.TempDir(),
			Environ:  func() []string { return append([]string(nil), base...) },
		})
		env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "go-cache-read-only", Turn: 1}, "do not inherit Go caches")
		if err != nil {
			t.Fatalf("read-only Invoke: %v", err)
		}
		if env == nil || env.Status != envelope.StatusSuccess || env.Error != nil {
			t.Fatalf("read-only Invoke envelope = %+v, want successful runner result", env)
		}
		got := environmentValues(t, fr.gotEnv)
		for _, name := range []string{"GOCACHE", "GOTMPDIR"} {
			if _, present := got[name]; present {
				t.Errorf("read-only Invoke passed through parent %s=%q", name, got[name])
			}
		}
	})
}

func TestWorkspaceWriteRejectsPostPreparationEnvViolationsBeforeFilesystemSideEffects(t *testing.T) {
	cases := []struct {
		name string
		run  func(*Driver, *driver.Engagement) (*envelope.Envelope, error)
	}{
		{
			name: "invoke",
			run: func(d *Driver, e *driver.Engagement) (*envelope.Envelope, error) {
				return d.Invoke(context.Background(), e, "refuse before filesystem effects")
			},
		},
		{
			name: "resume",
			run: func(d *Driver, e *driver.Engagement) (*envelope.Envelope, error) {
				thread := "recorded-thread"
				e.Continuation = &driver.EngagementContinuation{Kind: "thread", ID: &thread}
				return d.Resume(context.Background(), e, "refuse before filesystem effects")
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			workdir := newWorkspaceTmpTestRepo(t, context.Background())
			excludePath := filepath.Join(workdir, ".git", "info", "exclude")
			beforeExclude, err := os.ReadFile(excludePath)
			if err != nil {
				t.Fatalf("read initial git exclude file: %v", err)
			}

			fr := &fakeRunner{}
			d := New(Config{
				Runner:         fr,
				WorkspaceWrite: true,
				BlobRoot:       t.TempDir(),
				Environ:        func() []string { return []string{"PATH=/bin"} },
			})
			d.workspaceTmpEnv = func(worktree string, env []string) (workspaceTmpPlan, []string) {
				plan, prepared := prepareWorkspaceTmpEnv(worktree, env)
				return plan, append(prepared, "POST_PREP_CANARY=leak")
			}
			e := &driver.Engagement{EngagementID: "post-prep-" + tc.name, Turn: 1, Workdir: &workdir}

			env, err := tc.run(d, e)
			if err != nil {
				t.Fatalf("workspace-write %s returned Go error: %v", tc.name, err)
			}
			if env == nil || env.Status != envelope.StatusError || env.Error == nil || env.Error.Code != "driver_contract_violation" {
				t.Fatalf("workspace-write %s refusal envelope = %+v, want driver_contract_violation", tc.name, env)
			}
			if tc.name == "resume" && (env.Continuation.ID == nil || *env.Continuation.ID != "recorded-thread") {
				t.Fatalf("workspace-write resume refusal discarded the prior continuation: %+v", env.Continuation)
			}
			if !strings.Contains(env.Error.Message, "POST_PREP_CANARY") {
				t.Fatalf("workspace-write %s refusal did not name the injected post-preparation variable: %q", tc.name, env.Error.Message)
			}
			if fr.called {
				t.Fatalf("workspace-write %s called the runner after the post-preparation allowlist refusal", tc.name)
			}
			if _, err := os.Stat(filepath.Join(workdir, workspaceTmpDirName)); !os.IsNotExist(err) {
				t.Fatalf("workspace-write %s created a temporary directory before refusing: %v", tc.name, err)
			}
			afterExclude, err := os.ReadFile(excludePath)
			if err != nil {
				t.Fatalf("read final git exclude file: %v", err)
			}
			if string(afterExclude) != string(beforeExclude) {
				t.Fatalf("workspace-write %s changed git's exclude file before refusing:\nbefore: %q\nafter: %q", tc.name, beforeExclude, afterExclude)
			}
		})
	}
}

func TestWorkspaceGoCacheEnvironmentAndAdvisoryArePinned(t *testing.T) {
	if v := verifyEnvAllowlist([]string{
		"PATH=/bin",
		"GOCACHE=/worktree/.peer-tmp/go-build",
		"GOTMPDIR=/worktree/.peer-tmp/go-tmp",
	}); !v.OK {
		t.Fatalf("verifyEnvAllowlist rejected driver-authored Go cache paths: %s", v.Reason)
	}
	if v := verifyEnvAllowlist([]string{"PATH=/bin", "GOCACHE=/cache", "UNLISTED=value"}); v.OK {
		t.Fatal("verifyEnvAllowlist accepted a non-allowlisted variable beside GOCACHE")
	}

	advisory := New(Config{WorkspaceWrite: true}).FenceAdvisory(writeRequest())
	for _, sentence := range []string{
		"The Go build cache is inside your worktree at .peer-tmp/go-build.",
		"Peer stages and commits every file you leave in the worktree when the lane exits; .git writes are denied by design, so do not run git add.",
		"Tests that read the git index, such as internal/snapshot's inventory gate, see new source files as untracked.",
		"Report them; do not edit the inventory to fake it.",
	} {
		if !strings.Contains(advisory, sentence) {
			t.Fatalf("fence advisory is missing %q:\n%s", sentence, advisory)
		}
	}
}

func TestPrepareWorkspaceTmpKeepsGoCachesOutOfCapture(t *testing.T) {
	ctx := context.Background()
	repo := newWorkspaceTmpTestRepo(t, ctx)
	branch := worktree.BranchName("codex", "go_cache")
	lane, err := worktree.Create(ctx, repo, filepath.Join(repo, "lanes"), "go_cache", branch, "")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	seatfile.TrustGit(lane)
	plan, _ := prepareWorkspaceTmpEnv(lane, []string{"PATH=/bin"})
	cleanup, err := createWorkspaceTmp(plan)
	if err != nil {
		t.Fatalf("prepare workspace tmp: %v", err)
	}
	t.Cleanup(cleanup)

	for _, name := range []string{"go-build/cache-entry", "go-tmp/temp-entry"} {
		path := filepath.Join(lane, workspaceTmpDirName, name)
		if err := os.WriteFile(path, []byte("cache bytes\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	res, err := worktree.Capture(ctx, repo, lane, branch, "", "chore: capture lane work")
	if err != nil {
		t.Fatalf("capture cache-only worktree: %v", err)
	}
	if res.Captured || !res.AlreadyClean || res.FilesChanged != 0 {
		t.Fatalf("cache-only worktree produced capture state %+v", res)
	}
}

func environmentValues(t *testing.T, env []string) map[string]string {
	t.Helper()
	values := make(map[string]string, len(env))
	for _, kv := range env {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("malformed environment entry %q", kv)
		}
		values[name] = value
	}
	return values
}

func newWorkspaceTmpTestRepo(t *testing.T, ctx context.Context) string {
	t.Helper()
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "test@example.invalid"},
		{"config", "user.name", "workspace temporary cache test"},
		{"config", "commit.gpgsign", "false"},
	} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "seed.txt"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-qm", "seed"}} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	return repo
}
