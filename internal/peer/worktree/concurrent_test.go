package worktree

import (
	"compress/gzip"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

const concurrentID = "eng_concurrent"

func concurrentLane(t *testing.T, dir string) {
	t.Helper()
	repo := filepath.Join(dir, "repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "init", "-q", "-b", "main")
	writeTestFile(t, filepath.Join(repo, "file"), "base\n")
	gitRun(t, repo, "add", "file")
	gitRun(t, repo, "commit", "-q", "-m", "initial")
	path, err := Create(t.Context(), repo, dir, concurrentID, BranchName("codex", concurrentID), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if !samePlace(recordedRepository(path), filepath.Join(repo, ".git")) {
		t.Fatal("fixture did not record its repository")
	}
}

func TestConcurrentRepositoryRecord(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	proctest.Run(t, 3, func(dir string) { concurrentLane(t, dir) }, func(p *proctest.Process) {
		path := filepath.Join(p.Dir, concurrentID)
		common := filepath.Join(p.Dir, "repo", ".git")
		for range 40 {
			if p.Index != 0 {
				Remember(path)
			}
			for range 4 {
				if got := recordedRepository(path); !samePlace(got, common) {
					t.Fatalf("repository %q, want %q", got, common)
				}
			}
		}
	}, nil)
}

func TestConcurrentArchives(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, kind := range []string{"contained", "bundle"} {
		t.Run(kind, func(t *testing.T) {
			const workers = 3
			proctest.Run(t, workers, func(dir string) {
				concurrentLane(t, dir)
				if kind == "bundle" {
					commitInTestWorktree(t, filepath.Join(dir, concurrentID), "unique")
				}
			}, func(p *proctest.Process) {
				repo := filepath.Join(p.Dir, "repo")
				archive, err := DoIn(t.Context(), repo, filepath.Join(p.Dir, concurrentID), BranchName("codex", concurrentID), filepath.Join(p.Dir, "archive"), concurrentID)
				if err != nil {
					t.Fatal(err)
				}
				if (archive.BundlePath != "") != (kind == "bundle") {
					t.Fatalf("unexpected archive type: %+v", archive)
				}
				for range 2 {
					m, err := VerifyArchiveManifest(t.Context(), repo, archive.ManifestPath)
					if err != nil || m.TarSHA256 != archive.TarSHA256 || m.Tip != archive.ArchivedTip {
						t.Fatalf("archive changed: %+v, %v", m, err)
					}
					p.Barrier()
				}
			}, func(dir string) {
				root := filepath.Join(dir, "archive")
				files, err := os.ReadDir(root)
				if err != nil {
					t.Fatal(err)
				}
				want := 2 * workers
				if kind == "bundle" {
					want += workers
				}
				if len(files) != want {
					t.Fatalf("expected %d archive files for %d writers, got %v", want, workers, files)
				}
				manifests, err := filepath.Glob(filepath.Join(root, concurrentID+"-*.manifest.json"))
				if err != nil || len(manifests) != workers {
					t.Fatalf("manifests: %v, %v", manifests, err)
				}
				for _, path := range manifests {
					if _, err := VerifyArchiveManifest(t.Context(), filepath.Join(dir, "repo"), path); err != nil {
						t.Fatal(err)
					}
				}
			})
		})
	}
}

func TestArchiveReservationAtSameInstant(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	reserve := func() string {
		t.Helper()
		stem, err := reserveArchive(dir, concurrentID, now)
		if err != nil {
			t.Fatal(err)
		}
		return stem
	}
	first, second := reserve(), reserve()
	writeTestFile(t, first+".manifest.json", "finished")
	if err := os.Remove(first + ".partial"); err != nil {
		t.Fatal(err)
	}
	third := reserve()
	if first == second || first == third || second == third {
		t.Fatalf("reused a reserved or completed archive: %s %s %s", first, second, third)
	}
}

func TestConcurrentArchivePublication(t *testing.T) {
	const noiseSize = 16 << 20
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	proctest.Run(t, 3, func(dir string) {
		concurrentLane(t, dir)
		lane := filepath.Join(dir, concurrentID)
		commitInTestWorktree(t, lane, "unique")
		noise := make([]byte, noiseSize)
		_, _ = rand.Read(noise)
		writeTestFile(t, filepath.Join(lane, "work"), string(noise))
	}, func(p *proctest.Process) {
		root := filepath.Join(p.Dir, "archive")
		if p.Index == 0 {
			if _, err := DoIn(t.Context(), filepath.Join(p.Dir, "repo"), filepath.Join(p.Dir, concurrentID), BranchName("codex", concurrentID), root, concurrentID); err != nil {
				t.Fatal(err)
			}
			return
		}
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			files, err := filepath.Glob(filepath.Join(root, "*.tar.gz"))
			if err != nil {
				t.Fatal(err)
			}
			if len(files) == 0 {
				continue
			}
			f, err := os.Open(files[0])
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			gz, err := gzip.NewReader(f)
			if err != nil {
				t.Fatalf("visible tarball: %v", err)
			}
			defer gz.Close()
			if n, err := io.Copy(io.Discard, gz); err != nil || n < noiseSize {
				t.Fatalf("visible tarball: %d bytes, %v", n, err)
			}
			return
		}
		t.Fatal("no archive was published")
	}, nil)
}
