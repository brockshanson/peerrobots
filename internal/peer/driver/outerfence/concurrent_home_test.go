package outerfence

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentHomeClaims(t *testing.T) {
	proctest.Run(t, 3, func(dir string) {
		if err := ClaimHome(dir); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		alive := func(int) bool { return true }
		for range 40 {
			if p.Index == 0 {
				for range 8 {
					EachStaleHome(filepath.Dir(p.Dir), filepath.Base(p.Dir), alive, func(dir string) {
						t.Fatalf("a live home was reported stale: %s", dir)
					})
				}
			} else if err := ClaimHome(p.Dir); err != nil {
				t.Fatal(err)
			}
		}
	}, func(dir string) {
		data, err := os.ReadFile(filepath.Join(dir, ownerPIDFile))
		if err != nil {
			t.Fatal(err)
		}
		if pid, err := strconv.Atoi(string(data)); err != nil || pid <= 0 || pid == os.Getpid() {
			t.Fatalf("bad final owner %q: %v", data, err)
		}
		found := false
		EachStaleHome(filepath.Dir(dir), filepath.Base(dir), func(int) bool { return false }, func(path string) {
			found = path == dir
		})
		if !found {
			t.Fatal("did not recognize a stopped owner")
		}
	})
}

func TestConcurrentScopedHomes(t *testing.T) {
	proctest.Run(t, 3, nil, func(p *proctest.Process) {
		alive := func(int) bool { return true }
		home, err := NewScopedHomeAt(p.Dir, "job-", alive)
		if err != nil {
			t.Fatal(err)
		}
		defer home.Close()
		p.Barrier()
		SweepStaleHomes(p.Dir, "job-", alive)
		if entries, err := os.ReadDir(p.Dir); err != nil || len(entries) != 3 {
			t.Fatalf("expected three live homes, got %d: %v", len(entries), err)
		}
		if b, err := os.ReadFile(filepath.Join(home.Root, ownerPIDFile)); err != nil || string(b) != strconv.Itoa(os.Getpid()) {
			t.Fatalf("owner %q: %v", b, err)
		}
		p.Barrier()
	}, func(dir string) {
		if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Fatalf("homes left behind: %v %v", files, err)
		}
	})
}

func TestConcurrentPrivateJobFiles(t *testing.T) {
	proctest.Run(t, 3, nil, func(p *proctest.Process) {
		home, err := NewScopedHomeAt(p.Dir, "job-", func(int) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		defer home.Close()
		dir := home.Root
		if _, err := MaterializeDarwinProfile(dir); err != nil {
			t.Fatal(err)
		}
		if _, err := MaterializeDarwinJobProfile(dir, JobPaths{Readable: []string{dir}}); err != nil {
			t.Fatal(err)
		}
		if _, err := (CodexMain{}).Wrap(dir); err != nil {
			t.Fatal(err)
		}
		wrap, err := NoFence(dir, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := StayLocal(wrap); err != nil {
			t.Fatal(err)
		}
		q := QuickCheck{Results: filepath.Join(p.Dir, "checks")}
		if _, err := q.steps(dir, dir, false); err != nil || !q.resultsWork() {
			t.Fatalf("result probe: %v", err)
		}
		refuse := func(string, string) error { return os.ErrPermission }
		method, err := LinkOrCopyWith(filepath.Join(dir, "planted"), filepath.Join(dir, "copy"),
			LinkOperations{Symlink: refuse, Hardlink: refuse})
		if err != nil || method != LinkCopy {
			t.Fatalf("staging: %s, %v", method, err)
		}
		p.Barrier()
		homes, err := filepath.Glob(filepath.Join(p.Dir, "job-*"))
		if err != nil || len(homes) != 3 {
			t.Fatalf("homes: %d, %v", len(homes), err)
		}
		for _, path := range homes {
			read := func(name string) []byte {
				b, err := os.ReadFile(filepath.Join(path, name))
				if err != nil || len(b) == 0 {
					t.Fatalf("read %s: %v", name, err)
				}
				return b
			}
			if !bytes.Equal(read("gemini_outer_fs.sb"), darwinProfile) ||
				!DarwinJobProfileMatches(filepath.Join(path, "gemini_job.sb"), JobPaths{Readable: []string{path}}) ||
				!bytes.Equal(read("codex_main.sb"), codexMainProfile) ||
				!bytes.Equal(read("local-none.sb"), append(read("none.sb"), stayLocalRules...)) ||
				!bytes.Equal(read("planted"), read("copy")) {
				t.Fatalf("mixed files in %s", path)
			}
		}
		p.Barrier()
	}, func(dir string) {
		if files, err := os.ReadDir(filepath.Join(dir, "checks")); err != nil || len(files) != 0 {
			t.Fatalf("temporary result checks: %v, %v", files, err)
		}
	})
}
