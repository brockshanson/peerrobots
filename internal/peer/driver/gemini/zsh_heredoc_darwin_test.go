package gemini

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDarwinZshHereDocUsesScopedTMPPREFIX(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Darwin-only Seatbelt regression")
	}

	sandboxExec := resolveSandboxExec()
	if _, err := os.Stat(sandboxExec); err != nil {
		t.Skipf("SKIP: sandbox-exec is unavailable: %v", err)
	}
	if _, err := os.Stat("/bin/zsh"); err != nil {
		t.Skipf("SKIP: /bin/zsh is unavailable: %v", err)
	}

	// A nested Seatbelt is forbidden by some harnesses (a fenced Codex seat included); establish that before reading a profile denial as this regression's result.
	if output, err := exec.Command(sandboxExec, "-p", "(version 1)(allow default)", "/usr/bin/true").CombinedOutput(); err != nil {
		t.Skipf("SKIP: sandbox-exec cannot run a nested Seatbelt here: %v; output=%q", err, output)
	}

	// Seatbelt matches real paths, and t.TempDir() sits under /var/folders, a symlink to /private/var; resolving here matches what the profile sees in production worktrees.
	worktree := realDir(t, darwinHereDocWorktree(t))
	sh, err := newScopedHome(fenceWorkspaceWrite, realDir(t, t.TempDir()), worktree)
	if err != nil {
		t.Fatalf("newScopedHome: %v", err)
	}
	defer sh.Close()
	profilePath, err := sh.materializeOuterProfile()
	if err != nil {
		t.Fatalf("materialize shipped outer Seatbelt profile: %v", err)
	}

	// Env must manufacture this value rather than retain a parent prefix.
	env := sh.Env(append(os.Environ(), "TMPPREFIX=/tmp/evil"))
	if !containsEnv(env, "TMPPREFIX="+filepath.Join(sh.TmpDir, "zsh")) {
		t.Fatalf("scoped environment lacks the driver-owned TMPPREFIX: %v", env)
	}
	if containsEnv(env, "TMPPREFIX=/tmp/evil") {
		t.Fatalf("scoped environment retained the parent TMPPREFIX: %v", env)
	}

	profileArgs := []string{
		"-f", profilePath,
		"-D", "WORKTREE=" + worktree,
		"-D", "HOME_DIR=" + sh.Root,
		"-D", "TMPDIR_REAL=" + sh.TmpDir,
	}
	heredoc := "cat <<'EOF'\nyq7e-zsh-heredoc\nEOF\n"
	cmd := exec.Command(sandboxExec, append(append([]string{}, profileArgs...), "/bin/zsh", "-c", heredoc)...)
	cmd.Env = env
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("zsh heredoc with driver-owned TMPPREFIX failed: %v; output=%q", err, output)
	}
	if got, want := string(output), "yq7e-zsh-heredoc\n"; got != want {
		t.Fatalf("zsh heredoc output = %q, want %q", got, want)
	}

	target := filepath.Join("/tmp", fmt.Sprintf("peer-yq7e-%d-%d", os.Getpid(), time.Now().UnixNano()))
	cmd = exec.Command(sandboxExec, append(append([]string{}, profileArgs...), "/bin/sh", "-c", "echo x > "+target)...)
	cmd.Env = env
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("positive control breached /tmp: /bin/sh created %s; output=%q", target, output)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("positive control left %s behind after Seatbelt denial: %v", target, err)
	}

	withoutPrefix := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, "TMPPREFIX=") {
			withoutPrefix = append(withoutPrefix, kv)
		}
	}
	cmd = exec.Command(sandboxExec, append(append([]string{}, profileArgs...), "/bin/zsh", "-c", heredoc)...)
	cmd.Env = withoutPrefix
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("zsh heredoc unexpectedly succeeded without TMPPREFIX; output=%q", output)
	}
}

func darwinHereDocWorktree(t *testing.T) string {
	t.Helper()
	worktree := t.TempDir()
	if !isSlashTmpPath(worktree) {
		return worktree
	}

	// Some hosts configure t.TempDir below /private/tmp, which this test must deny; use the user cache instead (WORKTREE still permits only this one supplied worktree).
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		t.Fatalf("t.TempDir is under /private/tmp and user cache is unavailable: %v", err)
	}
	worktree, err = os.MkdirTemp(cacheDir, "peer-yq7e-heredoc-")
	if err != nil {
		t.Fatalf("create worktree under user cache %q: %v", cacheDir, err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(worktree) })
	return worktree
}

func isSlashTmpPath(path string) bool {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	path = filepath.Clean(path)
	return path == "/tmp" || strings.HasPrefix(path, "/tmp/") || path == "/private/tmp" || strings.HasPrefix(path, "/private/tmp/")
}

func containsEnv(env []string, want string) bool {
	for _, kv := range env {
		if kv == want {
			return true
		}
	}
	return false
}

func realDir(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve %s: %v", dir, err)
	}
	return resolved
}
