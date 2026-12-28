package seatstore

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func passed(t *testing.T, s *Store, version string) {
	t.Helper()
	src := Source{File: writeFile(t, filepath.Join(t.TempDir(), "codex"), "program "+version)}
	if err := s.KeepPassed("codex", "install "+version, version, src); err != nil {
		t.Fatal(err)
	}
}

func keptVersion(t *testing.T, s *Store, failed string) string {
	t.Helper()
	e, err := s.Kept("codex", "install "+failed)
	if errors.Is(err, ErrNoKept) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Verify(); err != nil {
		t.Fatal(err)
	}
	return e.Version
}

func TestAKeptCopyLastsFourteenDaysFromTheFirstDifferentProgram(t *testing.T) {
	s, c := testStore(t)
	const day = 24 * time.Hour
	passed(t, s, "1")
	if _, ok, err := s.Current("codex"); ok || err != nil {
		t.Fatalf("a kept copy was selected: %v %v", ok, err)
	}
	if got := keptVersion(t, s, "1"); got != "" {
		t.Errorf("the program that failed is offered again: %q", got)
	}
	c.at = c.at.Add(30 * day)
	if got := keptVersion(t, s, "2"); got != "1" {
		t.Errorf("a copy that nothing replaced: %q", got)
	}
	for range 13 {
		if err := s.Seen("codex", "install 2"); err != nil {
			t.Fatal(err)
		}
		c.at = c.at.Add(day)
	}
	if got := keptVersion(t, s, "2"); got != "1" {
		t.Errorf("day 13: %q", got)
	}
	if err := s.Seen("codex", "install 3"); err != nil {
		t.Fatal(err)
	}
	c.at = c.at.Add(2 * day)
	if got := keptVersion(t, s, "3"); got != "" {
		t.Errorf("day 15: %q", got)
	}
	c.at = c.at.Add(-40 * day)
	if got := keptVersion(t, s, "3"); got != "" {
		t.Errorf("a clock set back: %q", got)
	}
}

func TestAtMostTwoCopiesAreKept(t *testing.T) {
	s, _ := testStore(t)
	for _, version := range []string{"1", "2", "2", "3"} {
		passed(t, s, version)
	}
	entries, damaged, err := s.List("codex")
	if len(entries) != 2 || len(damaged) != 0 || err != nil {
		t.Fatalf("%d copies, damaged %v, %v", len(entries), damaged, err)
	}
	if got := keptVersion(t, s, "4"); got != "3" {
		t.Errorf("the newest copy: %q", got)
	}
	if got := keptVersion(t, s, "3"); got != "2" {
		t.Errorf("the one before it: %q", got)
	}
	passed(t, s, "2")
	if got := keptVersion(t, s, "3"); got != "2" {
		t.Errorf("a program that came back: %q", got)
	}
}

func TestCollectingLeavesKeptCopiesUntilTheyRunOut(t *testing.T) {
	s, c := testStore(t)
	passed(t, s, "1")
	if err := s.Seen("codex", "install 2"); err != nil {
		t.Fatal(err)
	}
	c.at = c.at.Add(13 * 24 * time.Hour)
	if removed, err := s.GC(false); len(removed) != 0 || err != nil {
		t.Fatalf("day 13: removed %v, %v", removed, err)
	}
	c.at = c.at.Add(2 * 24 * time.Hour)
	if removed, err := s.GC(false); len(removed) != 1 || err != nil {
		t.Fatalf("day 15: removed %v, %v", removed, err)
	}
	passed(t, s, "1")
	if got := keptVersion(t, s, "2"); got != "1" {
		t.Errorf("a copy that was collected is not kept again: %q", got)
	}
}

func TestKeepingNeverRemovesASelectedCopy(t *testing.T) {
	s, _ := testStore(t)
	chosen := keep(t, s, "codex", "program 1", "1")
	if err := s.KeepPassed("codex", "install 1", "1", Source{File: chosen.CommandPath()}); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"2", "3", "4"} {
		passed(t, s, version)
	}
	if got := selected(t, s, "codex"); got != "1" {
		t.Errorf("selected %q", got)
	}
	if err := chosen.Verify(); err != nil {
		t.Error(err)
	}
}

func TestAnUnreadableListOfKeptCopiesIsAnError(t *testing.T) {
	s, _ := testStore(t)
	passed(t, s, "1")
	if err := os.WriteFile(filepath.Join(s.seatDir("codex"), keptFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Kept("codex", ""); err == nil || errors.Is(err, ErrNoKept) {
		t.Errorf("Kept: %v", err)
	}
	if _, err := s.GC(false); err == nil {
		t.Error("collecting went ahead without knowing what is kept")
	}
	if err := s.KeepPassed("codex", "", "2", Source{}); err == nil {
		t.Error("a copy was kept without an identity")
	}
}
