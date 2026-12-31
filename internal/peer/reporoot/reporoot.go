// Package reporoot resolves a single, shared "repository root" for the
// whole peer tree: git-toplevel-with-cwd-fallback.
//
// This package exists so the same ~6-line `git rev-parse --show-toplevel`
// + cwd fallback is not written out separately by every caller:
// cmd/peer/main.go's hire/hire-finish/hire-reap and internal/peer/event's
// NewWriter default logDir anchor both need it, and so do the READ-path
// defaults (event.ResolveStreamPath, `peer events`, `peer status`'s digest
// scan) — anchoring all of them to the identical resolver means a reader
// started from a subdirectory finds the exact file a writer anchored to
// the repo root wrote.
package reporoot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/standin"
)

// GitRunner runs `git rev-parse --show-toplevel` in dir and returns its raw
// stdout, or an error when git failed or is unavailable (not a repo, git
// not on PATH, dir does not exist, ...). Overridable for tests.
type GitRunner func(dir string) (string, error)

// ErrNoRepository says what to do, because commands print it as it is.
var ErrNoRepository = errors.New("this folder isn't in a Git repository. Go to one with cd, or make one here with git init")

// DefaultGitRunner is the production GitRunner: the real git binary.
func DefaultGitRunner(dir string) (string, error) {
	cmd := standin.Git(context.Background(), "rev-parse", "--show-toplevel")
	cmd.Dir, cmd.Env = dir, append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return "", errors.New("Git is not installed, or peer cannot find it on PATH")
	}
	var failed *exec.ExitError
	if errors.As(err, &failed) {
		why := strings.TrimSpace(string(failed.Stderr))
		if strings.Contains(why, "not a git repository") {
			return "", ErrNoRepository
		}
		return "", fmt.Errorf("Git can't use this folder: %s", strings.TrimPrefix(why, "fatal: "))
	}
	if err != nil {
		return "", err
	}
	if top := strings.TrimSpace(string(out)); top != "" && !Holds(top, dir) {
		return "", fmt.Errorf("Git's setting core.worktree says that this folder's checkout is %s. Go there with cd, or run `git config --unset core.worktree` if this folder is the checkout", top)
	}
	return string(out), nil
}

func Holds(top, dir string) bool {
	dir, err := filepath.Abs(dir)
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	want, topErr := os.Stat(top)
	if err != nil || topErr != nil {
		return false
	}
	for ; ; dir = filepath.Dir(dir) {
		if here, err := os.Stat(dir); err == nil && os.SameFile(here, want) {
			return true
		}
		if dir == filepath.Dir(dir) {
			return false
		}
	}
}

// Resolver resolves a repository root using git-toplevel-with-cwd-fallback.
// Both dependencies are overridable so tests can drive every branch (git
// success, git failure, cwd failure) without a real git binary or a real
// process cwd — the zero value uses the real ones.
type Resolver struct {
	// Getwd returns the caller's current working directory. Defaults to
	// os.Getwd when nil.
	Getwd func() (string, error)
	// Git runs `git rev-parse --show-toplevel` in the given directory.
	// Defaults to DefaultGitRunner when nil.
	Git GitRunner
}

// Resolve returns:
//  1. The git toplevel for the resolver's cwd, symlink-evaluated, when git
//     succeeds and prints a non-empty path — this is what makes a nested
//     subdirectory and a linked `git worktree add` checkout both resolve to
//     the correct root: `git rev-parse --show-toplevel` already answers
//     both correctly on its own, so no special-casing is needed here.
//  2. Otherwise, the resolver's cwd (not in a git repo, git absent, or any
//     other git failure) — the fallback half of the semantics.
//  3. "." only if even Getwd fails.
//
// Symlink evaluation on the git-success path matters because `git
// rev-parse --show-toplevel` always prints the resolved path, while a raw
// os.Getwd() (used only on the fallback path, where there is no git
// toplevel to compare against) can return a symlinked path on darwin
// (/tmp -> /private/tmp, /var -> /private/var). A caller comparing this
// result against its own EvalSymlinks'd expectation would otherwise see a
// spurious mismatch on macOS only.
func (r Resolver) Resolve() string {
	getwd := r.Getwd
	if getwd == nil {
		getwd = os.Getwd
	}
	dir, wdErr := getwd()

	if root, err := r.gitToplevel(dir, wdErr != nil); err == nil {
		return root
	}

	if wdErr == nil {
		return dir
	}
	return "."
}

// ResolveStrict returns the git toplevel for the resolver's cwd,
// symlink-evaluated, or an error — never a cwd fallback.
//
// The cwd-fallback on Resolve is scoped to the EVENT WRITER's default
// logDir anchor (and the matching READ paths) — it is not meant to
// license a command that MUTATES something (creates a bead, mkdirs a
// worktree root, appends a registry row) to proceed from outside any git
// repo as though "cwd" were a reasonable repo root. cmd/peer/main.go's
// gitToplevel() drew exactly this line ad hoc — three of its four call
// sites (runHire, the detached hire worker, runHireReap) hard-erred on a
// git failure while only runHireFinish opted into the cwd fallback — but
// that distinction had no name and no shared implementation. This method
// is that name: WRITE/MUTATE verbs use ResolveStrict, the event writer and
// its read-path twins use Resolve.
func (r Resolver) ResolveStrict() (string, error) {
	getwd := r.Getwd
	if getwd == nil {
		getwd = os.Getwd
	}
	dir, wdErr := getwd()
	root, err := r.gitToplevel(dir, wdErr != nil)
	if err != nil {
		return "", fmt.Errorf("reporoot: resolve repo root: %w", err)
	}
	return root, nil
}

func (r Resolver) gitToplevel(dir string, noDir bool) (string, error) {
	git := r.Git
	if git == nil {
		git = DefaultGitRunner
	}
	gitDir := dir
	if noDir {
		gitDir = ""
	}
	out, err := git(gitDir)
	if err != nil {
		return "", err
	}
	root := strings.TrimSpace(out)
	if root == "" {
		return "", errors.New("reporoot: git rev-parse --show-toplevel returned no output")
	}
	if resolved, evalErr := filepath.EvalSymlinks(root); evalErr == nil {
		return resolved, nil
	}
	return root, nil
}

// Resolve resolves the repository root for the real process: real git,
// real cwd. This is the one every production READ-side caller in this tree
// wants.
func Resolve() string {
	return Resolver{}.Resolve()
}

// ResolveStrict is Resolve's no-fallback twin for the real process: real
// git, real cwd, error (never a cwd guess) when outside a repo. This is the
// one every production WRITE/MUTATE-side caller in this tree wants.
func ResolveStrict() (string, error) {
	return Resolver{}.ResolveStrict()
}
