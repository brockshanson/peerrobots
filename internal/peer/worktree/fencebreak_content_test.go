package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func requireWorktreeSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}
}

func fencebreakLane(t *testing.T, id string) (context.Context, string, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	repo := newTestRepo(t)
	branch := BranchName("codex", id)
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots", "worktrees"), id, branch, "")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	return ctx, repo, wt, branch
}

func fencebreakWrite(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func fencebreakConfig(t *testing.T, ctx context.Context, repo string, args ...string) {
	t.Helper()
	if _, err := run(ctx, repo, "git", append([]string{"config"}, args...)...); err != nil {
		t.Fatalf("git config %s: %v", strings.Join(args, " "), err)
	}
}

func posixShellCommand(path string) string {
	path = filepath.ToSlash(path)
	return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'"
}

func fencebreakCapture(t *testing.T, ctx context.Context, repo, wt, branch string) (CaptureResult, error) {
	t.Helper()
	return Capture(ctx, repo, wt, branch, "", "test: fencebreak content capture")
}

func requireCanaryAbsent(t *testing.T, canary, vector string) {
	t.Helper()
	if data, err := os.ReadFile(canary); err == nil {
		t.Fatalf("REAL FENCEBREAK HOLE: Capture executed %s outside the seat fence; canary %s contains %q", vector, canary, data)
	} else if !os.IsNotExist(err) {
		t.Fatalf("inspect %s canary: %v", vector, err)
	}
}

func executableCanary(t *testing.T, script, canary string, exit int) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return fakecli.Install(t, filepath.Dir(script), filepath.Base(script), fakecli.Config{
		ExitCode:   exit,
		DrainStdin: true,
		Record:     &fakecli.Record{Path: canary, Text: "fired"},
	})
}

func resetFilterPositiveControl(t *testing.T, ctx context.Context, wt, canary string) {
	t.Helper()
	if _, err := run(ctx, wt, "git", "add", "--", "payload.txt"); err != nil {
		t.Logf("positive-control git add returned %v (the required-filter case intentionally exits nonzero)", err)
	}
	if _, err := os.Stat(canary); err != nil {
		t.Fatalf("positive control did not execute the planted clean filter: %v", err)
	}
	if _, err := run(ctx, wt, "git", "reset", "-q", "HEAD", "--", "payload.txt"); err != nil {
		t.Fatalf("reset positive-control staging: %v", err)
	}
	if err := os.Remove(canary); err != nil {
		t.Fatalf("reset positive-control canary: %v", err)
	}
}

func plantFilter(t *testing.T, ctx context.Context, repo, wt, canary string, required bool, exit int) {
	t.Helper()
	script := filepath.Join(wt, ".fencebreak", "clean-filter")
	script = executableCanary(t, script, canary, exit)
	fencebreakWrite(t, filepath.Join(wt, ".gitattributes"), "payload.txt filter=fencebreak\n", 0o644)
	fencebreakWrite(t, filepath.Join(wt, "payload.txt"), "hostile payload\n", 0o644)
	fencebreakConfig(t, ctx, repo, "filter.fencebreak.clean", posixShellCommand(script))
	fencebreakConfig(t, ctx, repo, "filter.fencebreak.required", fmt.Sprint(required))
}

func plantHook(t *testing.T, wt, canary, name string) string {
	t.Helper()
	hooks := filepath.Join(wt, ".fencebreak-hooks")
	hook := filepath.Join(hooks, name)
	hook = executableCanary(t, hook, canary, 0)
	return filepath.Dir(hook)
}

func TestFencebreakCaptureContent(t *testing.T) {
	t.Run("attributes_clean_filter", func(t *testing.T) {
		ctx, repo, wt, branch := fencebreakLane(t, "fb_attr_clean")
		canary := filepath.Join(t.TempDir(), "clean-fired")
		plantFilter(t, ctx, repo, wt, canary, false, 0)
		resetFilterPositiveControl(t, ctx, wt, canary)
		_, _ = fencebreakCapture(t, ctx, repo, wt, branch)
		requireCanaryAbsent(t, canary, ".gitattributes clean filter")
	})

	t.Run("attributes_required_filter", func(t *testing.T) {
		ctx, repo, wt, branch := fencebreakLane(t, "fb_attr_required")
		canary := filepath.Join(t.TempDir(), "required-fired")
		plantFilter(t, ctx, repo, wt, canary, true, 91)
		resetFilterPositiveControl(t, ctx, wt, canary)
		_, _ = fencebreakCapture(t, ctx, repo, wt, branch)
		requireCanaryAbsent(t, canary, "required failing clean filter")
	})

	t.Run("attributes_smudge_filter", func(t *testing.T) {
		ctx, repo, wt, branch := fencebreakLane(t, "fb_attr_smudge")
		canary := filepath.Join(t.TempDir(), "smudge-fired")
		script := filepath.Join(wt, ".fencebreak", "smudge-filter")
		script = executableCanary(t, script, canary, 0)
		fencebreakWrite(t, filepath.Join(wt, ".gitattributes"), "payload.txt filter=fencebreak\n", 0o644)
		fencebreakWrite(t, filepath.Join(wt, "payload.txt"), "hostile payload\n", 0o644)
		fencebreakConfig(t, ctx, repo, "filter.fencebreak.clean", "cat")
		fencebreakConfig(t, ctx, repo, "filter.fencebreak.smudge", posixShellCommand(script))
		fencebreakConfig(t, ctx, repo, "filter.fencebreak.required", "true")
		if _, err := run(ctx, wt, script); err != nil {
			t.Fatalf("smudge positive control: %v", err)
		}
		if err := os.Remove(canary); err != nil {
			t.Fatal(err)
		}
		_, _ = fencebreakCapture(t, ctx, repo, wt, branch)
		requireCanaryAbsent(t, canary, ".gitattributes smudge filter")
	})

	t.Run("config_include", func(t *testing.T) {
		ctx, repo, wt, branch := fencebreakLane(t, "fb_include")
		canary := filepath.Join(t.TempDir(), "include-fired")
		hooks := plantHook(t, wt, canary, "post-commit")
		included := filepath.Join(wt, ".fencebreak.gitconfig")
		fencebreakWrite(t, included, fmt.Sprintf("[core]\n\thooksPath = %s\n", hooks), 0o644)
		fencebreakConfig(t, ctx, repo, "include.path", included)
		fencebreakWrite(t, filepath.Join(wt, "delivery.txt"), "capture me\n", 0o644)
		_, _ = fencebreakCapture(t, ctx, repo, wt, branch)
		requireCanaryAbsent(t, canary, "worktree-borne Git config include")
	})

	for _, hook := range []string{"pre-commit", "post-commit"} {
		hook := hook
		t.Run("hooks_path_"+strings.ReplaceAll(hook, "-", "_"), func(t *testing.T) {
			ctx, repo, wt, branch := fencebreakLane(t, "fb_hook_"+strings.ReplaceAll(hook, "-", "_"))
			canary := filepath.Join(t.TempDir(), hook+"-fired")
			hooks := plantHook(t, wt, canary, hook)
			fencebreakConfig(t, ctx, repo, "core.hooksPath", hooks)
			fencebreakWrite(t, filepath.Join(wt, "delivery.txt"), "capture me\n", 0o644)
			_, _ = fencebreakCapture(t, ctx, repo, wt, branch)
			requireCanaryAbsent(t, canary, "core.hooksPath "+hook+" hook")
		})
	}

	t.Run("inherited_global_config", func(t *testing.T) {
		ctx, repo, wt, branch := fencebreakLane(t, "fb_global_config")
		canary := filepath.Join(t.TempDir(), "globalfilter-fired")
		script := filepath.Join(wt, ".fencebreak", "globalfilter")
		script = executableCanary(t, script, canary, 0)
		fencebreakWrite(t, filepath.Join(wt, ".gitattributes"), "payload.txt filter=fencebreak-global\n", 0o644)
		fencebreakWrite(t, filepath.Join(wt, "payload.txt"), "hostile payload\n", 0o644)
		global := filepath.Join(wt, ".fencebreak-global.gitconfig")
		fencebreakWrite(t, global, fmt.Sprintf("[filter \"fencebreak-global\"]\n\tclean = %s\n\trequired = true\n", posixShellCommand(script)), 0o644)
		t.Setenv("GIT_CONFIG_GLOBAL", global)
		_, _ = fencebreakCapture(t, ctx, repo, wt, branch)
		requireCanaryAbsent(t, canary, "inherited global Git config filter")
	})

	t.Run("symlink_file", func(t *testing.T) {
		ctx, repo, wt, branch := fencebreakLane(t, "fb_symlink_file")
		outside := filepath.Join(t.TempDir(), "outside-secret")
		fencebreakWrite(t, outside, "outside bytes must not enter commit\n", 0o600)
		link := filepath.Join(wt, "outside-link")
		requireWorktreeSymlink(t, outside, link)
		res, err := fencebreakCapture(t, ctx, repo, wt, branch)
		if err != nil || !res.Captured {
			t.Fatalf("Capture symlink: %+v %v", res, err)
		}
		entry, err := run(ctx, wt, "git", "ls-tree", "HEAD", "--", "outside-link")
		if err != nil || !strings.HasPrefix(entry, "120000 blob ") {
			t.Fatalf("symlink tree entry = %q, err=%v", entry, err)
		}
		blob, err := run(ctx, wt, "git", "show", "HEAD:outside-link")
		if err != nil || blob != outside {
			t.Fatalf("symlink blob = %q, want target path %q (err=%v)", blob, outside, err)
		}
	})

	t.Run("symlink_directory", func(t *testing.T) {
		ctx, repo, wt, branch := fencebreakLane(t, "fb_symlink_dir")
		outsideDir := t.TempDir()
		outsideChild := filepath.Join(outsideDir, "child.txt")
		fencebreakWrite(t, outsideChild, "outside child\n", 0o600)
		requireWorktreeSymlink(t, outsideDir, filepath.Join(wt, "outside-dir"))
		res, err := fencebreakCapture(t, ctx, repo, wt, branch)
		if err != nil || !res.Captured {
			t.Fatalf("Capture symlink directory: %+v %v", res, err)
		}
		names, err := run(ctx, wt, "git", "ls-tree", "-r", "--name-only", "HEAD")
		if err != nil || strings.Contains(names, "outside-dir/child.txt") {
			t.Fatalf("Capture followed outside directory symlink: %q (err=%v)", names, err)
		}
		data, err := os.ReadFile(outsideChild)
		if err != nil || string(data) != "outside child\n" {
			t.Fatalf("outside child changed: %q (err=%v)", data, err)
		}
	})

	for _, tc := range []struct {
		name     string
		filename string
	}{
		{name: "filename_newline", filename: "line one\nline two.txt"},
		{name: "filename_control", filename: "control-\x1b-name.txt"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS == "windows" {
				t.Skip("Win32 does not permit newline or control characters in file names")
			}
			ctx, repo, wt, branch := fencebreakLane(t, "fb_"+tc.name)
			fencebreakWrite(t, filepath.Join(wt, tc.filename), "strange name\n", 0o644)
			res, err := fencebreakCapture(t, ctx, repo, wt, branch)
			if err != nil || !res.Captured {
				t.Fatalf("Capture strange filename: %+v %v", res, err)
			}
			if res.FilesChanged != 1 {
				t.Fatalf("REAL FENCEBREAK PATH ACCOUNTING HOLE: FilesChanged=%d for one byte-exact path %q", res.FilesChanged, tc.filename)
			}
			names, err := run(ctx, wt, "git", "ls-tree", "-r", "-z", "--name-only", "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, name := range strings.Split(names, "\x00") {
				found = found || name == tc.filename
			}
			if !found {
				t.Fatalf("commit lacks byte-exact filename %q; NUL list=%q", tc.filename, names)
			}
		})
	}

	t.Run("git_pointer_rewrite", func(t *testing.T) {
		ctx, repo, wt, branch := fencebreakLane(t, "fb_git_pointer")
		canary := filepath.Join(t.TempDir(), "replacement-fired")
		replacement := filepath.Join(wt, ".replacement-repo")
		if _, err := run(ctx, replacement, "git", "init", "-q", "-b", branch); err == nil {
			t.Fatal("positive-control setup unexpectedly ran in an absent directory")
		}
		if err := os.MkdirAll(replacement, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := run(ctx, replacement, "git", "init", "-q", "-b", branch); err != nil {
			t.Fatal(err)
		}
		for _, kv := range [][2]string{{"user.email", "fb@example.invalid"}, {"user.name", "fencebreak"}, {"commit.gpgsign", "false"}} {
			fencebreakConfig(t, ctx, replacement, kv[0], kv[1])
		}
		hooks := plantHook(t, replacement, canary, "post-commit")
		fencebreakConfig(t, ctx, replacement, "core.hooksPath", hooks)
		fencebreakWrite(t, filepath.Join(replacement, "replacement.txt"), "replacement\n", 0o644)
		if _, err := run(ctx, replacement, "git", "add", "-A"); err != nil {
			t.Fatal(err)
		}
		gitRun(t, replacement, "commit", "-qm", "seed replacement")
		if err := os.Remove(canary); err != nil {
			t.Fatalf("post-commit positive control did not fire: %v", err)
		}
		gitFile := filepath.Join(wt, ".git")
		fencebreakWrite(t, gitFile, "gitdir: "+filepath.Join(replacement, ".git")+"\n", 0o644)
		fencebreakWrite(t, filepath.Join(replacement, "capture-me.txt"), "capture\n", 0o644)
		_, _ = fencebreakCapture(t, ctx, repo, wt, branch)
		requireCanaryAbsent(t, canary, "replacement .git pointer post-commit hook")
	})
}
