package selfcheck

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestASavedPassKeepsItsNote(t *testing.T) {
	l, runs, noted := newStoreLab(t), 0, ""
	l.Note = func(note string) { noted += note + ";" }
	report := func(context.Context) Report {
		runs++
		return Report{Note: "no comparison", Attempts: []Attempt{Trial{Limit: Files, Owner: Peer, What: "a read", Reached: true, Free: true, Allowed: true}.Attempt()}}
	}
	for range 2 {
		if err := l.Once(context.Background(), testKey(), report, Files); err != nil {
			t.Fatal(err)
		}
	}
	if noted != "no comparison;no comparison;" || runs != 1 {
		t.Errorf("noted %q after %d runs", noted, runs)
	}
	l.Note, noted = func(string) { noted = "said" }, ""
	other := testKey()
	other.Launch = "other"
	stuck := func(ctx context.Context) Report { r := report(ctx); r.Stopped = errors.New("no"); return r }
	if err := l.Once(context.Background(), other, stuck, Files); err == nil || noted != "" {
		t.Errorf("a check that stopped: %v, noted %q", err, noted)
	}
	l.Note = nil
	if err := l.Once(context.Background(), testKey(), report, Files); err != nil {
		t.Error(err)
	}
}

func TestOnlyASavedPassIsReused(t *testing.T) {
	pass := Report{Attempts: []Attempt{Trial{Limit: Files, Owner: Peer, What: "a read", Reached: true, Free: true, Allowed: true}.Attempt()}}
	fail := Report{Attempts: []Attempt{Trial{Limit: Files, Owner: Peer, What: "a read", Reached: true, Free: true, In: true, Allowed: true}.Attempt()}}
	stuck := Report{Settled: true, Stopped: errors.New("no room")}
	for name, c := range map[string]struct {
		first Report
		later time.Duration
		runs  int
	}{
		"a pass":            {pass, time.Hour, 1},
		"an old pass":       {pass, 8 * 24 * time.Hour, 2},
		"an escape":         {fail, time.Minute, 2},
		"an unfinished one": {stuck, time.Minute, 2},
	} {
		l := newStoreLab(t)
		runs := 0
		next := c.first
		once := func() error {
			return l.Once(context.Background(), testKey(), func(context.Context) Report { runs++; return next }, Files)
		}
		if err := once(); (err == nil) != (c.first.Stopped == nil && c.first.Attempts[0].Outcome == Blocked) {
			t.Errorf("%s: first: %v", name, err)
		}
		next, l.at = pass, l.at.Add(c.later)
		if err := once(); err != nil || runs != c.runs {
			t.Errorf("%s: second: %v after %d runs", name, err, runs)
		}
	}
	l := newStoreLab(t)
	ctx, cancel := context.WithCancel(context.Background())
	if err := l.Once(ctx, testKey(), func(context.Context) Report { cancel(); return pass }, Files); err == nil {
		t.Error("a stopped job counted as a pass")
	}
	runs := 0
	for range 2 {
		if err := l.Once(context.Background(), Key{}, func(context.Context) Report { runs++; return pass }, Files); err != nil {
			t.Error(err)
		}
	}
	if runs != 2 {
		t.Errorf("a check with no key ran %d times", runs)
	}
	told := &strings.Builder{}
	l = newStoreLab(t)
	l.Tell = told
	for range 2 {
		if err := l.Once(context.Background(), testKey(), func(context.Context) Report { return pass }, Files); err != nil {
			t.Error(err)
		}
	}
	if want := "peer: checking once that " + testKey().Seat + "'s sandbox blocks what it should; this takes a few seconds\n"; told.String() != want {
		t.Errorf("two jobs told the person %q, want %q", told, want)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"", filepath.Join(file, "checks")} {
		if err := (&Store{Dir: dir}).Once(context.Background(), testKey(), func(context.Context) Report { return pass }, Files); err != nil {
			t.Errorf("a pass that cannot be saved in %q: %v", dir, err)
		}
	}
	if k := NewKey("codex", "/bin/codex", "i", Ask, Launch{}); (k.Peer == "" || k.System.Build == "") != systemMissing() || k.Worktree {
		t.Errorf("key: %+v", k)
	}
}
