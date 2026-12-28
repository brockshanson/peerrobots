package event

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func isolateEventRootFromParent(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
}

func TestNewWriter_DefaultLogDir(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	isolateEventRootFromParent(t, dir)

	w, err := NewWriter("", "sess-default", "run-default")
	if err != nil {
		t.Fatalf("NewWriter(\"\") = %v, want nil", err)
	}
	want := filepath.Join(dir, DefaultLogDir, StreamFile)
	got, err := filepath.EvalSymlinks(filepath.Dir(w.path))
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	wantDir, err := filepath.EvalSymlinks(filepath.Dir(want))
	if err != nil {
		t.Fatalf("EvalSymlinks(want): %v", err)
	}
	if got != wantDir {
		t.Errorf("writer dir = %s, want %s", got, wantDir)
	}
	if _, err := os.Stat(filepath.Join(dir, DefaultLogDir)); err != nil {
		t.Errorf("default log dir not created: %v", err)
	}
}

func TestNewWriter_DefaultLogDir_AnchorsToRepoRoot(t *testing.T) {
	root := t.TempDir()
	// EvalSymlinks up front: on macOS, t.TempDir() lives under /var, a
	// symlink to /private/var, and `git rev-parse --show-toplevel` always
	// prints the resolved (non-symlinked) path — comparing against the raw
	// TempDir() path would spuriously fail on every macOS run.
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks(root): %v", err)
	}
	runGit(t, root, "init")

	sub := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", sub, err)
	}
	t.Chdir(sub)

	w, err := NewWriter("", "sess-anchor", "run-anchor")
	if err != nil {
		t.Fatalf("NewWriter(\"\") = %v, want nil", err)
	}

	wantDir := filepath.Join(root, DefaultLogDir)
	gotDir := filepath.Dir(w.path)
	if gotDir != wantDir {
		t.Errorf("writer dir = %s, want %s (repo root, not subdirectory cwd %s)", gotDir, wantDir, sub)
	}
	if _, err := os.Stat(wantDir); err != nil {
		t.Errorf("default log dir not created at repo root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sub, DefaultLogDir)); err == nil {
		t.Errorf("default log dir was ALSO created under the subdirectory cwd %s; it must land only at the repo root", sub)
	}
}

func requireGitForEvent(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	// Isolate from any real user/global git config and from the enclosing
	// peerrobots repo's own .git — this must be a standalone repo whose
	// toplevel is exactly `dir`.
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"HOME="+dir,
		"XDG_CONFIG_HOME="+dir,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestNewWriter_DefaultUnwritableFails(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	isolateEventRootFromParent(t, dir)
	if err := os.WriteFile(filepath.Join(dir, ".peerrobots"), []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewWriter("", "s", "r"); err == nil {
		t.Fatal("blocked canonical root silently relocated")
	}
	if _, err := os.Stat(filepath.Join(dir, LegacyLogDir)); !os.IsNotExist(err) {
		t.Fatal("writer created legacy history location")
	}
}

func TestNewWriter_ExplicitLogDirNeverFallsBack(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	blocker := filepath.Join(dir, "chosen")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("seed blocker: %v", err)
	}

	if _, err := NewWriter(filepath.Join("chosen", "events"), "s", "r"); err == nil {
		t.Fatal("NewWriter with an unwritable EXPLICIT dir returned nil error; want failure, not relocation")
	}
	if _, err := os.Stat(filepath.Join(dir, FallbackLogDir)); err == nil {
		t.Error("fallback dir was created for an explicit logDir; explicit must never relocate")
	}
}

func TestResolveStreamPath(t *testing.T) {
	t.Run("explicit wins", func(t *testing.T) {
		if got, want := ResolveStreamPath("/x/y"), filepath.Join("/x/y", StreamFile); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})
	t.Run("prefers default when it exists", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		isolateEventRootFromParent(t, dir)
		mustSeed(t, DefaultLogDir)
		mustSeed(t, FallbackLogDir)
		if got, want := ResolveStreamPath(""), filepath.Join(dir, DefaultLogDir, StreamFile); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})
	t.Run("uses fallback only when default absent", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		isolateEventRootFromParent(t, dir)
		mustSeed(t, FallbackLogDir)
		if got, want := ResolveStreamPath(""), filepath.Join(dir, FallbackLogDir, StreamFile); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})
	t.Run("neither present yields default", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		isolateEventRootFromParent(t, dir)
		if got, want := ResolveStreamPath(""), filepath.Join(dir, DefaultLogDir, StreamFile); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})
	t.Run("literal DefaultLogDir is treated as unset, like NewWriter", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		isolateEventRootFromParent(t, dir)
		if got, want := ResolveStreamPath(DefaultLogDir), filepath.Join(dir, DefaultLogDir, StreamFile); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})
}

func TestResolveStreamPath_AnchorsToRepoRoot(t *testing.T) {
	requireGitForEvent(t)
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks(root): %v", err)
	}
	runGit(t, root, "init")

	sub := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", sub, err)
	}

	t.Chdir(sub)
	w, err := NewWriter("", "sess-anchor-read", "run-anchor-read")
	if err != nil {
		t.Fatalf("NewWriter(\"\") = %v, want nil", err)
	}
	if _, err := w.Append("eng-anchor", EngagementStarted, "agent-1", "role-1", nil); err != nil {
		t.Fatalf("Append: %v", err)
	}

	got := ResolveStreamPath("")
	want := filepath.Join(root, DefaultLogDir, StreamFile)
	if got != want {
		t.Errorf("ResolveStreamPath(\"\") from subdir %s = %s, want the writer's own file %s", sub, got, want)
	}
	if got != w.path {
		t.Errorf("ResolveStreamPath(\"\") = %s, writer wrote to %s — reader and writer disagree on the file", got, w.path)
	}
}

func mustSeed(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, StreamFile), nil, 0o644); err != nil {
		t.Fatalf("seed %s: %v", dir, err)
	}
}

func TestNewWriter_LiteralDefaultLogDir_AnchorsToRepoRoot(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks(root): %v", err)
	}
	runGit(t, root, "init")

	sub := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", sub, err)
	}
	t.Chdir(sub)

	w, err := NewWriter(DefaultLogDir, "sess-literal", "run-literal")
	if err != nil {
		t.Fatalf("NewWriter(DefaultLogDir) = %v, want nil", err)
	}
	wantDir := filepath.Join(root, DefaultLogDir)
	if gotDir := filepath.Dir(w.path); gotDir != wantDir {
		t.Errorf("writer dir = %s, want %s (the literal default must anchor to the repo root like an unset one, not to cwd %s)", gotDir, wantDir, sub)
	}
	if _, err := os.Stat(filepath.Join(sub, DefaultLogDir)); err == nil {
		t.Errorf("literal default created a log dir under the subdirectory cwd %s", sub)
	}
}
