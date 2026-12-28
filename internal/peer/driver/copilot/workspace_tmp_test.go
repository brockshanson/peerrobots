package copilot

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

func TestWorkspaceWriteForcesGoCachesInsideWorktree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Copilot workspace-write uses a macOS or Linux sandbox; Windows has no equivalent enforced hire posture")
	}
	const (
		parentGoCache = "/parent/go-build"
		parentGoTmp   = "/parent/go-tmp"
	)
	cases := []struct {
		name string
		run  func(context.Context, *Driver, *driver.Engagement) (*envelope.Envelope, error)
	}{
		{
			name: "invoke",
			run: func(ctx context.Context, d *Driver, e *driver.Engagement) (*envelope.Envelope, error) {
				return d.Invoke(ctx, e, "use local Go caches")
			},
		},
		{
			name: "resume",
			run: func(ctx context.Context, d *Driver, e *driver.Engagement) (*envelope.Envelope, error) {
				first, err := d.Invoke(ctx, e, "start a session")
				if err != nil {
					return nil, err
				}
				if first.Status != envelope.StatusSuccess || first.Continuation.ID == nil {
					return first, nil
				}
				e.Continuation = &driver.EngagementContinuation{Kind: first.Continuation.Kind, ID: first.Continuation.ID}
				return d.Resume(ctx, e, "use local Go caches again")
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
			d := testDriver(t, runner)
			d.cfg.WorkspaceWrite = true
			d.cfg.Platform = "darwin"
			d.cfg.NestProber = func() NestProbeResult { return NestProbeResult{Platform: "darwin", Single: NestProbeLeg{Ran: true}} }
			if err := os.MkdirAll(filepath.Join(d.cfg.RealHome, "Library", "Keychains"), 0o700); err != nil {
				t.Fatal(err)
			}

			worktree, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			e := &driver.Engagement{EngagementID: "go-cache-" + tc.name, Turn: 1, Workdir: &worktree}
			env, err := tc.run(context.Background(), d, e)
			if err != nil {
				t.Fatalf("workspace-write %s: %v", tc.name, err)
			}
			if env == nil || env.Status != envelope.StatusSuccess || env.Error != nil {
				t.Fatalf("workspace-write %s envelope = %+v, want successful runner result", tc.name, env)
			}

			values := envValues(runner.env)
			want := map[string]string{
				"GOCACHE":  workspaceGoBuildDir(worktree),
				"GOTMPDIR": workspaceGoTmpDir(worktree),
			}
			for name, value := range want {
				if values[name] != value {
					t.Errorf("workspace-write %s %s=%q, want %q", tc.name, name, values[name], value)
				}
			}
			if values["GOCACHE"] == parentGoCache || values["GOTMPDIR"] == parentGoTmp {
				t.Fatalf("workspace-write %s passed through parent Go cache paths: %v", tc.name, values)
			}
			home := d.homes[e.EngagementID]
			if home == nil {
				t.Fatal("workspace-write invocation did not retain its scoped home")
			}
			if v := verifyEnvAllowlist(runner.env, home.root, home.hirePath()); !v.OK {
				t.Fatalf("workspace-write %s passed an unallowlisted environment: %s", tc.name, v.Reason)
			}
			if v := verifyHireEnv(runner.env, home, worktree); !v.OK {
				t.Fatalf("workspace-write %s failed hire verification: %s", tc.name, v.Reason)
			}
			if _, err := os.Stat(filepath.Join(worktree, workspaceTmpDirName)); !os.IsNotExist(err) {
				t.Fatalf("workspace-write %s left the Go cache root behind after cleanup: %v", tc.name, err)
			}
		})
	}
}

func TestPrepareWorkspaceGoCacheKeepsTemporaryRootOutOfGit(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	runGit(repo, "init", "-q", "-b", "main")
	runGit(repo, "config", "user.email", "test@example.invalid")
	runGit(repo, "config", "user.name", "workspace Go cache test")
	if err := os.WriteFile(filepath.Join(repo, "seed.txt"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", "seed.txt")
	runGit(repo, "commit", "-qm", "seed")

	lane := filepath.Join(t.TempDir(), "lane")
	runGit(repo, "worktree", "add", "-q", "-b", "cache-lane", lane)
	seatfile.TrustGit(lane)
	cleanup, err := prepareWorkspaceGoCache(lane)
	if err != nil {
		t.Fatalf("prepare workspace Go cache: %v", err)
	}
	t.Cleanup(cleanup)

	for _, path := range []string{workspaceGoBuildDir(lane), workspaceGoTmpDir(lane)} {
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			t.Fatalf("workspace cache directory %s = %v, %v; want directory", path, info, err)
		}
	}
	for _, path := range []string{filepath.Join(workspaceGoBuildDir(lane), "cache-entry"), filepath.Join(workspaceGoTmpDir(lane), "temp-entry")} {
		if err := os.WriteFile(path, []byte("cache bytes\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	if status := runGit(lane, "status", "--porcelain"); status != "" {
		t.Fatalf("Git status sees driver-owned cache files despite exclusion: %q", status)
	}

	cleanup()
	if _, err := os.Stat(filepath.Join(lane, workspaceTmpDirName)); !os.IsNotExist(err) {
		t.Fatalf("workspace cache root remained after cleanup: %v", err)
	}
}

func TestPrepareWorkspaceGoCacheRefusesPlantedSymlink(t *testing.T) {
	for _, rel := range []string{
		workspaceTmpDirName,
		filepath.Join(workspaceTmpDirName, "go-build"),
		filepath.Join(workspaceTmpDirName, "go-tmp"),
	} {
		t.Run(rel, func(t *testing.T) {
			worktree := t.TempDir()
			planted := filepath.Join(worktree, rel)
			if err := os.MkdirAll(filepath.Dir(planted), 0o700); err != nil {
				t.Fatal(err)
			}
			target := t.TempDir()
			if err := os.Symlink(target, planted); err != nil {
				if runtime.GOOS == "windows" {
					t.Skipf("requires creating a symlink to exercise the refusal boundary: %v", err)
				}
				t.Fatal(err)
			}

			cleanup, err := prepareWorkspaceGoCache(worktree)
			if err == nil || cleanup != nil {
				t.Fatalf("planted symlink %s: cleanup present=%t, err=%v; want refusal without cleanup", rel, cleanup != nil, err)
			}
			if fi, err := os.Lstat(planted); err != nil || fi.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("planted symlink %s was followed or replaced: %v, %v", rel, fi, err)
			}
		})
	}
}

func TestPrepareWorkspaceGoCacheCleanupPreservesPreexistingRoot(t *testing.T) {
	worktree := t.TempDir()
	root := filepath.Join(worktree, workspaceTmpDirName)
	preexistingBuild := workspaceGoBuildDir(worktree)
	if err := os.MkdirAll(preexistingBuild, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(preexistingBuild, "keep")
	if err := os.WriteFile(marker, []byte("do not remove\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cleanup, err := prepareWorkspaceGoCache(worktree)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(workspaceGoTmpDir(worktree)); err != nil {
		t.Fatalf("driver-created Go temporary directory missing: %v", err)
	}
	cleanup()

	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		t.Fatalf("cleanup removed the pre-existing root: %v, %v", fi, err)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "do not remove\n" {
		t.Fatalf("cleanup removed pre-existing cache content: %q, %v", got, err)
	}
	if _, err := os.Stat(workspaceGoTmpDir(worktree)); !os.IsNotExist(err) {
		t.Fatalf("cleanup kept the Go temporary directory it created: %v", err)
	}
}
