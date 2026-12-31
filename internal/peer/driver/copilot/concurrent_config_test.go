package copilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentScopedConfig(t *testing.T) {
	raw := []byte("{\"loggedInUsers\":[{\"login\":\"example\"}],\"unrelated\":true}")
	want := scopedLoginConfig(raw)
	proctest.Run(t, 3, func(dir string) {
		source := filepath.Join(dir, "input.json")
		if err := os.WriteFile(source, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := authorLoginConfig(source, filepath.Join(dir, "config.json")); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		target := filepath.Join(p.Dir, "config.json")
		for range 24 {
			p.Barrier()
			if err := reauthorLoginConfig(filepath.Join(p.Dir, "input.json"), target); err != nil {
				t.Fatal(err)
			}
			if data, err := fsutil.ReadFile(target); err != nil || !bytes.Equal(data, want) {
				t.Fatalf("invalid scoped copy %q: %v", data, err)
			}
		}
	}, func(dir string) {
		if files, err := os.ReadDir(dir); err != nil || len(files) != 2 {
			t.Fatalf("files after restore: %v, %v", files, err)
		}
	})
}

func TestConcurrentSignInCleanup(t *testing.T) {
	const before = "{\"loggedInUsers\":[],\"authTokens\":{}}"
	const after = "{\"loggedInUsers\":[]}"
	const rounds = 24
	proctest.Run(t, 3, func(dir string) {
		for i := range rounds {
			root := filepath.Join(dir, fmt.Sprint(i))
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "config.json"), []byte(before), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}, func(p *proctest.Process) {
		for i := range rounds {
			root := filepath.Join(p.Dir, fmt.Sprint(i))
			p.Barrier()
			if p.Index != 0 {
				dropSignInCopy(&scopedHome{root: root}, io.Discard)
			}
			for range 20 {
				data, err := fsutil.ReadFile(filepath.Join(root, "config.json"))
				if err != nil || (string(data) != before && string(data) != after) {
					t.Fatalf("partial cleanup %q: %v", data, err)
				}
			}
		}
	}, func(dir string) {
		for i := range rounds {
			if data, err := os.ReadFile(filepath.Join(dir, fmt.Sprint(i), "config.json")); err != nil || string(data) != after {
				t.Fatalf("final config %q: %v", data, err)
			}
		}
	})
}

func TestConcurrentSweepAndResume(t *testing.T) {
	raw := []byte("{\"lastLoggedInUser\":{\"host\":\"example.invalid\",\"login\":\"test\"},\"authTokens\":{\"example.invalid:test\":null}}")
	session := func(dir string) string { return filepath.Join(dir, "sessions", "eng_copy") }
	proctest.Run(t, 2, func(dir string) {
		for _, root := range []string{filepath.Join(dir, ".copilot"), session(dir)} {
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "config.json"), raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(session(dir), "peer-owner.pid"), []byte("123456789"), 0o600); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		root := session(p.Dir)
		if p.Index == 0 {
			DropStoppedSignIns(filepath.Dir(root), func(pid int) bool {
				if pid != 123456789 {
					return true
				}
				p.Barrier()
				p.Barrier()
				return false
			})
		} else {
			p.Barrier()
			d := &Driver{cfg: Config{RealHome: p.Dir}}
			if err := d.restoreVendorConfig(root); err != nil {
				t.Fatal(err)
			}
			p.Barrier()
		}
		p.Barrier()
		if data, err := fsutil.ReadFile(filepath.Join(root, "config.json")); err != nil || !bytes.Equal(data, scopedLoginConfig(raw)) {
			t.Fatalf("sweep changed the resumed session: %v", err)
		}
	}, nil)
}

func TestConcurrentScopedSettings(t *testing.T) {
	d := New(Config{Platform: "darwin", Hidden: hide("/fixture")})
	write := func(dir string) {
		if err := d.writeSandboxPolicy(&scopedHome{root: dir}, "", &driver.Engagement{}); err != nil {
			t.Fatal(err)
		}
	}
	proctest.Run(t, 3, write, func(p *proctest.Process) {
		path := filepath.Join(p.Dir, "settings.json")
		want, err := fsutil.ReadFile(path)
		if err != nil || len(want) == 0 {
			t.Fatalf("policy baseline: %v", err)
		}
		p.Barrier()
		for round := range 32 {
			if p.Index != 0 {
				write(p.Dir)
			}
			for range 12 {
				raw, err := fsutil.ReadFile(path)
				if err != nil || !bytes.Equal(raw, want) {
					t.Fatalf("round %d: %d bytes, want %d: %v", round, len(raw), len(want), err)
				}
			}
		}
	}, nil)
}

func TestConcurrentSearchSettings(t *testing.T) {
	proctest.Run(t, 3, nil, func(p *proctest.Process) {
		d, home := searchJob(t, "darwin", false)
		home.root = p.Dir
		path := searchConfig(home)
		for round := range 30 {
			p.Barrier()
			var stop func()
			if round%3 == p.Index {
				var err error
				_, stop, err = d.startSearch(t.Context(), home)
				if err != nil {
					t.Fatal(err)
				}
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				data, err := fsutil.ReadFile(path)
				if os.IsNotExist(err) && time.Now().Before(deadline) {
					continue
				}
				if err != nil || !json.Valid(data) || !bytes.Contains(data, []byte(searchHost)) {
					t.Fatalf("round %d: incomplete search settings (%d bytes): %v", round, len(data), err)
				}
				break
			}
			p.Barrier()
			if stop != nil {
				stop()
			}
			p.Barrier()
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("round %d: search settings survived cleanup: %v", round, err)
			}
		}
	}, nil)
}

func TestConcurrentJobConfig(t *testing.T) {
	const fields = `{"loggedInUsers":[{}],"lastLoggedInUser":{"host":"example.invalid","login":"sample"}`
	const after = fields + "}"
	const before = fields + `,"authTokens":{"example.invalid:sample":"fixture"}}`
	const rounds = 18
	proctest.Run(t, 3, func(dir string) {
		for i := range rounds {
			home := filepath.Join(dir, fmt.Sprint(i))
			if err := os.Mkdir(home, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(before), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, ownDirs[0]), []byte("stop before program lookup"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}, func(p *proctest.Process) {
		for i := range rounds {
			root := filepath.Join(p.Dir, fmt.Sprint(i))
			path := filepath.Join(root, "config.json")
			p.Barrier()
			if p.Index == i%3 {
				f := &jobFence{}
				_, err := f.prepare(t.Context(), jobPlan{home: &scopedHome{root: root}})
				f.close()
				var e *os.PathError
				if !errors.As(err, &e) || e.Path != filepath.Join(root, ownDirs[0]) {
					t.Fatalf("expected planned stop at first job directory: %v", err)
				}
			} else {
				for range 45 {
					b, err := fsutil.ReadFile(path)
					if err != nil || (string(b) != before && string(b) != after) {
						t.Fatalf("round %d: incomplete job config (%d bytes): %v", i, len(b), err)
					}
				}
			}
			p.Barrier()
			if b, err := fsutil.ReadFile(path); err != nil || string(b) != after {
				t.Fatalf("round %d: did not finish job config: %v", i, err)
			}
		}
	}, nil)
}

func TestConcurrentSessionBinaries(t *testing.T) {
	const count = 3
	id := func(i int) string { return fmt.Sprintf("eng_job%d", i) }
	proctest.Run(t, count, func(dir string) {
		for _, name := range []string{"git", "inert.exe"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}, func(p *proctest.Process) {
		old := symlinkFn
		symlinkFn = func(string, string) error { return os.ErrPermission }
		defer func() { symlinkFn = old }()
		source := filepath.Join(p.Dir, "inert.exe")
		root := filepath.Join(p.Dir, "sessions")
		d := New(Config{RealHome: testHome(t), SessionRoot: root, Binary: source, Platform: "windows", Runner: &fakeRunner{}})
		home, err := d.prepareHome(id(p.Index))
		if err != nil {
			t.Fatal(err)
		}
		defer home.Close()
		if err := linkOrCopy("windows", source, filepath.Join(home.binDir, "node")); err != nil {
			t.Fatal(err)
		}
		if err := writeGitWithoutToken(home.binDir, p.Dir); err != nil {
			t.Fatal(err)
		}
		p.Barrier()
		for i := range count {
			bin := filepath.Join(root, id(i), "bin")
			for _, name := range []string{"copilot.exe", "node"} {
				if b, err := os.ReadFile(filepath.Join(bin, name)); err != nil || string(b) != "fixture" {
					t.Fatalf("%s: %v", name, err)
				}
			}
			if b, err := os.ReadFile(filepath.Join(bin, "git")); err != nil || !bytes.Contains(b, []byte("unset "+tokenVar)) {
				t.Fatalf("git wrapper: %v", err)
			}
		}
		p.Barrier()
	}, func(dir string) {
		if left, err := os.ReadDir(filepath.Join(dir, "sessions")); err != nil || len(left) != 0 {
			t.Fatalf("sessions left: %v, %v", left, err)
		}
	})
}
