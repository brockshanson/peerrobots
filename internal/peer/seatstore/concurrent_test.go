package seatstore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func sharedStore(dir string) *Store {
	return &Store{Root: filepath.Join(dir, "peerrobots", "seats"), PathsFile: filepath.Join(dir, "config", "seat-paths.json")}
}

func prepareSharedStore(t *testing.T, dir string) *Store {
	t.Helper()
	s := sharedStore(dir)
	t.Cleanup(func() {
		if err := removeEntry(s.Root); err != nil {
			t.Error(err)
		}
	})
	return s
}

func TestConcurrentKeepAndCollection(t *testing.T) {
	proctest.Run(t, 2, func(dir string) {
		s := prepareSharedStore(t, dir)
		keep(t, s, "codex", "program", "1")
		if released, err := s.Release("codex"); err != nil || !released {
			t.Fatalf("release: %t, %v", released, err)
		}
	}, func(p *proctest.Process) {
		s := sharedStore(p.Dir)
		if p.Index == 0 {
			paused := false
			s.Now = func() time.Time {
				if !paused {
					paused = true
					p.Barrier()
					time.Sleep(50 * time.Millisecond)
				}
				return time.Now().Add(2 * keepUnselected)
			}
			if removed, err := s.GC(false); err != nil || len(removed) != 1 {
				t.Fatalf("expected collection of a released entry: %v %v", removed, err)
			}
		} else {
			entries, _, err := s.List("codex")
			if err != nil || len(entries) != 1 {
				t.Fatalf("seed: %v %v", entries, err)
			}
			p.Barrier()
			err = s.KeepPassed("codex", "known", "1", Source{File: entries[0].CommandPath()})
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if err == nil && keptVersion(t, s, "other") != "1" {
				t.Fatal("successful keep points to a collected copy")
			}
		}
	}, func(dir string) {
		if copies, err := sharedStore(dir).kept("codex"); err != nil || len(copies) != 0 {
			t.Fatalf("dangling copies after collection: %v, %v", copies, err)
		}
	})
}

func TestConcurrentKeptCopies(t *testing.T) {
	proctest.Run(t, 3, func(dir string) {
		s := prepareSharedStore(t, dir)
		passed(t, s, "seed")
	}, func(p *proctest.Process) {
		s := sharedStore(p.Dir)
		for i := range 16 {
			p.Barrier()
			if p.Index == 0 {
				if _, err := s.GC(false); err != nil {
					t.Fatal(err)
				}
				if err := s.Seen("codex", "another"); err != nil {
					t.Fatal(err)
				}
			} else {
				passed(t, s, fmt.Sprintf("%d-%d", i, p.Index))
			}
			p.Barrier()
			copies, err := s.kept("codex")
			if err != nil || len(copies) != 2 || copies[0].ID == copies[1].ID {
				t.Fatalf("kept: %v, %v", copies, err)
			}
			want := map[string]bool{fmt.Sprintf("install %d-1", i): true, fmt.Sprintf("install %d-2", i): true}
			for _, c := range copies {
				if !want[c.Install] {
					t.Fatalf("unexpected kept copy %q in round %d", c.Install, i)
				}
				delete(want, c.Install)
				e, err := Load(filepath.Join(s.seatDir("codex"), c.ID))
				if err != nil || e.Verify() != nil || c.Install != "install "+e.Version {
					t.Fatalf("invalid kept copy %s: %v", c.Install, err)
				}
			}
		}
	}, nil)
}

func TestConcurrentKeptLookup(t *testing.T) {
	proctest.Run(t, 2, func(dir string) {
		s := prepareSharedStore(t, dir)
		passed(t, s, "first")
		passed(t, s, "second")
	}, func(p *proctest.Process) {
		s := sharedStore(p.Dir)
		if p.Index == 1 {
			p.Barrier()
			passed(t, s, "third")
			passed(t, s, "fourth")
			return
		}
		paused := false
		s.Now = func() time.Time {
			if !paused {
				paused = true
				p.Barrier()
				time.Sleep(75 * time.Millisecond)
			}
			return time.Now()
		}
		if e, err := s.Kept("codex", "other"); err != nil || e.Version == "" {
			t.Fatalf("two usable copies throughout, lookup returned %q: %v", e.Version, err)
		}
	}, func(dir string) {
		if v := keptVersion(t, sharedStore(dir), "other"); v != "fourth" {
			t.Fatalf("latest copy %q", v)
		}
	})
}

func TestConcurrentSeatHistory(t *testing.T) {
	const workers, rounds = 3, 5
	proctest.Run(t, workers, func(dir string) { prepareSharedStore(t, dir) }, func(p *proctest.Process) {
		s := sharedStore(p.Dir)
		for i := range rounds {
			v := fmt.Sprintf("%d-%d", p.Index, i)
			p.Barrier()
			keep(t, s, "codex", "program "+v, v)
			if e, ok, err := s.Current("codex"); err != nil || !ok || e.Verify() != nil {
				t.Fatalf("unreadable selection %q: %v", e.ID, err)
			}
			if h, err := s.history("codex"); err != nil || len(h.Selected) < i*workers+1 {
				t.Fatalf("history %d: %+v %v", i, h, err)
			}
		}
	}, func(dir string) {
		s := sharedStore(dir)
		h, err := s.history("codex")
		if err != nil || len(h.Selected) != workers*rounds {
			t.Fatalf("history: %+v %v", h, err)
		}
		seen := map[string]bool{}
		for _, sel := range h.Selected {
			e, err := Load(filepath.Join(s.seatDir("codex"), sel.ID))
			if err != nil || e.Verify() != nil || seen[e.Version] {
				t.Fatalf("missing or duplicate %q: %v", e.Version, err)
			}
			seen[e.Version] = true
		}
		if e, ok, err := s.Current("codex"); err != nil || !ok || e.ID != h.last() {
			t.Fatalf("last entry %s, current %s: %v", h.last(), e.ID, err)
		}
	})
}
