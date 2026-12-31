// Package seatstore keeps peer's own copies of the seat CLIs, addressed by
// what is in them. Vendor CLIs update themselves in place, sometimes in the
// middle of a run, so a path is not enough to say which program was tested.
//
// An entry is <root>/<seat>/<id>/ with an entry.json and a tree/ directory.
// The id is a hash of the tree, so the path in seat-paths.json records both
// which copy to run and what it must contain, and an older peer that knows
// nothing about the store can still run it.
//
// Freezing stops a self-updater on macOS. It does not stop a program running
// as the same user that sets out to change the copy, and on Linux and Windows
// it only gets in the way. The check that counts is comparing the bytes with
// the id before each run.
package seatstore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

const (
	entrySchema   = 1
	entryFile     = "entry.json"
	historyFile   = "history.json"
	stagingPrefix = ".adding-"
	lockWait      = 10 * time.Second
)

var (
	// ErrChanged means a stored copy no longer has the content its id names.
	ErrChanged = errors.New("the stored copy changed")
	// ErrBusy means another peer process is changing the store.
	ErrBusy = errors.New("another peer command is changing the seat store")
	// ErrNoPrevious means there is no earlier copy to go back to.
	ErrNoPrevious = errors.New("there is no earlier stored copy to go back to")
)

// Seats lists the seats the store can hold.
var Seats = []string{"codex", "gemini", "claude", "copilot"}

// PathName is the seat's key in seat-paths.json, which names its CLI.
func PathName(seat string) string {
	if seat == "gemini" {
		return "agy"
	}
	return seat
}

// Entry describes one stored copy.
type Entry struct {
	Schema int    `json:"schema"`
	Seat   string `json:"seat"`
	ID     string `json:"id"`
	// Command is the program peer runs, relative to the tree.
	Command string `json:"command"`
	// Node is the interpreter kept beside a script seat, relative to the tree.
	Node    string            `json:"node,omitempty"`
	Version string            `json:"version"`
	Source  string            `json:"source"`
	AddedAt time.Time         `json:"added_at"`
	Files   map[string]string `json:"files"`

	dir string
}

// Dir is the entry's own directory.
func (e Entry) Dir() string { return e.dir }

// Tree is the directory that holds the stored files.
func (e Entry) Tree() string { return filepath.Join(e.dir, seatpaths.StoreTree) }

// CommandPath is the absolute path that seat-paths.json records.
func (e Entry) CommandPath() string {
	return filepath.Join(e.Tree(), filepath.FromSlash(e.Command))
}

// NodePath is the stored interpreter, or "" for a native seat.
func (e Entry) NodePath() string {
	if e.Node == "" {
		return ""
	}
	return filepath.Join(e.Tree(), filepath.FromSlash(e.Node))
}

// SHA256 is the digest of the command itself, the identity results record.
func (e Entry) SHA256() string { return e.Files[e.Command] }

func contentID(command, node string, files map[string]string) string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	h := sha256.New()
	fmt.Fprintf(h, "peer-seat-v1\x00%s\x00%s\x00", command, node)
	for _, name := range names {
		fmt.Fprintf(h, "%s\x00%s\x00", name, files[name])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Load reads the entry in dir and checks that its file list is the one its id
// names. It does not hash the files; Verify and CheckFiles do.
func Load(dir string) (Entry, error) {
	raw, err := os.ReadFile(filepath.Join(dir, entryFile))
	if err != nil {
		return Entry{}, fmt.Errorf("read stored agent: %w", err)
	}
	var e Entry
	if err := json.Unmarshal(raw, &e); err != nil {
		return Entry{}, fmt.Errorf("read stored agent %s: %w", dir, err)
	}
	if e.Schema != entrySchema {
		return Entry{}, fmt.Errorf("stored agent %s has format %d; this peer reads format %d", dir, e.Schema, entrySchema)
	}
	e.dir = dir
	if id := contentID(e.Command, e.Node, e.Files); id != e.ID || id != filepath.Base(dir) || e.Files[e.Command] == "" {
		return Entry{}, fmt.Errorf("%w: the file list of %s does not match its id", ErrChanged, dir)
	}
	return e, nil
}

// ForPath returns the entry that path runs from. ok is false when the path is
// not in a store, which is the ordinary case and not an error.
func ForPath(path string) (e Entry, ok bool, err error) {
	ref, ok := seatpaths.ParseStorePath(path)
	if !ok {
		return Entry{}, false, nil
	}
	e, err = Load(ref.Dir)
	if err != nil {
		return Entry{}, true, err
	}
	if e.Seat != ref.Seat || (ref.Rel != e.Command && ref.Rel != e.Node) {
		return Entry{}, true, fmt.Errorf("%w: %s is not the program this entry stored", ErrChanged, path)
	}
	return e, true, nil
}

// CheckFiles compares digests taken from a copy of the tree with the entry.
func (e Entry) CheckFiles(got map[string]string) error {
	for name, want := range e.Files {
		switch sha, ok := got[name]; {
		case !ok:
			return fmt.Errorf("%w: %s is missing", ErrChanged, name)
		case sha != want:
			return fmt.Errorf("%w: %s is %s, want %s", ErrChanged, name, sha, want)
		}
	}
	for name := range got {
		if e.Files[name] == "" {
			return fmt.Errorf("%w: %s was added", ErrChanged, name)
		}
	}
	return nil
}

// Verify hashes the stored files and compares them with the entry.
func (e Entry) Verify() error {
	got, err := agyfreeze.HashTree(e.Tree())
	if err != nil {
		return fmt.Errorf("%w: %v", ErrChanged, err)
	}
	return e.CheckFiles(got)
}

// Source is what to copy into the store: either one file, or a directory and
// the command inside it. Node is an interpreter to keep beside a script seat.
type Source struct {
	File    string
	Dir     string
	Command string
	Node    string
	// Beside names files that must stay in File's folder.
	Beside []string
}

func (s Source) path() string {
	if s.File != "" {
		return s.File
	}
	return filepath.Join(s.Dir, filepath.FromSlash(s.Command))
}

// Store is one user's seat store and the seat-paths.json that selects from it.
type Store struct {
	Root      string
	OldCodex  string
	PathsFile string
	Now       func() time.Time
}

// Open resolves the store and path file for an environment. It creates nothing.
func Open(getenv func(string) string) (*Store, error) {
	root, err := seatpaths.StoreRoot(getenv, nil)
	if err != nil {
		return nil, err
	}
	paths, err := seatpaths.ConfigPath(getenv, nil)
	if err != nil {
		return nil, err
	}
	return &Store{Root: root, OldCodex: OldCodexRoot(getenv), PathsFile: paths}, nil
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Store) seatDir(seat string) string { return filepath.Join(s.Root, seat) }

// Staged is a frozen copy that has not joined the store yet, so its version
// can be read from the exact bytes that would be kept.
type Staged struct {
	Entry
	store *Store
	done  bool
}

// Stage copies src into the store's own directory and freezes the copy.
func (s *Store) Stage(seat string, src Source) (_ *Staged, err error) {
	if !slices.Contains(Seats, seat) {
		return nil, fmt.Errorf("unknown agent %q", seat)
	}
	if err := os.MkdirAll(s.seatDir(seat), 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(s.seatDir(seat), stagingPrefix)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, removeEntry(dir))
		}
	}()
	e := Entry{Schema: entrySchema, Seat: seat, Source: src.path(), AddedAt: s.now(), dir: dir}
	if err := os.Mkdir(e.Tree(), 0o700); err != nil {
		return nil, err
	}
	if src.File != "" {
		e.Command = filepath.Base(src.File)
		err = copyFile(src.File, e.CommandPath())
		for _, path := range src.Beside {
			err = errors.Join(err, copyFile(path, filepath.Join(e.Tree(), filepath.Base(path))))
		}
	} else {
		e.Command = filepath.ToSlash(filepath.Clean(src.Command))
		err = copyTree(src.Dir, e.Tree())
	}
	if err != nil {
		return nil, err
	}
	if src.Node != "" {
		e.Node = ".peer-node/" + filepath.Base(src.Node)
		if err := os.Mkdir(filepath.Dir(e.NodePath()), 0o700); err != nil {
			return nil, err
		}
		if err := copyFile(src.Node, e.NodePath()); err != nil {
			return nil, err
		}
	}
	if e.Files, err = agyfreeze.HashTree(e.Tree()); err != nil {
		return nil, err
	}
	if e.Files[e.Command] == "" {
		return nil, fmt.Errorf("%s is not in the copy", e.Command)
	}
	if err := agyfreeze.FreezeTree(e.Tree()); err != nil {
		return nil, err
	}
	if err := e.Verify(); err != nil {
		return nil, err
	}
	e.ID = contentID(e.Command, e.Node, e.Files)
	return &Staged{Entry: e, store: s}, nil
}

// Discard removes a staged copy that was not kept. It is safe after Keep.
func (st *Staged) Discard() error {
	if st.done {
		return nil
	}
	st.done = true
	return removeEntry(st.dir)
}

// Keep names the copy by its content and selects it for the seat.
func (st *Staged) Keep(version string) (Entry, error) {
	unlock, err := st.store.lockSelection()
	if err != nil {
		return Entry{}, err
	}
	defer unlock()
	e, err := st.save(version)
	if err != nil {
		return Entry{}, err
	}
	return e, st.store.selectEntry(e)
}

func (st *Staged) save(version string) (Entry, error) {
	if err := st.Verify(); err != nil {
		return Entry{}, err
	}
	e := st.Entry
	e.Version = version
	final := filepath.Join(st.store.seatDir(e.Seat), e.ID)
	if old, err := Load(final); err == nil && old.Verify() == nil {
		return old, st.Discard()
	}
	if err := removeEntry(final); err != nil {
		return Entry{}, fmt.Errorf("replace a damaged stored copy: %w", err)
	}
	if err := writeJSON(filepath.Join(e.dir, entryFile), e); err != nil {
		return Entry{}, err
	}
	if err := os.Rename(e.dir, final); err != nil {
		return Entry{}, err
	}
	st.done = true
	e.dir = final
	return e, nil
}

// History is which copies a seat has run, oldest first.
type History struct {
	Selected []Selection `json:"selected"`
}

// Selection is one switch. An empty ID means the seat left the store, and
// Path is then the recorded path outside it, which Release puts back.
type Selection struct {
	ID   string    `json:"id"`
	Path string    `json:"path,omitempty"`
	At   time.Time `json:"at"`
}

func (s *Store) history(seat string) (History, error) {
	var h History
	raw, err := fsutil.ReadFile(filepath.Join(s.seatDir(seat), historyFile))
	if errors.Is(err, os.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		return h, err
	}
	return h, json.Unmarshal(raw, &h)
}

// Current returns the entry selected for a seat. selected is false when the
// seat runs from somewhere else; an unreadable selection is an error.
func (s *Store) Current(seat string) (e Entry, selected bool, err error) {
	paths, err := seatpaths.Read(s.PathsFile)
	if err != nil {
		return Entry{}, false, err
	}
	return ForPath(paths[PathName(seat)])
}

func (s *Store) selectEntry(e Entry) error {
	name := PathName(e.Seat)
	h, err := s.history(e.Seat)
	if err != nil {
		return err
	}
	paths, err := seatpaths.Read(s.PathsFile)
	if err != nil {
		return err
	}
	// The path file is written first, so after a crash it wins over the history.
	if ref, ok := seatpaths.ParseStorePath(paths[name]); ok && h.last() != ref.ID {
		h.Selected = append(h.Selected, Selection{ID: ref.ID, At: s.now()})
	} else if !ok && paths[name] != "" {
		h.Selected = append(h.Selected, Selection{Path: paths[name], At: s.now()})
	}
	paths[name] = e.CommandPath()
	if err := seatpaths.Write(s.PathsFile, paths); err != nil {
		return err
	}
	if h.last() != e.ID {
		h.Selected = append(h.Selected, Selection{ID: e.ID, At: s.now()})
	}
	return s.writeHistory(e.Seat, h)
}

func (s *Store) writeHistory(seat string, h History) error {
	return writeJSON(filepath.Join(s.seatDir(seat), historyFile), h)
}

// Outside is the path the seat was recorded at before it entered the store.
func (s *Store) Outside(seat string) (string, error) {
	h, err := s.history(seat)
	for i := len(h.Selected) - 1; i >= 0; i-- {
		if p := h.Selected[i].Path; p != "" {
			return p, err
		}
	}
	return "", err
}

func (h History) last() string {
	if len(h.Selected) == 0 {
		return ""
	}
	return h.Selected[len(h.Selected)-1].ID
}

// Previous is the copy the seat ran before current.
func (s *Store) Previous(seat, current string) (Entry, error) {
	h, err := s.history(seat)
	if err != nil {
		return Entry{}, err
	}
	for i := len(h.Selected) - 1; i >= 0; i-- {
		if id := h.Selected[i].ID; id != "" && id != current {
			e, err := Load(filepath.Join(s.seatDir(seat), id))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return e, err
		}
	}
	return Entry{}, ErrNoPrevious
}

// Find returns the one stored copy whose id starts with prefix.
func (s *Store) Find(seat, prefix string) (found Entry, err error) {
	entries, _, err := s.List(seat)
	if err != nil {
		return Entry{}, err
	}
	n := 0
	for _, e := range entries {
		if prefix != "" && strings.HasPrefix(e.ID, prefix) {
			found, n = e, n+1
		}
	}
	if n != 1 {
		return Entry{}, fmt.Errorf("%d stored copies of %s have an id starting with %q", n, seat, prefix)
	}
	return found, nil
}

// Rollback selects the previous copy, or the one to names, after checking its
// content.
func (s *Store) Rollback(seat, to string) (from, target Entry, err error) {
	unlock, err := s.lockSelection()
	if err != nil {
		return Entry{}, Entry{}, err
	}
	defer unlock()
	paths, err := seatpaths.Read(s.PathsFile)
	if err != nil {
		return Entry{}, Entry{}, err
	}
	ref, selected := seatpaths.ParseStorePath(paths[PathName(seat)])
	if !selected {
		return Entry{}, Entry{}, ErrNoPrevious
	}
	from, _ = Load(ref.Dir)
	from.ID, from.Seat = ref.ID, seat
	if to != "" {
		target, err = s.Find(seat, to)
	} else {
		target, err = s.Previous(seat, ref.ID)
	}
	if err != nil {
		return from, Entry{}, err
	}
	if err := target.Verify(); err != nil {
		return from, Entry{}, err
	}
	return from, target, s.selectEntry(target)
}

// Release stops running the seat from the store and puts back the path it was
// recorded at before. The copies stay until GC.
func (s *Store) Release(seat string) (released bool, err error) {
	unlock, err := s.lockSelection()
	if err != nil {
		return false, err
	}
	defer unlock()
	paths, err := seatpaths.Read(s.PathsFile)
	if err != nil {
		return false, err
	}
	if _, ok := seatpaths.ParseStorePath(paths[PathName(seat)]); !ok {
		return false, nil
	}
	outside, err := s.Outside(seat)
	if err != nil {
		return false, err
	}
	delete(paths, PathName(seat))
	if outside != "" {
		paths[PathName(seat)] = outside
	}
	if err := seatpaths.Write(s.PathsFile, paths); err != nil {
		return false, err
	}
	h, err := s.history(seat)
	if err != nil {
		return true, err
	}
	h.Selected = append(h.Selected, Selection{Path: outside, At: s.now()})
	return true, s.writeHistory(seat, h)
}

// List returns every readable entry for a seat, newest first, and the
// directories that could not be read.
func (s *Store) List(seat string) (entries []Entry, damaged []string, err error) {
	dirs, err := os.ReadDir(s.seatDir(seat))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, d := range dirs {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		dir := filepath.Join(s.seatDir(seat), d.Name())
		e, err := Load(dir)
		if err != nil {
			damaged = append(damaged, dir)
			continue
		}
		entries = append(entries, e)
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].AddedAt.After(entries[j].AddedAt) })
	return entries, damaged, nil
}

// Garbage is one directory that GC removed or would remove.
type Garbage struct {
	Seat    string
	Dir     string
	Version string
	Bytes   int64
}

const keepUnselected = 24 * time.Hour

// GC removes copies that are not selected, kept, or the one rollback would use.
// A seat released from the store has only kept copies left.
func (s *Store) GC(dryRun bool) (removed []Garbage, err error) {
	if _, err := os.Stat(s.Root); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	paths, err := seatpaths.Read(s.PathsFile)
	if err != nil {
		return nil, err
	}
	for _, seat := range Seats {
		keep, err := s.wanted(seat, paths)
		if err != nil {
			return removed, err
		}
		swept, err := s.sweep(seat, keep, dryRun)
		removed = append(removed, swept...)
		if err != nil {
			return removed, err
		}
	}
	swept, err := s.sweepOldCodex(paths, dryRun)
	return append(removed, swept...), err
}

func (s *Store) sweep(seat string, keep map[string]bool, dryRun bool) (removed []Garbage, err error) {
	dirs, err := os.ReadDir(s.seatDir(seat))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, d := range dirs {
		if !d.IsDir() || keep[d.Name()] {
			continue
		}
		dir := filepath.Join(s.seatDir(seat), d.Name())
		if strings.HasPrefix(d.Name(), stagingPrefix) {
			if info, err := d.Info(); err != nil || s.now().Sub(info.ModTime()) < keepUnselected {
				continue
			}
		}
		e, _ := Load(dir)
		g := Garbage{Seat: seat, Dir: dir, Version: e.Version, Bytes: treeBytes(dir)}
		if !dryRun {
			if err := removeEntry(dir); err != nil {
				return removed, err
			}
		}
		removed = append(removed, g)
	}
	return removed, nil
}

func (s *Store) wanted(seat string, paths map[string]string) (map[string]bool, error) {
	copies, err := s.kept(seat)
	if err != nil {
		return nil, err
	}
	return s.wantedWith(copies, seat, paths)
}

func (s *Store) wantedWith(copies []keptCopy, seat string, paths map[string]string) (map[string]bool, error) {
	h, err := s.history(seat)
	if err != nil {
		return nil, err
	}
	keep := map[string]bool{}
	for _, c := range copies {
		keep[c.ID] = c.usable(s.now())
	}
	if ref, ok := seatpaths.ParseStorePath(paths[PathName(seat)]); ok {
		keep[ref.ID] = true
		if prev, err := s.Previous(seat, ref.ID); err == nil {
			keep[prev.ID] = true
		}
	}
	for i, sel := range h.Selected {
		until := s.now()
		if i+1 < len(h.Selected) {
			until = h.Selected[i+1].At
		} else if !keep[sel.ID] {
			until = sel.At
		}
		if s.now().Sub(until) < keepUnselected {
			keep[sel.ID] = true
		}
	}
	return keep, nil
}

func treeBytes(dir string) (n int64) {
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			n += info.Size()
		}
		return nil
	})
	return n
}

func removeEntry(dir string) error {
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return agyfreeze.TeardownTree(agyfreeze.TreePin{Root: dir})
}

func (s *Store) lock() (func(), error) {
	if err := os.MkdirAll(s.Root, 0o700); err != nil {
		return nil, err
	}
	unlock, err := lockfile.Acquire(filepath.Join(s.Root, ".lock"), lockWait)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return nil, ErrBusy
	}
	return unlock, err
}

func (s *Store) lockSelection() (func(), error) {
	release, err := s.lock()
	if err != nil {
		return nil, err
	}
	unlock, err := seatpaths.Lock(s.PathsFile)
	if err != nil {
		release()
		return nil, err
	}
	return func() { unlock(); release() }, nil
}

func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return fsutil.RenameReplace(tmp, path)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", src)
	}
	mode := info.Mode().Perm() | 0o600
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil || rel == "." || rel == agyfreeze.OwnerFile {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case agyfreeze.CodexAlias(src, p):
			return nil
		case d.IsDir() && d.Name() == ".bin":
			return filepath.SkipDir
		case d.IsDir():
			return os.Mkdir(target, 0o700)
		case d.Type()&fs.ModeSymlink != 0:
			return fmt.Errorf("%s is a symbolic link; peer cannot store it", p)
		}
		return copyFile(p, target)
	})
}

// CheckSelected verifies the copy a recorded path selects. ok is false when
// path is not in a store.
func CheckSelected(path string) (e Entry, ok bool, err error) {
	if e, ok, err = ForPath(path); !ok || err != nil {
		return e, ok, err
	}
	return e, true, e.Verify()
}

// Preventive reports whether freezing stops a self-updater on this platform,
// or only makes a change visible at the next run.
func Preventive() bool { return runtime.GOOS == "darwin" }
