package selfcheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

const (
	savedSchema  = 1
	resultMaxAge = 7 * 24 * time.Hour
	retryAfter   = time.Hour
	lockPoll     = 20 * time.Millisecond
	savedSuffix  = ".json"
)

type Store struct {
	Dir  string
	Now  func() time.Time
	Tell io.Writer
	Note func(string)
}

type Result struct {
	Finding
	CheckedAt time.Time
	Reused    bool
	NotSaved  error
}

type saved struct {
	Schema    int       `json:"schema"`
	Key       Key       `json:"key"`
	Verdict   Verdict   `json:"verdict"`
	Limit     Limit     `json:"limit,omitempty"`
	Problem   string    `json:"problem,omitempty"`
	Note      string    `json:"note,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

func OpenStore(getenv func(string) string) (*Store, error) {
	seats, err := seatpaths.StoreRoot(getenv, nil)
	if err != nil {
		return nil, fmt.Errorf("find the folder for saved checks: %w", err)
	}
	return &Store{Dir: filepath.Join(filepath.Dir(seats), "checks")}, nil
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Store) Check(ctx context.Context, key Key, fresh bool, check func(context.Context) Finding) (Result, error) {
	run := func(notSaved error) (Result, error) {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		r := Result{NotSaved: notSaved}
		r.Finding = check(ctx)
		r.CheckedAt = s.now().UTC().Truncate(time.Second)
		return r, ctx.Err()
	}
	name, err := key.name()
	if err != nil {
		return run(err)
	}
	if !fresh {
		if r, ok := s.load(name); ok {
			return r, nil
		}
	}
	unlock, err := s.lock(ctx, name)
	if err == nil {
		defer unlock()
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err != nil {
		return run(err)
	}
	if !fresh {
		if r, ok := s.load(name); ok {
			return r, nil
		}
	}
	r, err := run(nil)
	if err == nil {
		r.NotSaved = s.save(name, key, r)
	}
	return r, err
}

func (s *Store) load(name string) (Result, bool) {
	path := filepath.Join(s.Dir, name+savedSuffix)
	if !private(s.Dir) || !private(path) {
		return Result{}, false
	}
	raw, err := fsutil.ReadFile(path)
	if err != nil {
		return Result{}, false
	}
	var r saved
	if json.Unmarshal(raw, &r) != nil || r.Schema != savedSchema {
		return Result{}, false
	}
	if of, err := r.Key.name(); err != nil || of != name {
		return Result{}, false
	}
	limit := resultMaxAge
	if r.Verdict == CantFinish {
		limit = retryAfter
	}
	if age := s.now().Sub(r.CheckedAt); age < 0 || age >= limit {
		return Result{}, false
	}
	return Result{Finding: Finding{Verdict: r.Verdict, Limit: r.Limit, Problem: r.Problem, Note: r.Note}, CheckedAt: r.CheckedAt, Reused: true}, true
}

func private(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && (info.IsDir() || info.Mode().IsRegular()) && (runtime.GOOS == "windows" || info.Mode().Perm()&0o077 == 0)
}

func (s *Store) save(name string, key Key, r Result) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("save a check's result: %w", err)
		}
	}()
	raw, err := json.MarshalIndent(saved{savedSchema, key, r.Verdict, r.Limit, r.Problem, r.Note, r.CheckedAt}, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(s.Dir, "."+name[:8]+"-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(append(raw, '\n'))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := fsutil.RenameReplace(f.Name(), filepath.Join(s.Dir, name+savedSuffix)); err != nil {
		return err
	}
	s.prune()
	return nil
}

func (s *Store) prune() {
	entries, _ := os.ReadDir(s.Dir)
	for _, e := range entries {
		name, saved := strings.CutSuffix(e.Name(), savedSuffix)
		if !saved || e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil || s.now().Sub(info.ModTime()) <= resultMaxAge {
			continue
		}
		// We already hold another key's lock. Never wait for a refresh, or prune its replacement.
		unlock, err := lockfile.Acquire(filepath.Join(s.Dir, name+".lock"), 0)
		if err != nil {
			continue
		}
		path := filepath.Join(s.Dir, e.Name())
		if current, err := os.Lstat(path); err == nil && s.now().Sub(current.ModTime()) > resultMaxAge {
			_ = os.Remove(path)
		}
		unlock()
	}
}

func (s *Store) lock(ctx context.Context, name string) (func(), error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("save a check's result: %w", err)
	}
	if !private(s.Dir) {
		return nil, fmt.Errorf("save a check's result: other accounts can open %s", s.Dir)
	}
	f, err := os.OpenFile(filepath.Join(s.Dir, name+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("save a check's result: %w", err)
	}
	for {
		ok, err := lockfile.TryLock(f)
		if ok {
			return func() { lockfile.Unlock(f); _ = f.Close() }, nil
		}
		if err == nil {
			select {
			case <-ctx.Done():
				err = ctx.Err()
			case <-time.After(lockPoll):
				continue
			}
		}
		_ = f.Close()
		return nil, fmt.Errorf("save a check's result: %w", err)
	}
}
