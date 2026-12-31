package seatstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

const (
	KeptFor   = 14 * 24 * time.Hour
	keptFile  = "kept.json"
	keptCount = 2
)

var ErrNoKept = errors.New("there is no earlier copy that passed")

type keptCopy struct {
	ID         string    `json:"id"`
	Install    string    `json:"install"`
	ReplacedAt time.Time `json:"replaced_at,omitzero"`
}

func (s *Store) kept(seat string) (copies []keptCopy, err error) {
	raw, err := fsutil.ReadFile(filepath.Join(s.seatDir(seat), keptFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &copies)
	}
	if err != nil {
		return nil, fmt.Errorf("read the kept copies of %s: %w", seat, err)
	}
	return copies, nil
}

func (s *Store) KeepPassed(seat, install, version string, src Source) error {
	if install == "" {
		return errors.New("a kept copy needs the program's identity")
	}
	if copies, err := s.kept(seat); err != nil {
		return err
	} else if len(copies) > 0 && copies[0].Install == install && copies[0].ReplacedAt.IsZero() {
		if _, err := Load(filepath.Join(s.seatDir(seat), copies[0].ID)); err == nil {
			return nil
		}
	}
	var staged *Staged
	if _, stored := seatpaths.ParseStorePath(src.path()); !stored {
		st, err := s.Stage(seat, src)
		if err != nil {
			return err
		}
		staged = st
		defer func() { _ = staged.Discard() }()
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	copies, err := s.kept(seat)
	if err != nil {
		return err
	}
	var e Entry
	if staged != nil {
		e, err = staged.save(version)
	} else {
		e, _, err = ForPath(src.path())
	}
	if err != nil {
		return err
	}
	copies = slices.DeleteFunc(copies, func(c keptCopy) bool { return c.ID == e.ID || c.Install == install })
	s.markReplaced(copies, install)
	return s.writeKept(seat, append([]keptCopy{{ID: e.ID, Install: install}}, copies...))
}

func (s *Store) Seen(seat, install string) error {
	copies, err := s.kept(seat)
	if err != nil || !s.markReplaced(copies, install) {
		return err
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	copies, err = s.kept(seat)
	if err != nil || !s.markReplaced(copies, install) {
		return err
	}
	return s.writeKept(seat, copies)
}

func (s *Store) markReplaced(copies []keptCopy, install string) (changed bool) {
	for i := range copies {
		if copies[i].ReplacedAt.IsZero() && copies[i].Install != install {
			copies[i].ReplacedAt, changed = s.now(), true
		}
	}
	return changed
}

func (s *Store) writeKept(seat string, copies []keptCopy) error {
	dropped := copies[min(keptCount, len(copies)):]
	copies = copies[:len(copies)-len(dropped)]
	if err := writeJSON(filepath.Join(s.seatDir(seat), keptFile), copies); err != nil || len(dropped) == 0 {
		return err
	}
	paths, err := seatpaths.Read(s.PathsFile)
	if err != nil {
		return err
	}
	wanted, err := s.wanted(seat, paths)
	if err != nil {
		return err
	}
	for _, c := range dropped {
		if !wanted[c.ID] {
			err = errors.Join(err, removeEntry(filepath.Join(s.seatDir(seat), c.ID)))
		}
	}
	return err
}

func (c keptCopy) usable(now time.Time) bool {
	age := now.Sub(c.ReplacedAt)
	return c.ReplacedAt.IsZero() || (age >= 0 && age < KeptFor)
}

func (s *Store) Kept(seat, failed string) (Entry, error) {
	e, err := s.keptHere(seat, failed)
	if !errors.Is(err, ErrNoKept) {
		return e, err
	}
	if old := s.oldCodex(seat); old != nil {
		return old.Kept(seat, failed)
	}
	return Entry{}, ErrNoKept
}

func (s *Store) keptHere(seat, failed string) (Entry, error) {
	if _, err := os.Stat(filepath.Join(s.seatDir(seat), keptFile)); errors.Is(err, os.ErrNotExist) {
		return Entry{}, ErrNoKept
	}
	unlock, err := s.lock()
	if err != nil {
		return Entry{}, err
	}
	defer unlock()
	copies, err := s.kept(seat)
	if err != nil {
		return Entry{}, err
	}
	for _, c := range copies {
		if c.Install == failed || !c.usable(s.now()) {
			continue
		}
		if e, err := Load(filepath.Join(s.seatDir(seat), c.ID)); err == nil {
			return e, nil
		}
	}
	return Entry{}, ErrNoKept
}
