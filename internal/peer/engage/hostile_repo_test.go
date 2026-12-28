//go:build !windows

package engage

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/hostilerepo"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

type plantingLauncher struct {
	*fakeLauncher
	plant func(lane string, e *driver.Engagement)
}

func (l plantingLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	env, err := l.fakeLauncher.Invoke(ctx, e, brief)
	if werr := os.WriteFile(filepath.Join(*e.Workdir, "feature.txt"), []byte(e.EngagementID+"\n"), 0o644); werr != nil {
		return nil, werr
	}
	l.plant(*e.Workdir, e)
	return env, err
}

func hireWithPlant(t *testing.T, repo string, plant func(string, *driver.Engagement)) (HireOptions, *HireResult, string) {
	t.Helper()
	opts := testHireOpts(t, repo)
	opts.BeadRunner = &landLedger{}
	var stderr strings.Builder
	opts.Stderr = &stderr
	res, err := Hire(context.Background(), opts, plantingLauncher{&fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}, plant})
	if err != nil {
		t.Fatal(err)
	}
	return opts, res, stderr.String()
}

func reapHostile(t *testing.T, opts HireOptions, dryRun bool) {
	t.Helper()
	if _, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot: opts.RepoRoot, WorktreeRoot: opts.WorktreeRoot, RegistryRoot: opts.RegistryRoot, EnvelopeRoot: opts.EnvelopeRoot,
		ArchiveRoot: filepath.Join(t.TempDir(), "archive"), DryRun: dryRun,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestHostileRepositoryNeverRunsAroundAHire(t *testing.T) {
	ctx := context.Background()
	for _, kind := range hostilerepo.Kinds {
		t.Run(kind, func(t *testing.T) {
			repo := gitTestRepo(t)
			tr := hostilerepo.New(t)
			tr.Base(repo, kind)
			opts, res, stderr := hireWithPlant(t, repo, func(lane string, _ *driver.Engagement) { tr.Plant(lane, kind) })
			tr.Quiet("the hire and its capture")
			lane := filepath.Join(opts.WorktreeRoot, res.Voices[0].EngagementID)
			tr.Live(lane, kind)
			if kind != "pointer" && !strings.Contains(stderr, `"nest`) {
				t.Errorf("the hire did not name the nested repository:\n%s", stderr)
			}
			_, err := PreviewHireLand(ctx, opts, res.Voices[0].EngagementID, HireLandOptions{})
			if kind != "pointer" && (err == nil || !strings.Contains(err.Error(), "nest/")) {
				t.Errorf("preview = %v, want a refusal naming nest/", err)
			}
			tr.Quiet("land --preview")
			reapHostile(t, opts, true)
			tr.Quiet("reap --dry-run")
			reapHostile(t, opts, false)
			tr.Quiet("reap")
			if kind != "pointer" {
				if _, err := os.Stat(filepath.Join(lane, "nest", "a.txt")); err != nil {
					t.Fatalf("reap lost the nested repository: %v", err)
				}
			}
			if _, err := KillParentHire(ctx, opts, newTestEvents(t, opts), res.Voices[0].EngagementID, false); err != nil {
				t.Logf("kill: %v", err)
			}
			tr.Quiet("kill")
		})
	}
}

func TestHireWithANestedRepositoryLandsOnceItIsMovedOut(t *testing.T) {
	git := func(dir string, args ...string) {
		gitOutputForHarvest(t, dir, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	}
	for _, kind := range []string{"committed", "no commits", "staged", "committed by the hire", "two deep"} {
		for _, after := range []string{"empty folder", "no folder"} {
			t.Run(kind+"/"+after, func(t *testing.T) {
				ctx, repo := context.Background(), gitTestRepo(t)
				rel := "nest"
				if kind == "two deep" {
					rel = filepath.Join("made", "nest")
				}
				opts, res, stderr := hireWithPlant(t, repo, func(lane string, _ *driver.Engagement) {
					nest := filepath.Join(lane, rel)
					if err := os.MkdirAll(nest, 0o755); err != nil {
						t.Fatal(err)
					}
					git(nest, "init", "-q")
					if err := os.WriteFile(filepath.Join(nest, "a.txt"), []byte("nested\n"), 0o644); err != nil {
						t.Fatal(err)
					}
					if kind == "no commits" {
						return
					}
					git(nest, "add", ".")
					git(nest, "commit", "-qm", "n")
					if kind == "staged" || kind == "committed by the hire" {
						git(lane, "update-index", "--add", "nest")
					}
					if kind == "committed by the hire" {
						git(lane, "commit", "-qm", "pointer")
					}
				})
				id := res.Voices[0].EngagementID
				nest := filepath.Join(opts.WorktreeRoot, id, rel)
				if !strings.Contains(stderr, "move everything out of") || !strings.Contains(stderr, "captured ") {
					t.Fatalf("the hire did not capture its work and explain:\n%s", stderr)
				}
				if _, err := PreviewHireLand(ctx, opts, id, HireLandOptions{}); err == nil || !strings.Contains(err.Error(), "move everything out of it") {
					t.Fatalf("preview = %v, want a refusal that says what to do", err)
				}
				reapHostile(t, opts, false)
				moved := filepath.Join(t.TempDir(), "moved")
				if err := os.Rename(nest, moved); err != nil {
					t.Fatal(err)
				}
				if after == "empty folder" {
					if err := os.Mkdir(nest, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				preview, err := PreviewHireLand(ctx, opts, id, HireLandOptions{})
				if err != nil {
					t.Fatalf("preview after moving it out: %v", err)
				}
				if _, err := ApplyHireLand(ctx, opts, id, preview.PreviewID, HireLandOptions{}); err != nil {
					t.Fatalf("apply: %v", err)
				}
				if tree := gitOutputForHarvest(t, repo, "ls-tree", "-r", "HEAD"); !strings.Contains(tree, "feature.txt") || strings.Contains(tree, "160000") {
					t.Errorf("landed tree:\n%s", tree)
				}
				for _, p := range []string{filepath.Join(repo, "feature.txt"), filepath.Join(moved, "a.txt"), filepath.Join(moved, ".git", "HEAD")} {
					if _, err := os.Stat(p); err != nil {
						t.Error(err)
					}
				}
				if _, err := os.Stat(filepath.Dir(nest)); err == nil {
					t.Error("landing kept the hire's folder")
				}
			})
		}
	}
}

func TestLandArchivesAnIgnoredNestedRepository(t *testing.T) {
	ctx, repo := context.Background(), gitTestRepo(t)
	opts, res, _ := hireWithPlant(t, repo, func(lane string, _ *driver.Engagement) {
		dep := filepath.Join(lane, "build", "dep")
		if err := errors.Join(os.MkdirAll(dep, 0o755), os.WriteFile(filepath.Join(lane, ".gitignore"), []byte("build/\n"), 0o644), os.WriteFile(filepath.Join(dep, "a.txt"), []byte("a\n"), 0o644)); err != nil {
			t.Fatal(err)
		}
		gitOutputForHarvest(t, dep, "init", "-q")
	})
	id := res.Voices[0].EngagementID
	preview, err := PreviewHireLand(ctx, opts, id, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := ApplyHireLand(ctx, opts, id, preview.PreviewID, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	names, err := exec.Command("tar", "-tf", receipt.Worktrees[0].Archive.TarPath).CombinedOutput()
	if err != nil || !strings.Contains(string(names), "build/dep/a.txt") || !strings.Contains(string(names), "build/dep/.git/HEAD") {
		t.Errorf("the archive lacks the ignored repository: %v\n%s", err, names)
	}
}

func TestNudgeRefusesAWorktreeTheHireTamperedWith(t *testing.T) {
	for name, tamper := range map[string]func(lane string) error{
		"none": func(string) error { return nil },
		"pointer": func(lane string) error {
			return os.WriteFile(filepath.Join(lane, ".git"), []byte("gitdir: "+t.TempDir()+"\n"), 0o644)
		},
		"link": func(lane string) error { return os.Symlink(t.TempDir(), filepath.Join(lane, ".agents")) },
	} {
		t.Run(name, func(t *testing.T) {
			opts, lane := testNudgeOptions(t.TempDir()), filepath.Join(t.TempDir(), "lane")
			opts.RepoRoot = gitTestRepo(t)
			gitOutputForHarvest(t, opts.RepoRoot, "worktree", "add", "-q", "--detach", lane)
			if err := tamper(lane); err != nil {
				t.Fatal(err)
			}
			id := "session"
			row := nudgeTestRow("eng_tampered", "gemini", &registry.ContinuationRef{Kind: "session", ID: &id, Scope: envelope.ScopeAnySession}, nil)
			row.Verb, row.State, row.Fence, row.FenceRequest, row.Workdir = "hire", registry.StateIdle, completeNudgeFence(), defaultHireRequest(), &lane
			row.BaseCommit = gitOutputForHarvest(t, opts.RepoRoot, "rev-parse", "HEAD")
			if err := registry.Create(opts.RegistryRoot, row); err != nil {
				t.Fatal(err)
			}
			l := &fakeLauncher{seat: "gemini"}
			opts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
				return l, row.ModelRequested, "", nil
			}
			_, err := Nudge(context.Background(), row.EngagementID, "more", opts)
			var refused *NudgeNotStartedError
			if got := errors.As(err, &refused) && refused.Code == "worktree_changed"; got != (name != "none") {
				t.Fatalf("nudge = %v", err)
			}
		})
	}
}

func TestHostileRepositoryPlantedAfterPreviewNeverRunsInLand(t *testing.T) {
	for _, kind := range []string{"new", "staged", "deep", "pointer", "nested-pointer"} {
		for _, step := range []string{"before apply", "archive_completed"} {
			t.Run(kind+"/"+step, func(t *testing.T) {
				repo := gitTestRepo(t)
				tr := hostilerepo.New(t)
				opts, res, _ := hireWithPlant(t, repo, func(string, *driver.Engagement) {})
				id := res.Voices[0].EngagementID
				lane := filepath.Join(opts.WorktreeRoot, id)
				preview, err := PreviewHireLand(context.Background(), opts, id, HireLandOptions{})
				if err != nil {
					t.Fatal(err)
				}
				planted := false
				plant := func() { planted = true; tr.Plant(lane, kind); tr.Live(lane, kind) }
				lo := HireLandOptions{crashAfter: func(at string) error {
					if at == step {
						plant()
					}
					return nil
				}}
				if step == "before apply" {
					plant()
				}
				receipt, err := ApplyHireLand(context.Background(), opts, id, preview.PreviewID, lo)
				t.Logf("apply: %+v %v", receipt, err)
				if !planted {
					t.Fatal("nothing was planted")
				}
				tr.Quiet("land --apply")
				if kind != "pointer" {
					if _, err := os.Stat(filepath.Join(lane, "nest", "a.txt")); err != nil {
						t.Fatalf("land lost the nested repository: %v", err)
					}
				}
			})
		}
	}
}

func TestHireAnswerFileMustBeTheSeatsOwn(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("outside text"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, link := range map[string]func(old, new string) error{"symlink": os.Symlink, "hard link": os.Link} {
		t.Run(name, func(t *testing.T) {
			opts, res, _ := hireWithPlant(t, gitTestRepo(t), func(lane string, e *driver.Engagement) {
				answer := artifactPath(lane, e.EngagementID)
				if err := os.Remove(answer); err != nil {
					t.Error(err)
				}
				if err := link(secret, answer); err != nil {
					t.Error(err)
				}
			})
			env := res.Voices[0].Envelope
			if env.Status != envelope.StatusError || env.Response != nil || !strings.Contains(env.Error.Message, "peer reads only a plain file") {
				t.Fatalf("status=%s response=%+v error=%+v", env.Status, env.Response, env.Error)
			}
			_ = filepath.WalkDir(opts.BlobRoot, func(p string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					if data, _ := os.ReadFile(p); strings.Contains(string(data), "outside text") {
						t.Errorf("%s holds the outside file", p)
					}
				}
				return nil
			})
		})
	}
}

type followingLauncher struct {
	*fakeLauncher
	plant func(lane string)
}

func (l followingLauncher) Resume(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	l.plant(*e.Workdir)
	return l.fakeLauncher.Resume(ctx, e, brief)
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return gitOutputForHarvest(t, dir, append([]string{"-c", "protocol.file.allow=always", "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
}

func TestAFollowUpUsesTheRepositoryThatMadeTheHire(t *testing.T) {
	const missing = "1111111111111111111111111111111111111111"
	for from, open := range map[string]func(*testing.T, string) string{
		"checkout": func(_ *testing.T, repo string) string { return repo },
		"linked worktree": func(t *testing.T, repo string) string {
			mine := filepath.Join(t.TempDir(), "mine")
			git(t, repo, "worktree", "add", "-q", "--detach", mine)
			return mine
		},
		"submodule": func(t *testing.T, repo string) string {
			super := gitTestRepo(t)
			git(t, super, "submodule", "add", "-q", repo, "sub")
			return filepath.Join(super, "sub")
		},
	} {
		t.Run(from, func(t *testing.T) {
			opts, top := testNudgeOptions(t.TempDir()), t.TempDir()
			opts.RepoRoot = open(t, gitTestRepo(t))
			lane, fake, ran := filepath.Join(top, "lane"), filepath.Join(top, "tmp", "fake"), filepath.Join(top, "ran")
			git(t, opts.RepoRoot, "worktree", "add", "-q", "--detach", lane)
			want, err := filepath.EvalSymlinks(git(t, lane, "rev-parse", "--path-format=absolute", "--git-common-dir"))
			if err != nil {
				t.Fatal(err)
			}
			id := "session"
			row := nudgeTestRow("eng_followed", "codex", &registry.ContinuationRef{Kind: "session", ID: &id, Scope: envelope.ScopeAnySession}, nil)
			row.Verb, row.State, row.Fence, row.FenceRequest, row.Workdir = "hire", registry.StateIdle, completeNudgeFence(), defaultHireRequest(), &lane
			row.BaseCommit = git(t, opts.RepoRoot, "rev-parse", "HEAD")
			if err := registry.Create(opts.RegistryRoot, row); err != nil {
				t.Fatal(err)
			}
			started := false
			l := followingLauncher{&fakeLauncher{seat: "codex", resumeEnv: successEnvelope(t)}, func(dir string) {
				started = true
				git(t, top, "init", "-q", "--bare", fake)
				for key, value := range map[string]string{"core.repositoryformatversion": "1", "extensions.partialClone": "origin", "remote.origin.promisor": "true", "remote.origin.url": fake, "remote.origin.uploadpack": "echo x > '" + ran + "'; false"} {
					git(t, top, "--git-dir", fake, "config", key, value)
				}
				admin := filepath.Join(fake, "worktrees", "x")
				if err := errors.Join(os.MkdirAll(admin, 0o755), os.WriteFile(filepath.Join(admin, "gitdir"), []byte(filepath.Join(dir, ".git")+"\n"), 0o644), os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+admin+"\n"), 0o644)); err != nil {
					t.Fatal(err)
				}
				if got := jobplaces.GitCommonDir(dir); got != want {
					t.Errorf("peer opened %q, want %q", got, want)
				}
				jobplaces.ModuleFolders(t.TempDir(), dir, missing)
				seatfile.ExcludeFromGit(dir, "/planted/", "a test")
			}}
			opts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
				return l, row.ModelRequested, "", nil
			}
			if _, err := Nudge(context.Background(), row.EngagementID, "more", opts); err != nil || !started {
				t.Fatalf("started = %t, err = %v", started, err)
			}
			if _, err := os.Stat(ran); err == nil {
				t.Error("peer's Git ran the program that the fake repository names")
			}
			if text, _ := os.ReadFile(filepath.Join(fake, "info", "exclude")); strings.Contains(string(text), "/planted/") {
				t.Error("peer wrote to the fake repository")
			}
			_ = exec.Command("git", "--git-dir="+fake, "ls-tree", missing).Run()
			if _, err := os.Stat(ran); err != nil {
				t.Error("plain Git did not run the program either, so this test proves nothing")
			}
		})
	}
}

func TestAHireUsesTheRepositoryThatMadeIt(t *testing.T) {
	repo, got := gitTestRepo(t), ""
	hireWithPlant(t, repo, func(lane string, _ *driver.Engagement) {
		if err := os.WriteFile(filepath.Join(lane, ".git"), []byte("gitdir: "+t.TempDir()+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		got = jobplaces.GitCommonDir(lane)
	})
	if want, err := filepath.EvalSymlinks(filepath.Join(repo, ".git")); err != nil || got != want {
		t.Errorf("peer opened %q, want %q, err %v", got, want, err)
	}
}
