package codex

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentTrustRestores(t *testing.T) {
	const workers = 3
	const changed = "model = \"updated\"\n"
	project := func(dir string, i int) string { return filepath.Join(dir, fmt.Sprintf("project%d", i)) }
	proctest.Run(t, workers, func(dir string) {
		for i := range workers {
			if err := os.Mkdir(project(dir, i), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("model = \"before\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		g, err := newTrustGuard(p.Dir, project(p.Dir, p.Index))
		if err != nil {
			t.Fatal(err)
		}
		p.Barrier()
		if p.Index == 0 {
			text := changed
			for i := range workers {
				text += "[projects." + tomlBasicString(project(p.Dir, i)) + "]\ntrust_level = \"trusted\"\n"
			}
			if err := os.WriteFile(g.path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		p.Barrier()
		if reverted, err := g.restore(); err != nil || len(reverted) != 1 || reverted[0] != project(p.Dir, p.Index) {
			t.Fatalf("reverted %v: %v", reverted, err)
		}
		if data, err := fsutil.ReadFile(g.path); err != nil || strings.Contains(string(data), tomlBasicString(project(p.Dir, p.Index))) {
			t.Fatalf("own grant remained: %s %v", data, err)
		}
	}, func(dir string) {
		if data, err := os.ReadFile(filepath.Join(dir, "config.toml")); err != nil || string(data) != changed {
			t.Fatalf("expected only the unrelated edit, got %q: %v", data, err)
		}
	})
}

func TestTrustRestoreWaitsForAnotherRun(t *testing.T) {
	dir := t.TempDir()
	mine, other := filepath.Join(dir, "mine"), filepath.Join(dir, "other")
	entry := func(project string) string {
		return "[projects." + tomlBasicString(project) + "]\ntrust_level = \"trusted\"\n"
	}
	const before, after = "model = \"before\"\n", "model = \"after\"\n"
	config := filepath.Join(dir, "config.toml")
	write := func(text string) {
		t.Helper()
		if err := fsutil.WriteFile(config, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(before)
	g, err := newTrustGuard(dir, mine)
	if err != nil {
		t.Fatal(err)
	}
	write(before + entry(mine) + entry(other))
	unlock, err := lockfile.Acquire(config+".peer.lock", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := g.restore()
		done <- err
	}()
	time.Sleep(500 * time.Millisecond)
	write(after + entry(mine))
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got, err := fsutil.ReadFile(config); err != nil || string(got) != after {
		t.Fatalf("lost what the other run wrote: %q %v", got, err)
	}
}

func TestConcurrentSplitHomes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the split home uses Unix symlinks")
	}
	const count = 3
	proctest.Run(t, count, func(dir string) {
		home := filepath.Join(dir, "input")
		if err := os.Mkdir(home, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{environmentsFile, "AGENTS.md"} {
			if err := os.WriteFile(filepath.Join(home, name), []byte(name), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}, func(p *proctest.Process) {
		s := &splitRun{root: filepath.Join(p.Dir, fmt.Sprint(p.Index))}
		if err := os.Mkdir(s.root, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := s.codexHome(filepath.Join(p.Dir, "input")); err != nil {
			t.Fatal(err)
		}
		if _, err := plant(filepath.Join(s.root, "planted")); err != nil {
			t.Fatal(err)
		}
		a := spot{allowed: filepath.Join(s.root, "allowed")}
		if err := a.plantAllowed(); err != nil {
			t.Fatal(err)
		}
		p.Barrier()
		for i := range count {
			root := filepath.Join(p.Dir, fmt.Sprint(i))
			for file, want := range map[string]string{
				"home/AGENTS.md": "AGENTS.md", "planted/auth.json": plantedText + "\n", "planted/image.png": plantedImage,
				"allowed/edit": plantedText + "\n", "allowed/delete": plantedText + "\n", "allowed/image.png": plantedImage,
			} {
				if b, err := os.ReadFile(filepath.Join(root, file)); err != nil || string(b) != want {
					t.Fatalf("copy %d file %s: %v", i, file, err)
				}
			}
			if _, err := os.Lstat(filepath.Join(root, "home", environmentsFile)); !os.IsNotExist(err) {
				t.Fatalf("copy %d inherited environments", i)
			}
			if info, err := os.Stat(filepath.Join(root, "home", "sessions")); err != nil || !info.IsDir() {
				t.Fatalf("copy %d sessions: %v", i, err)
			}
		}
	}, nil)
}
