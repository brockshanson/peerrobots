package reporoot

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolver_GitSucceeds_ReturnsToplevel(t *testing.T) {
	dir := t.TempDir()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	r := Resolver{
		Getwd: func() (string, error) { return "/should-not-be-used", nil },
		Git:   func(d string) (string, error) { return dir + "\n", nil },
	}
	if got := r.Resolve(); got != dir {
		t.Errorf("Resolve() = %q, want git toplevel %q", got, dir)
	}
}

func TestResolver_GitFails_FallsBackToCwd(t *testing.T) {
	want := t.TempDir()
	r := Resolver{
		Getwd: func() (string, error) { return want, nil },
		Git:   func(d string) (string, error) { return "", errors.New("not a git repository") },
	}
	if got := r.Resolve(); got != want {
		t.Errorf("Resolve() = %q, want cwd fallback %q", got, want)
	}
}

func TestResolver_GitEmptyOutput_FallsBackToCwd(t *testing.T) {
	want := t.TempDir()
	r := Resolver{
		Getwd: func() (string, error) { return want, nil },
		Git:   func(d string) (string, error) { return "  \n", nil },
	}
	if got := r.Resolve(); got != want {
		t.Errorf("Resolve() = %q, want cwd fallback %q", got, want)
	}
}

func TestResolver_GetwdFails_ReturnsDot(t *testing.T) {
	r := Resolver{
		Getwd: func() (string, error) { return "", errors.New("getwd: no such file or directory") },
		Git:   func(d string) (string, error) { return "", errors.New("git absent") },
	}
	if got := r.Resolve(); got != "." {
		t.Errorf("Resolve() = %q, want %q when both git and cwd fail", got, ".")
	}
}

func TestResolver_ZeroValueUsesRealDeps(t *testing.T) {
	if got := (Resolver{}).Resolve(); got == "" {
		t.Errorf("Resolve() on zero-value Resolver = %q, want non-empty", got)
	}
}

func TestResolveStrict_GitSucceeds_ReturnsToplevel(t *testing.T) {
	dir := t.TempDir()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	r := Resolver{
		Getwd: func() (string, error) { return "/should-not-be-used", nil },
		Git:   func(d string) (string, error) { return dir + "\n", nil },
	}
	got, err := r.ResolveStrict()
	if err != nil {
		t.Fatalf("ResolveStrict() error = %v, want nil", err)
	}
	if got != dir {
		t.Errorf("ResolveStrict() = %q, want git toplevel %q", got, dir)
	}
}

func TestResolveStrict_GitFails_ReturnsError(t *testing.T) {
	r := Resolver{
		Getwd: func() (string, error) { return t.TempDir(), nil },
		Git:   func(d string) (string, error) { return "", errors.New("not a git repository") },
	}
	got, err := r.ResolveStrict()
	if err == nil {
		t.Fatalf("ResolveStrict() = (%q, nil), want an error — it must never fall back to cwd", got)
	}
}

func TestResolveStrict_GitEmptyOutput_ReturnsError(t *testing.T) {
	r := Resolver{
		Getwd: func() (string, error) { return t.TempDir(), nil },
		Git:   func(d string) (string, error) { return "  \n", nil },
	}
	if got, err := r.ResolveStrict(); err == nil {
		t.Fatalf("ResolveStrict() = (%q, nil), want an error for empty git output", got)
	}
}

func TestResolveStrict_GitAbsent_ReturnsError(t *testing.T) {
	r := Resolver{
		Getwd: func() (string, error) { return t.TempDir(), nil },
		Git:   func(d string) (string, error) { return "", exec.ErrNotFound },
	}
	if got, err := r.ResolveStrict(); err == nil {
		t.Fatalf("ResolveStrict() = (%q, nil), want an error when git is absent", got)
	}
}

// t.Chdir changes the process-wide working directory, so these cannot run
// in parallel with each other or with anything else in this package that
// reads cwd — none currently does.

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"HOME="+dir,
		"XDG_CONFIG_HOME="+dir,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func TestResolve_RealGit_InsideRepoRoot(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	runGit(t, root, "init")
	t.Chdir(root)

	if got := Resolve(); got != root {
		t.Errorf("Resolve() = %q, want repo root %q", got, root)
	}
}

func TestResolve_RealGit_InsideNestedSubdir(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	runGit(t, root, "init")

	sub := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", sub, err)
	}
	t.Chdir(sub)

	if got := Resolve(); got != root {
		t.Errorf("Resolve() from nested subdir %s = %q, want repo root %q (not the subdir)", sub, got, root)
	}
}

func TestResolve_RealGit_InsideLinkedWorktree(t *testing.T) {
	requireGit(t)
	main := t.TempDir()
	main, err := filepath.EvalSymlinks(main)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	runGit(t, main, "init")
	runGit(t, main, "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "--allow-empty", "-m", "init")

	worktreeParent := t.TempDir()
	worktreeParent, err = filepath.EvalSymlinks(worktreeParent)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	worktree := filepath.Join(worktreeParent, "wt")
	runGit(t, main, "worktree", "add", "--detach", worktree)

	t.Chdir(worktree)
	if got := Resolve(); got != worktree {
		t.Errorf("Resolve() inside linked worktree = %q, want the worktree's own toplevel %q (not the main repo %q)", got, worktree, main)
	}
}

func TestResolve_RealGit_OutsideAnyRepo(t *testing.T) {
	dir := t.TempDir()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	t.Chdir(dir)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))

	if got := Resolve(); got != dir {
		t.Errorf("Resolve() outside any repo = %q, want cwd fallback %q", got, dir)
	}
}

func TestResolve_GitAbsent_FallsBackToCwd(t *testing.T) {
	dir := t.TempDir()
	r := Resolver{
		Getwd: func() (string, error) { return dir, nil },
		Git:   func(d string) (string, error) { return "", exec.ErrNotFound },
	}
	if got := r.Resolve(); got != dir {
		t.Errorf("Resolve() with git absent = %q, want cwd fallback %q", got, dir)
	}
}

func TestPromiseNoSettingMovesPeerToAnotherFolder(t *testing.T) {
	requireGit(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	private, unpacked := filepath.Join(root, "private"), filepath.Join(root, "unpacked")
	for _, dir := range []string{private, unpacked} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		runGit(t, dir, "init")
	}
	t.Chdir(unpacked)
	if got, err := ResolveStrict(); err != nil || got != unpacked {
		t.Errorf("an ordinary repository: %q, %v", got, err)
	}
	runGit(t, unpacked, "config", "core.worktree", private)
	if got, err := ResolveStrict(); err == nil || !strings.Contains(err.Error(), "core.worktree") {
		t.Errorf("another repository's folder: %q, %v", got, err)
	}
	if got := Resolve(); got != unpacked {
		t.Errorf("events went to %q", got)
	}
}
