package seatstore

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

type clock struct{ at time.Time }

func testStore(t *testing.T) (*Store, *clock) {
	t.Helper()
	root := t.TempDir()
	c := &clock{at: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	s := &Store{
		Root:      filepath.Join(root, "peerrobots", "seats"),
		PathsFile: filepath.Join(root, "config", "seat-paths.json"),
		Now:       func() time.Time { return c.at },
	}
	t.Cleanup(func() {
		for _, seat := range Seats {
			dirs, _ := os.ReadDir(s.seatDir(seat))
			for _, d := range dirs {
				_ = removeEntry(filepath.Join(s.seatDir(seat), d.Name()))
			}
		}
	})
	return s, c
}

func writeFile(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func keep(t *testing.T, s *Store, seat, body, version string) Entry {
	t.Helper()
	st, err := s.Stage(seat, Source{File: writeFile(t, filepath.Join(t.TempDir(), PathName(seat)), body)})
	if err != nil {
		t.Fatal(err)
	}
	e, err := st.Keep(version)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Discard(); err != nil {
		t.Fatal(err)
	}
	return e
}

func selected(t *testing.T, s *Store, seat string) string {
	t.Helper()
	e, ok, err := s.Current(seat)
	if err != nil || !ok {
		t.Fatalf("Current(%s) = %v, %v", seat, ok, err)
	}
	return e.Version
}

func overwrite(t *testing.T, e Entry, name, body string) {
	t.Helper()
	unfreeze(t, e)
	if err := os.WriteFile(filepath.Join(e.Tree(), name), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestKeepSelectsACopyThatSurvivesTheOriginal(t *testing.T) {
	s, _ := testStore(t)
	src := writeFile(t, filepath.Join(t.TempDir(), "codex"), "one")
	st, err := s.Stage("codex", Source{File: src})
	if err != nil {
		t.Fatal(err)
	}
	e, err := st.Keep("1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("updated"), 0o755); err != nil {
		t.Fatal(err)
	}
	paths, err := seatpaths.Read(s.PathsFile)
	if err != nil || paths["codex"] != e.CommandPath() {
		t.Fatalf("seat-paths.json = %v, %v", paths, err)
	}
	got, ok, err := CheckSelected(paths["codex"])
	if err != nil || !ok || got.Version != "1.0.0" {
		t.Fatalf("CheckSelected = %+v, %v, %v", got, ok, err)
	}
}

func TestUpdaterWritesArePreventedOnDarwinAndDetectedElsewhere(t *testing.T) {
	attacks := map[string]func(path string) error{
		"truncate": func(p string) error { return os.WriteFile(p, []byte("new"), 0o755) },
		"unlink":   os.Remove,
		"rename over": func(p string) error {
			tmp := filepath.Join(filepath.Dir(filepath.Dir(p)), "new")
			if err := os.WriteFile(tmp, []byte("new"), 0o755); err != nil {
				return err
			}
			return os.Rename(tmp, p)
		},
	}
	for name, attack := range attacks {
		t.Run(name, func(t *testing.T) {
			s, _ := testStore(t)
			e := keep(t, s, "gemini", "one", "1.0.0")
			err := attack(e.CommandPath())
			if Preventive() && err == nil {
				t.Fatal("the write succeeded on a platform where the freeze is meant to stop it")
			}
			_, _, check := CheckSelected(e.CommandPath())
			if err == nil && !errors.Is(check, ErrChanged) {
				t.Fatalf("the change went unnoticed: %v", check)
			}
			if err != nil && check != nil {
				t.Fatalf("a refused write still damaged the copy: %v", check)
			}
		})
	}
}

func TestEveryKindOfChangeIsRefused(t *testing.T) {
	cases := map[string]func(t *testing.T, e Entry){
		"content": func(t *testing.T, e Entry) { overwrite(t, e, "codex", "two") },
		"added":   func(t *testing.T, e Entry) { overwrite(t, e, "extra", "x") },
		"entry rewritten to match": func(t *testing.T, e Entry) {
			overwrite(t, e, "codex", "two")
			e.Files = map[string]string{"codex": "00"}
			if err := writeJSON(filepath.Join(e.Dir(), entryFile), e); err != nil {
				t.Fatal(err)
			}
		},
		"linked away": func(t *testing.T, e Entry) {
			if runtime.GOOS == "windows" {
				t.Skip("links need a privilege on Windows")
			}
			unfreeze(t, e)
			other := writeFile(t, filepath.Join(t.TempDir(), "codex"), "one")
			if err := errors.Join(os.Remove(e.CommandPath()), os.Symlink(other, e.CommandPath())); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			s, _ := testStore(t)
			e := keep(t, s, "codex", "one", "1.0.0")
			if _, _, err := CheckSelected(e.CommandPath()); err != nil {
				t.Fatalf("control: an untouched copy was refused: %v", err)
			}
			change(t, e)
			if _, ok, err := CheckSelected(e.CommandPath()); !ok || !errors.Is(err, ErrChanged) {
				t.Fatalf("CheckSelected = %v, %v; want ErrChanged", ok, err)
			}
		})
	}
}

func TestKeepRefusesACopyThatChangedWhileItsVersionWasRead(t *testing.T) {
	s, _ := testStore(t)
	st, err := s.Stage("codex", Source{File: writeFile(t, filepath.Join(t.TempDir(), "codex"), "one")})
	if err != nil {
		t.Fatal(err)
	}
	overwrite(t, st.Entry, "codex", "two")
	if _, err := st.Keep("1.0.0"); !errors.Is(err, ErrChanged) {
		t.Fatalf("Keep = %v, want ErrChanged", err)
	}
	if err := st.Discard(); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Current("codex"); ok {
		t.Fatal("a refused copy was selected")
	}
}

func TestStoringTheSameBytesAgainRepairsADamagedCopy(t *testing.T) {
	s, _ := testStore(t)
	first := keep(t, s, "codex", "one", "1.0.0")
	if again := keep(t, s, "codex", "one", "1.0.0"); again.ID != first.ID {
		t.Fatal("the same bytes got two ids")
	}
	overwrite(t, first, "codex", "two")
	if e := keep(t, s, "codex", "one", "1.0.0"); e.Verify() != nil {
		t.Fatalf("not repaired: %v", e.Verify())
	}
	if entries, _, _ := s.List("codex"); len(entries) != 1 {
		t.Fatalf("%d entries, want 1", len(entries))
	}
}

func TestRollbackTogglesBetweenTheLastTwo(t *testing.T) {
	s, _ := testStore(t)
	one := keep(t, s, "codex", "one", "1.0.0")
	if _, _, err := s.Rollback("codex", ""); !errors.Is(err, ErrNoPrevious) {
		t.Fatalf("Rollback with one copy = %v", err)
	}
	keep(t, s, "codex", "two", "2.0.0")
	three := keep(t, s, "codex", "three", "3.0.0")
	for _, want := range []string{"2.0.0", "3.0.0"} {
		if _, _, err := s.Rollback("codex", ""); err != nil {
			t.Fatal(err)
		}
		if got := selected(t, s, "codex"); got != want {
			t.Fatalf("selected %s, want %s", got, want)
		}
	}
	if _, _, err := s.Rollback("codex", one.ID[:10]); err != nil || selected(t, s, "codex") != "1.0.0" {
		t.Fatalf("Rollback to an id = %v", err)
	}
	overwrite(t, three, "codex", "changed")
	if _, _, err := s.Rollback("codex", three.ID); !errors.Is(err, ErrChanged) || selected(t, s, "codex") != "1.0.0" {
		t.Fatalf("Rollback to a damaged copy = %v", err)
	}
}

func TestReleasePutsBackTheRecordedPath(t *testing.T) {
	s, _ := testStore(t)
	outside := filepath.Join(t.TempDir(), "codex")
	if err := seatpaths.Write(s.PathsFile, map[string]string{"codex": outside, "claude": "/bin/claude"}); err != nil {
		t.Fatal(err)
	}
	keep(t, s, "codex", "one", "1.0.0")
	keep(t, s, "codex", "two", "2.0.0")
	if ok, err := s.Release("codex"); !ok || err != nil {
		t.Fatalf("Release = %v, %v", ok, err)
	}
	paths, _ := seatpaths.Read(s.PathsFile)
	if paths["codex"] != outside || paths["claude"] != "/bin/claude" {
		t.Fatalf("paths = %v", paths)
	}
	if ok, err := s.Release("codex"); ok || err != nil {
		t.Fatalf("second Release = %v, %v", ok, err)
	}
}

func TestGCKeepsWhatIsInUseOrRecent(t *testing.T) {
	s, c := testStore(t)
	for i, body := range []string{"one", "two", "three"} {
		keep(t, s, "codex", body, string(rune('1'+i))+".0.0")
		c.at = c.at.Add(time.Hour)
	}
	if got, err := s.GC(false); err != nil || len(got) != 0 {
		t.Fatalf("GC removed a copy replaced an hour ago: %v, %v", got, err)
	}
	c.at = c.at.Add(48 * time.Hour)
	dry, err := s.GC(true)
	if err != nil || len(dry) != 1 || dry[0].Version != "1.0.0" || dry[0].Bytes == 0 {
		t.Fatalf("dry run = %+v, %v", dry, err)
	}
	if entries, _, _ := s.List("codex"); len(entries) != 3 {
		t.Fatal("a dry run deleted something")
	}
	if got, err := s.GC(false); err != nil || len(got) != 1 {
		t.Fatalf("GC = %+v, %v", got, err)
	}
	if _, _, err := s.Rollback("codex", ""); err != nil || selected(t, s, "codex") != "2.0.0" {
		t.Fatalf("GC removed the rollback copy: %v", err)
	}
	if _, err := s.Release("codex"); err != nil {
		t.Fatal(err)
	}
	c.at = c.at.Add(48 * time.Hour)
	if got, err := s.GC(false); err != nil || len(got) != 2 {
		t.Fatalf("GC after release = %+v, %v", got, err)
	}
}

func TestGCStopsWhenItCannotTellWhatIsSelected(t *testing.T) {
	s, c := testStore(t)
	keep(t, s, "codex", "one", "1.0.0")
	c.at = c.at.Add(48 * time.Hour)
	writeFile(t, s.PathsFile, "{")
	if got, err := s.GC(false); err == nil || len(got) != 0 {
		t.Fatalf("GC = %+v, %v; want an error and nothing removed", got, err)
	}
}

func TestPackageCopyKeepsTheNodeAndDropsBinLinks(t *testing.T) {
	s, _ := testStore(t)
	pkg := t.TempDir()
	writeFile(t, filepath.Join(pkg, "index.js"), "#!/usr/bin/env node\n")
	writeFile(t, filepath.Join(pkg, "lib", "a.js"), "a")
	writeFile(t, filepath.Join(pkg, "lib", ".bin", "tool"), "x")
	node := writeFile(t, filepath.Join(t.TempDir(), "node"), "node")
	src := Source{Dir: pkg, Command: "index.js", Node: node}
	st, err := s.Stage("copilot", src)
	if err != nil {
		t.Fatal(err)
	}
	e, err := st.Keep("1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Files) != 3 || e.Files["lib/a.js"] == "" || e.Files[e.Node] == "" {
		t.Fatalf("files = %v", e.Files)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Symlink(node, filepath.Join(pkg, "lib", "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stage("copilot", src); err == nil {
		t.Fatal("a package with a link out of it was stored")
	}
	dirs, _ := os.ReadDir(s.seatDir("copilot"))
	if len(dirs) != 2 {
		t.Fatalf("a refused copy was left behind: %v", dirs)
	}
}

func unfreeze(t *testing.T, e Entry) {
	t.Helper()
	err := filepath.WalkDir(e.Tree(), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := agyfreeze.Unfreeze(p); err != nil {
			return err
		}
		return os.Chmod(p, 0o755)
	})
	if err != nil {
		t.Fatal(err)
	}
}
