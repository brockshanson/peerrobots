package seatstore

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

func movedStore(t *testing.T) (s, old *Store, c *clock) {
	t.Helper()
	old, c = testStore(t)
	s, _ = testStore(t)
	s.OldCodex, s.PathsFile, s.Now = old.Root, old.PathsFile, old.Now
	return s, old, c
}

func versions(t *testing.T, s *Store) (got string) {
	t.Helper()
	entries, damaged, err := s.List("codex")
	if err != nil || len(damaged) != 0 {
		t.Fatalf("damaged %v, %v", damaged, err)
	}
	for _, e := range entries {
		got += e.Version
	}
	return got
}

func TestACodexCopyInTheOldPlaceIsStillTheFallback(t *testing.T) {
	s, old, _ := movedStore(t)
	passed(t, old, "1")
	if got := keptVersion(t, s, "2"); got != "1" {
		t.Errorf("before anything is saved in the new place: %q", got)
	}
	passed(t, s, "2")
	if got := keptVersion(t, s, "2"); got != "1" {
		t.Errorf("when the new place has only the program that failed: %q", got)
	}
	if got := keptVersion(t, s, "3"); got != "2" {
		t.Errorf("the new place comes first: %q", got)
	}
	if _, err := s.Kept("claude", "install 2"); err != ErrNoKept {
		t.Errorf("another agent used Codex's old place: %v", err)
	}
}

func TestCollectingClearsTheOldPlaceOnceItIsNotNeeded(t *testing.T) {
	s, old, c := movedStore(t)
	passed(t, old, "1")
	c.at = c.at.Add(time.Hour)
	passed(t, old, "2")
	if removed, err := s.GC(false); len(removed) != 0 || err != nil {
		t.Fatalf("nothing is saved in the new place yet: removed %v, %v", removed, err)
	}
	passed(t, s, "2")
	if removed, err := s.GC(true); len(removed) != 1 || removed[0].Version != "2" || err != nil || versions(t, old) != "21" {
		t.Fatalf("dry run: %v, %v; left %q", removed, err, versions(t, old))
	}
	if removed, err := s.GC(false); len(removed) != 1 || err != nil || versions(t, old) != "1" {
		t.Fatalf("the same copy twice: removed %v, %v; left %q", removed, err, versions(t, old))
	}
	c.at = c.at.Add(KeptFor)
	if _, err := s.GC(false); err != nil || versions(t, old) != "" || versions(t, s) != "2" {
		t.Errorf("after 14 days: %v; old %q, new %q", err, versions(t, old), versions(t, s))
	}
}

func TestAReplacementDateMissingInTheOldPlaceIsTheMove(t *testing.T) {
	s, old, c := movedStore(t)
	passed(t, old, "1")
	c.at = c.at.Add(60 * 24 * time.Hour)
	passed(t, s, "2")
	if removed, err := s.GC(false); len(removed) != 0 || err != nil {
		t.Fatalf("on the day of the move: removed %v, %v", removed, err)
	}
	c.at = c.at.Add(KeptFor)
	if removed, err := s.GC(false); len(removed) != 1 || err != nil {
		t.Errorf("14 days later: removed %v, %v", removed, err)
	}
}

func TestCollectingLeavesAChosenCopyAndOtherAgentsInTheOldPlace(t *testing.T) {
	s, old, c := movedStore(t)
	chosen := keep(t, old, "codex", "program 1", "1")
	other := keep(t, old, "claude", "claude", "1")
	if err := old.KeepPassed("codex", "install 1", "1", Source{File: chosen.CommandPath()}); err != nil {
		t.Fatal(err)
	}
	passed(t, s, "1")
	c.at = c.at.Add(60 * 24 * time.Hour)
	paths, err := seatpaths.Read(s.PathsFile)
	if err != nil {
		t.Fatal(err)
	}
	delete(paths, PathName("claude"))
	if err := seatpaths.Write(s.PathsFile, paths); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GC(false); err != nil {
		t.Fatal(err)
	}
	for _, e := range []Entry{chosen, other} {
		if err := e.Verify(); err != nil {
			t.Errorf("%s: %v", e.Seat, err)
		}
	}
}

func TestADamagedNewCopyKeepsTheOldOne(t *testing.T) {
	s, old, _ := movedStore(t)
	passed(t, old, "1")
	passed(t, s, "1")
	entries, _, err := s.List("codex")
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	if err := removeEntry(entries[0].Tree()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GC(false); err != nil || versions(t, old) != "1" {
		t.Errorf("%v; left %q", err, versions(t, old))
	}
}

func TestTheOldPlaceIsNamedOnce(t *testing.T) {
	s, old, _ := movedStore(t)
	if got := s.LeftBehind("codex"); got != "" {
		t.Errorf("nothing was saved there: %s", got)
	}
	passed(t, old, "1")
	claude := Source{File: writeFile(t, filepath.Join(t.TempDir(), "claude"), "claude")}
	if err := old.KeepPassed("claude", "install 1", "1", claude); err != nil {
		t.Fatal(err)
	}
	if got := s.LeftBehind("codex"); got != filepath.Join(old.Root, "codex") {
		t.Errorf("got %q", got)
	}
	if got := s.LeftBehind("claude"); got != "" {
		t.Errorf("another agent: %s", got)
	}
	passed(t, s, "1")
	if got := s.LeftBehind("codex"); got != "" {
		t.Errorf("named again: %s", got)
	}
}

func TestOnlyADataFolderOfYourOwnHasAnOldPlace(t *testing.T) {
	env := map[string]string{"HOME": t.TempDir()}
	getenv := func(name string) string { return env[name] }
	usual, err := Open(getenv)
	if err != nil || usual.OldCodex != "" {
		t.Fatalf("without XDG_DATA_HOME: %q, %v", usual.OldCodex, err)
	}
	env["XDG_DATA_HOME"] = t.TempDir()
	if s, err := Open(getenv); err != nil || s.OldCodex != usual.Root || s.Root == usual.Root {
		t.Errorf("with it: %+v, %v; the usual place is %s", s, err, usual.Root)
	}
	if _, err := os.Stat(usual.Root); !os.IsNotExist(err) {
		t.Errorf("looking created %s: %v", usual.Root, err)
	}
}

func TestTheUsualPlaceReachedAnotherWayIsNotAnOldPlace(t *testing.T) {
	s, old, _ := movedStore(t)
	passed(t, old, "1")
	if err := os.MkdirAll(filepath.Dir(s.Root), 0o700); err != nil {
		t.Fatal(err)
	}
	roots := []string{old.Root}
	if err := os.Symlink(old.Root, s.Root); err == nil {
		roots = append(roots, s.Root)
	}
	for _, root := range roots {
		same := &Store{Root: root, OldCodex: old.Root, PathsFile: s.PathsFile, Now: s.Now}
		if removed, err := same.GC(false); len(removed) != 0 || err != nil || versions(t, old) != "1" {
			t.Errorf("%s: removed %v, %v", root, removed, err)
		}
	}
}
