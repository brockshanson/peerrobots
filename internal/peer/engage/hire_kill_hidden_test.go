package engage

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

func TestRemoveVoiceWorktreeRefusesHiddenTrackedBytes(t *testing.T) {
	for _, flag := range []string{"--skip-worktree", "--assume-unchanged"} {
		for _, route := range []string{"existing_archive_replay", "post_archive_hook"} {
			t.Run(flag+"/"+route, func(t *testing.T) {
				opts, err := normalizeHireOptions(testHireOpts(t, gitTestRepo(t)), true)
				if err != nil {
					t.Fatal(err)
				}
				parentID := mintTestParent(t, opts, "bead-1", 1)
				voice := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateError)
				row, err := registry.Load(opts.RegistryRoot, voice)
				if err != nil {
					t.Fatal(err)
				}
				path := *row.Workdir
				commitInWorktree(t, path, "tracked.txt")
				hide := func() {
					gitOutputForHarvest(t, path, "update-index", flag, "tracked.txt")
					if err := os.WriteFile(filepath.Join(path, "tracked.txt"), []byte("hidden bytes\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				if route == "existing_archive_replay" {
					stray := filepath.Join(path, "stray.txt")
					if err := os.WriteFile(stray, []byte("dirt\n"), 0o644); err != nil {
						t.Fatal(err)
					}
					first, err := removeVoiceWorktree(context.Background(), opts, voice)
					if err != nil || first.Removed || !first.PreservedDirty || first.ArchivedAt == nil {
						t.Fatalf("first attempt = %+v %v", first, err)
					}
					if err := os.Remove(stray); err != nil {
						t.Fatal(err)
					}
					hide()
				} else {
					killRemoveHook = func(id string) {
						if id == voice {
							hide()
						}
					}
					t.Cleanup(func() { killRemoveHook = nil })
				}
				result, err := removeVoiceWorktree(context.Background(), opts, voice)
				if err != nil || result.Removed || !result.PreservedDirty {
					t.Fatalf("removal = %+v %v", result, err)
				}
				if data, err := os.ReadFile(filepath.Join(path, "tracked.txt")); err != nil || string(data) != "hidden bytes\n" {
					t.Fatalf("hidden tracked bytes lost: %q %v", data, err)
				}
			})
		}
	}
}

func TestExistingKillArchiveRequiresAVerifiedManifest(t *testing.T) {
	opts, err := normalizeHireOptions(testHireOpts(t, gitTestRepo(t)), true)
	if err != nil {
		t.Fatal(err)
	}
	parentID := mintTestParent(t, opts, "bead-1", 1)
	voice := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateError)
	row, err := registry.Load(opts.RegistryRoot, voice)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := worktree.DoIn(context.Background(), opts.RepoRoot, *row.Workdir, worktree.BranchName("codex", voice), opts.ArchiveRoot, voice)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := existingKillArchive(context.Background(), opts, voice); err != nil || !found {
		t.Fatalf("a complete archive was not reused: found=%v err=%v", found, err)
	}
	if err := os.WriteFile(archive.ManifestPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, found, err := existingKillArchive(context.Background(), opts, voice); err != nil || found {
		t.Fatalf("an empty manifest was treated as a completed archive: found=%v err=%v", found, err)
	}
}

func TestRemoveVoiceWorktreeRefusesARepositoryWithGrafts(t *testing.T) {
	opts, err := normalizeHireOptions(testHireOpts(t, gitTestRepo(t)), true)
	if err != nil {
		t.Fatal(err)
	}
	parentID := mintTestParent(t, opts, "bead-1", 1)
	voice := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateError)
	row, err := registry.Load(opts.RegistryRoot, voice)
	if err != nil {
		t.Fatal(err)
	}
	grafts := gitOutputForHarvest(t, opts.RepoRoot, "rev-parse", "--path-format=absolute", "--git-path", "info/grafts")
	if err := os.MkdirAll(filepath.Dir(grafts), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(grafts, []byte("\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if result, err := removeVoiceWorktree(context.Background(), opts, voice); err == nil || result.Removed {
		t.Fatalf("kill removed a worktree in a repository with grafts: %+v %v", result, err)
	}
	if _, err := os.Stat(*row.Workdir); err != nil {
		t.Fatalf("worktree removed: %v", err)
	}
}
