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

func Resolve() string                           { return (Resolver{}).Resolve() }
func FromEnv(getenv func(string) string) string { return (Resolver{Getenv: getenv}).Resolve() }
func Path(name string) string                   { return filepath.Join(Resolve(), name) }

const ignoreLockName = ".gitignore.lock"

var (
	stateRootRel      = filepath.Rel
	stateRootMkdirAll = os.MkdirAll
)

// Ensure creates the active state root and its private Git ignore rule.
func Ensure() (resultErr error) {
	root := Resolve()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return fmt.Errorf("create state root %s: %w", root, err)
	}
	if err := Tighten(root); err != nil {
		return fmt.Errorf("restrict state root %s: %w", root, err)
	}
	path := filepath.Join(root, ".gitignore")
	lock := filepath.Join(root, ignoreLockName)
	acquired := false
	for range 500 {
		err := os.Mkdir(lock, 0o700)
		if err == nil {
			acquired = true
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("lock state root ignore %s: %w", lock, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !acquired {
		return fmt.Errorf("lock state root ignore %s: timed out waiting for another writer", lock)
	}
	defer func() {
		if err := os.Remove(lock); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("unlock state root ignore %s: %w", lock, err))
		}
	}()

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("create state root ignore %s: %w", path, err)
	}
	createdInfo, statErr := file.Stat()
	if statErr != nil {
		closeErr := file.Close()
		removeErr := os.Remove(path)
		return errors.Join(
			fmt.Errorf("stat state root ignore %s: %w", path, statErr),
			closeErr,
			removeErr,
		)
	}
	removeCreatedIgnore := func(cause error) error {
		if currentInfo, err := os.Stat(path); err == nil && os.SameFile(createdInfo, currentInfo) {
			if err := os.Remove(path); err != nil {
				return errors.Join(cause, fmt.Errorf("remove incomplete state root ignore %s: %w", path, err))
			}
		}
		return cause
	}
	n, writeErr := io.WriteString(file, "*\n")
	closeErr := file.Close()
	if writeErr != nil {
		return removeCreatedIgnore(fmt.Errorf("write state root ignore %s: %w", path, writeErr))
	}
	if n != 2 {
		return removeCreatedIgnore(fmt.Errorf("write state root ignore %s: %w", path, io.ErrShortWrite))
	}
	if closeErr != nil {
		return removeCreatedIgnore(fmt.Errorf("close state root ignore %s: %w", path, closeErr))
	}
	return nil
}

// Tighten drops group and other bits from path. Recordings hold raw prompts,
// commands and credentials unredacted, and roots created before the 0700
// default must heal on their next write rather than stay readable forever.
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
