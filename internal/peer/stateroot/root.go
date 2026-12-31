// Package stateroot owns the durable local state location shared by every peer surface.
package stateroot

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/reporoot"
)

// Resolver dependencies make no-repository GUI launch policy independently testable.
type Resolver struct {
	Getenv         func(string) string
	Getwd          func() (string, error)
	Git            reporoot.GitRunner
	NoRepoFallback func(string) string
}

func (r Resolver) Resolve() string {
	getenv := r.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	getwd := r.Getwd
	if getwd == nil {
		getwd = os.Getwd
	}
	cwd, err := getwd()
	if err != nil {
		cwd = "."
	}
	absolute := func(p string) string {
		if filepath.IsAbs(p) {
			return filepath.Clean(p)
		}
		return filepath.Clean(filepath.Join(cwd, p))
	}
	if root := getenv("PEERROBOTS_DIR"); root != "" {
		return absolute(root)
	}
	git := r.Git
	if git == nil {
		git = reporoot.DefaultGitRunner
	}
	if root, e := git(cwd); e == nil && strings.TrimSpace(root) != "" {
		return filepath.Join(absolute(strings.TrimSpace(root)), ".peerrobots")
	}
	fallback := r.NoRepoFallback
	if fallback == nil {
		fallback = func(cwd string) string { return defaultNoRepoFallbackWith(cwd, getenv) }
	}
	if root := fallback(cwd); root != "" {
		return absolute(root)
	}
	return filepath.Join(cwd, ".peerrobots")
}

// WorkerDir repeats PEERROBOTS_DIR in a worker's environment when peer, not the user, chose the folder.
const WorkerDir = "PEER_WORKER_STATE_DIR"

func Chosen(getenv func(string) string) bool {
	dir := getenv("PEERROBOTS_DIR")
	return dir != "" && dir != getenv(WorkerDir)
}

func Resolve() string                           { return (Resolver{}).Resolve() }
func FromEnv(getenv func(string) string) string { return (Resolver{Getenv: getenv}).Resolve() }
func Path(name string) string                   { return filepath.Join(Resolve(), name) }

const (
	ignoreRule     = "*\n"
	ignoreLockName = ".gitignore.lock"
)

var (
	stateRootRel      = filepath.Rel
	stateRootMkdirAll = os.MkdirAll
	writeNewFile      = fsutil.WriteNewFile
)

// Ensure creates the active state root and its private Git ignore rule.
func Ensure() error {
	root := Resolve()
	if err := refuseLinks(root, root); err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return fmt.Errorf("create state root %s: %w", root, err)
	}
	if err := Tighten(root); err != nil {
		return fmt.Errorf("restrict state root %s: %w", root, err)
	}
	path := filepath.Join(root, ".gitignore")
	if ignore, err := os.Lstat(path); err == nil {
		if lock, err := os.Lstat(filepath.Join(root, ignoreLockName)); err == nil && unfinishedIgnore(ignore, lock) {
			return writeIgnore(path, os.O_WRONLY)
		}
		return nil
	}
	err := writeNewFile(path, []byte(ignoreRule), 0o600)
	if err != nil && !errors.Is(err, os.ErrExist) {
		if err = writeIgnore(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL); err != nil {
			return fmt.Errorf("create state root ignore: %w", err)
		}
	}
	return nil
}

// v1.0.0 creates the file empty just after its lock folder; an empty file saved later is the user's.
func unfinishedIgnore(ignore, lock os.FileInfo) bool {
	age := ignore.ModTime().Sub(lock.ModTime())
	return ignore.Mode().IsRegular() && ignore.Size() == 0 && age >= 0 && age < time.Minute
}

func writeIgnore(path string, flags int) error {
	f, err := os.OpenFile(path, flags, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(ignoreRule)
	err = errors.Join(err, f.Close())
	if err != nil && flags&os.O_EXCL != 0 {
		return errors.Join(err, os.Remove(path))
	}
	return err
}

// Tighten drops group and other bits from path: recordings hold raw prompts and credentials,
// and roots created before the 0700 default must heal on their next write.
func Tighten(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	perm := info.Mode().Perm()
	if perm&0o077 == 0 {
		return nil
	}
	return os.Chmod(path, perm&^0o077)
}

// MkdirAll ensures writes below the active state root cannot leak into Git.
func MkdirAll(path string, perm os.FileMode) error {
	stateRoot, err := filepath.Abs(Resolve())
	if err != nil {
		return fmt.Errorf("resolve state root: %w", err)
	}
	target, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve state path %s: %w", path, err)
	}
	if withinStateRoot(stateRoot, target) {
		if err := Ensure(); err != nil {
			return err
		}
		if err := refuseLinks(stateRoot, target); err != nil {
			return err
		}
	}
	return stateRootMkdirAll(path, perm)
}

func withinStateRoot(root, target string) bool {
	rel, err := stateRootRel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// Legacy preserves old fine-grained overrides while the single explicit root wins.
// Relative aliases retain their caller-cwd interpretation for compatibility.
func Legacy(getenv func(string) string, key, subdir string, stderr io.Writer) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	old := getenv(key)
	if old != "" && stderr != nil {
		fmt.Fprintf(stderr, "peer: warning: %s is deprecated; use PEERROBOTS_DIR instead\n", key)
	}
	if getenv("PEERROBOTS_DIR") == "" && old != "" {
		return old
	}
	return filepath.Join(FromEnv(getenv), subdir)
}

// EventLogDir preserves the older event-only override, below the unified root.
func EventLogDir(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if getenv("PEERROBOTS_DIR") != "" {
		return filepath.Join(FromEnv(getenv), "events")
	}
	return getenv("PEERROBOTS_LOG_DIR")
}
