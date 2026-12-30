package seatstore

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

const oldCodexSeat = "codex"

func OldCodexRoot(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if !filepath.IsAbs(getenv("XDG_DATA_HOME")) {
		return ""
	}
	root, err := seatpaths.StoreRoot(func(name string) string {
		if name == "XDG_DATA_HOME" {
			return ""
		}
		return getenv(name)
	}, nil)
	if err != nil {
		return ""
	}
	return root
}

func (s *Store) oldCodex(seat string) *Store {
	if seat != oldCodexSeat || s.OldCodex == "" {
		return nil
	}
	old := &Store{Root: s.OldCodex, PathsFile: s.PathsFile, Now: s.Now}
	if _, err := os.Stat(filepath.Join(old.seatDir(seat), keptFile)); err != nil {
		return nil
	}
	there, err := os.Stat(old.seatDir(seat))
	if err != nil {
		return nil
	}
	if here, err := os.Stat(s.seatDir(seat)); err == nil && os.SameFile(here, there) || err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return old
}

func (s *Store) LeftBehind(seat string) string {
	old := s.oldCodex(seat)
	if old == nil {
		return ""
	}
	if _, err := os.Stat(filepath.Join(s.seatDir(seat), keptFile)); !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	return old.seatDir(seat)
}

func (s *Store) sweepOldCodex(paths map[string]string, dryRun bool) ([]Garbage, error) {
	old := s.oldCodex(oldCodexSeat)
	if old == nil {
		return nil, nil
	}
	saved, err := s.kept(oldCodexSeat)
	if err != nil {
		return nil, err
	}
	var since time.Time
	saved = slices.DeleteFunc(saved, func(c keptCopy) bool {
		e, err := Load(filepath.Join(s.seatDir(oldCodexSeat), c.ID))
		if err != nil || e.Verify() != nil {
			return true
		}
		if since.IsZero() || e.AddedAt.Before(since) {
			since = e.AddedAt
		}
		return false
	})
	unlock, err := old.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	copies, err := old.kept(oldCodexSeat)
	if err != nil {
		return nil, err
	}
	copies = slices.DeleteFunc(copies, func(c keptCopy) bool {
		return slices.ContainsFunc(saved, func(now keptCopy) bool { return now.ID == c.ID })
	})
	for i, c := range copies {
		if c.ReplacedAt.IsZero() {
			copies[i].ReplacedAt = since
		}
	}
	keep, err := old.wantedWith(copies, oldCodexSeat, paths)
	if err != nil {
		return nil, err
	}
	return old.sweep(oldCodexSeat, keep, dryRun)
}
