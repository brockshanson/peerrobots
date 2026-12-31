package bead

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/beadtest"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func trustedRunner(t *testing.T, exe, root string) (Runner, error) {
	t.Helper()
	beadtest.Trust(t, SetTrust, root)
	return NewBoundCLIRunner(exe, root)
}

func git(t *testing.T, args ...string) {
	t.Helper()
	args = append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func isUntrusted(err error) bool {
	var untrusted *UntrustedError
	return errors.As(err, &untrusted)
}

func TestBDNeverStartsBeforeTheUserTrustsTheProject(t *testing.T) {
	root, bin, log := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "started")
	exe := fakecli.Install(t, bin, "bd", fakecli.Config{Stdout: `{"id":"parent-ok"}`, Record: &fakecli.Record{Path: log, Append: true, Args: "space"}})
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	git(t, "init", "-q", root)
	t.Chdir(root)
	bound, err := NewBoundCLIRunner(exe, root)
	if err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"in the current folder": CLIRunner{}.Comment(t.Context(), "id-1", "text"),
		"in a fixed folder":     bound.Comment(t.Context(), "id-1", "text"),
		"when it is probed":     bound.(LedgerProber).ProbeLedger(t.Context()),
	} {
		if !isUntrusted(err) || !strings.Contains(err.Error(), TrustCommand) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if raw, err := os.ReadFile(log); err == nil {
		t.Fatalf("bd ran: %s", raw)
	}
	if _, changed, err := SetTrust(t.Context(), ".", true); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if err := bound.Comment(t.Context(), "id-1", "text"); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := SetTrust(t.Context(), ".", false); err != nil || !changed || !isUntrusted(CheckTrust(t.Context(), ".")) {
		t.Fatal("the user can't take it back", changed, err)
	}
}

func TestTrustCoversAProjectsWorktreesAndNoOtherProject(t *testing.T) {
	root, linked, other := t.TempDir(), filepath.Join(t.TempDir(), "linked"), t.TempDir()
	beadtest.Trust(t, SetTrust, root)
	git(t, "-C", root, "commit", "-q", "--allow-empty", "-m", "one")
	git(t, "-C", root, "worktree", "add", "-q", linked)
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, sub, linked} {
		if err := CheckTrust(t.Context(), dir); err != nil {
			t.Errorf("%s: %v", dir, err)
		}
	}
	git(t, "init", "-q", other)
	borrowed := t.TempDir()
	for dir, admin := range map[string]string{borrowed: filepath.Join(root, ".git"), filepath.Join(borrowed, "linked"): filepath.Join(root, ".git", "worktrees", "linked")} {
		if err := errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+filepath.ToSlash(admin)+"\n"), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	own := filepath.Join(borrowed, "own")
	if err := os.CopyFS(filepath.Join(own, "admin"), os.DirFS(filepath.Join(root, ".git", "worktrees", "linked"))); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{".git": "gitdir: admin", "admin/gitdir": filepath.Join(own, ".git"), "admin/commondir": filepath.Join(root, ".git")} {
		if err := os.WriteFile(filepath.Join(own, file), []byte(filepath.ToSlash(text)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if key, _, err := project(t.Context(), own); err != nil || !strings.Contains(key, "\n") {
		t.Errorf("a folder with its own copy of a worktree's records is named %q: %v", key, err)
	}
	for _, dir := range []string{other, borrowed, filepath.Join(borrowed, "linked"), own} {
		if err := CheckTrust(t.Context(), dir); !isUntrusted(err) {
			t.Errorf("a yes for another project let bd run in %s: %v", dir, err)
		}
	}
}
