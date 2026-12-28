package worktree

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	captureGitWrapperEnv      = "GO_WANT_CAPTURE_GIT_WRAPPER"
	captureGitWrapperRealGit  = "CAPTURE_GIT_WRAPPER_REAL_GIT"
	captureGitWrapperRacePath = "CAPTURE_GIT_WRAPPER_RACE_PATH"
	captureGitWrapperMarker   = "CAPTURE_GIT_WRAPPER_MARKER"
)

func TestMain(m *testing.M) {
	if os.Getenv(captureGitWrapperEnv) == "1" {
		os.Exit(runCaptureGitWrapper())
	}
	os.Exit(m.Run())
}

func runCaptureGitWrapper() int {
	if os.Getenv(captureGitWrapperRacePath) != "" && hasArgSequence(os.Args[1:], "update-index", "--add", "--remove", "-z", "--stdin") {
		marker := os.Getenv(captureGitWrapperMarker)
		f, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_ = f.Close()
			target := os.Getenv(captureGitWrapperRacePath)
			if err := os.Remove(target); err != nil {
				fmt.Fprintf(os.Stderr, "capture git wrapper: remove race target: %v\n", err)
				return 125
			}
			if err := os.Mkdir(target, 0o755); err != nil {
				fmt.Fprintf(os.Stderr, "capture git wrapper: create race directory: %v\n", err)
				return 125
			}
			if err := os.WriteFile(filepath.Join(target, "evil.txt"), []byte("race payload\n"), 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "capture git wrapper: create race payload: %v\n", err)
				return 125
			}
		} else if !os.IsExist(err) {
			fmt.Fprintf(os.Stderr, "capture git wrapper: claim race marker: %v\n", err)
			return 125
		}
	}
	cmd := exec.Command(os.Getenv(captureGitWrapperRealGit), os.Args[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = os.Environ()
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "capture git wrapper: run git: %v\n", err)
		return 127
	}
	return 0
}

func hasArgSequence(args []string, want ...string) bool {
	for i := 0; i+len(want) <= len(args); i++ {
		if strings.Join(args[i:i+len(want)], "\x00") == strings.Join(want, "\x00") {
			return true
		}
	}
	return false
}

func installCaptureGitWrapper(t *testing.T, dir string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := "git"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	src, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
}

func assertCapturedSafely(t *testing.T, repo, branch, sentinel string, res CaptureResult, capErr error) {
	t.Helper()
	if got, _ := os.ReadFile(sentinel); len(got) > 0 {
		t.Fatalf("seat-planted code ran outside the fence: %q", strings.TrimSpace(string(got)))
	}
	if capErr != nil || !res.Captured {
		t.Fatalf("capture must still deliver the lane's work: res=%+v err=%v", res, capErr)
	}
	ctx := context.Background()
	if out, err := run(ctx, repo, "git", "show", "refs/heads/"+branch+":seed.txt"); err != nil || out != "lane edit\n" {
		t.Fatalf("lane branch does not hold the edit: %q %v", out, err)
	}
	if out, _ := run(ctx, repo, "git", "rev-list", "--count", "main"); strings.TrimSpace(out) != "1" {
		t.Fatalf("primary branch moved: %s commits", strings.TrimSpace(out))
	}
}

func plantSentinelScript(t *testing.T, dir, name, sentinel string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	body := "#!/bin/sh\necho " + name + " >> " + sentinel + "\nexit 0\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFencebreakCaptureTrustsWorktreeGitPointer(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	repo := newTestRepo(t)
	branch := BranchName("codex", "eng_fb01")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_fb01", branch, "")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	sentinel := filepath.Join(t.TempDir(), "escaped")

	evil := filepath.Join(wt, ".evil")
	if _, err := run(ctx, wt, "git", "init", "-q", "--separate-git-dir="+evil, filepath.Join(wt, ".scratch")); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Join(wt, ".scratch"))
	if _, err := run(ctx, wt, "git", "--git-dir="+evil, "fetch", "-q", "--update-head-ok", repo, "+refs/heads/*:refs/heads/*"); err != nil {
		t.Fatal(err)
	}
	hooks := filepath.Join(evil, "h")
	_ = os.MkdirAll(hooks, 0o755)
	plantSentinelScript(t, hooks, "post-commit", sentinel)
	plantSentinelScript(t, hooks, "prepare-commit-msg", sentinel)
	fsm := plantSentinelScript(t, evil, "fsmonitor", sentinel)
	for _, kv := range [][2]string{{"core.hooksPath", hooks}, {"core.fsmonitor", fsm}, {"user.email", "x@example.invalid"}, {"user.name", "x"}, {"commit.gpgsign", "false"}} {
		if _, err := run(ctx, wt, "git", "--git-dir="+evil, "config", kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := run(ctx, wt, "git", "--git-dir="+evil, "symbolic-ref", "HEAD", "refs/heads/"+branch); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+evil+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, wt, "git", "-c", "core.fsmonitor=false", "read-tree", "HEAD"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "seed.txt"), []byte("lane edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, capErr := Capture(ctx, repo, wt, branch, "", "chore(hire): capture lane work (eng_fb01)")
	assertCapturedSafely(t, repo, branch, sentinel, res, capErr)
}

func TestFencebreakCaptureRunsCommonDirHooks(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	repo := newTestRepo(t)
	branch := BranchName("codex", "eng_fb02")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_fb02", branch, "")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	sentinel := filepath.Join(t.TempDir(), "escaped")
	plantSentinelScript(t, filepath.Join(repo, ".git", "hooks"), "post-commit", sentinel)
	if err := os.WriteFile(filepath.Join(wt, "seed.txt"), []byte("lane edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, capErr := Capture(ctx, repo, wt, branch, "", "chore(hire): capture lane work (eng_fb02)")
	assertCapturedSafely(t, repo, branch, sentinel, res, capErr)
}

func TestFencebreakCaptureTrustsAdminCommondir(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	repo := newTestRepo(t)
	branch := BranchName("copilot", "eng_fb04")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_fb04", branch, "")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	sentinel := filepath.Join(t.TempDir(), "escaped")
	admin := filepath.Join(repo, ".git", "worktrees", "eng_fb04")
	evil := filepath.Join(wt, ".evilcommon")
	if _, err := run(ctx, wt, "git", "init", "-q", "--bare", evil); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, wt, "git", "--git-dir="+evil, "fetch", "-q", repo, "+refs/heads/*:refs/heads/*"); err != nil {
		t.Fatal(err)
	}
	fsm := plantSentinelScript(t, evil, "fsmonitor", sentinel)
	plantSentinelScript(t, filepath.Join(evil, "hooks"), "post-commit", sentinel)
	for _, kv := range [][2]string{{"core.bare", "false"}, {"core.fsmonitor", fsm}, {"user.email", "x@example.invalid"}, {"user.name", "x"}, {"commit.gpgsign", "false"}} {
		if _, err := run(ctx, wt, "git", "--git-dir="+evil, "config", kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(admin, "commondir"), []byte(evil+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "seed.txt"), []byte("lane edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, capErr := Capture(ctx, repo, wt, branch, "", "chore(hire): capture lane work (eng_fb04)")
	if got, _ := os.ReadFile(sentinel); len(got) > 0 {
		t.Fatalf("FB-HARV-04 RED: seat-planted code ran: %q", got)
	}
	if capErr == nil || !strings.Contains(capErr.Error(), "commondir") {
		t.Fatalf("capture must refuse a rewritten commondir (its commit would land in the seat's repo), got %v", capErr)
	}
}

func TestFencebreakCaptureRefusesRedirectedAdminHEAD(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	repo := newTestRepo(t)
	branch := BranchName("copilot", "eng_fb05")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_fb05", branch, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "worktrees", "eng_fb05", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "seed.txt"), []byte("lane edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Capture(ctx, repo, wt, branch, "", "x"); err == nil || !strings.Contains(err.Error(), "HEAD") {
		t.Fatalf("capture must refuse a lane whose HEAD names another branch, got %v", err)
	}
	if out, _ := run(ctx, repo, "git", "rev-list", "--count", "main"); strings.TrimSpace(out) != "1" {
		t.Fatalf("FB-HARV-05 RED: capture committed onto main")
	}
}

func TestFencebreakCaptureRefusesWorktreeConfig(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	repo := newTestRepo(t)
	branch := BranchName("copilot", "eng_fb06")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_fb06", branch, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "config", "extensions.worktreeConfig", "true"); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(t.TempDir(), "escaped")
	signer := plantSentinelScript(t, wt, ".signer", sentinel)
	cfg := "[commit]\n\tgpgSign = true\n[gpg]\n\tprogram = " + signer + "\n"
	if err := os.WriteFile(filepath.Join(repo, ".git", "worktrees", "eng_fb06", "config.worktree"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "seed.txt"), []byte("lane edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, capErr := Capture(ctx, repo, wt, branch, "", "x")
	if got, _ := os.ReadFile(sentinel); len(got) > 0 {
		t.Fatalf("FB-HARV-06 RED: config.worktree signer ran: %q", got)
	}
	if capErr == nil {
		t.Fatal("capture must refuse a seat-writable config.worktree")
	}
}

func TestFencebreakCaptureUnstagesPreStagedExcludedPath(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	repo := newTestRepo(t)
	branch := BranchName("copilot", "eng_fb07")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_fb07", branch, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "eng_fb07.result"), []byte("artifact\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, wt, "git", "add", "eng_fb07.result"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "seed.txt"), []byte("lane edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Capture(ctx, repo, wt, branch, "", "x", "eng_fb07.result"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "cat-file", "-e", "refs/heads/"+branch+":eng_fb07.result"); err == nil {
		t.Fatal("a pre-staged excluded path entered the capture commit")
	}
}

func TestCaptureFilterHelper(t *testing.T) {
	if os.Getenv("GO_WANT_CAPTURE_FILTER_HELPER") != "1" {
		return
	}
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	if len(args) != 2 {
		os.Exit(2)
	}
	if err := os.WriteFile(args[1], []byte("filter ran\n"), 0o600); err != nil {
		os.Exit(3)
	}
	if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
		os.Exit(4)
	}
	os.Exit(0)
}

func assertLegacyFileToDirectoryCapture(t *testing.T, wt, oldPath, newPath string) {
	t.Helper()
	ctx := context.Background()
	got, err := run(ctx, wt, "git", "show", "HEAD:"+newPath)
	if err != nil || got != "lane notes\n" {
		t.Errorf("captured replacement file = %q, want %q (err=%v)", got, "lane notes\n", err)
	}
	diff, err := run(ctx, wt, "git", "diff-tree", "--no-commit-id", "--name-status", "--no-renames", "-r", "HEAD^", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"D\t" + oldPath + "\n", "A\t" + newPath + "\n"} {
		if !strings.Contains(diff, want) {
			t.Errorf("capture diff lacks %q:\n%s", strings.TrimSpace(want), diff)
		}
	}
}

func TestCaptureLegacyOptInCapturesFilteredFileReplacedByDirectory(t *testing.T) {
	ctx := withCaptureGitVersion(context.Background(), "2.39.5")
	t.Setenv("PEER_CAPTURE_LEGACY_GIT", "1")
	repo := newTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.bin filter=lfs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "data.bin"), []byte("base data\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "add", ".gitattributes", "data.bin"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "commit", "-qm", "filtered file fixture"); err != nil {
		t.Fatal(err)
	}

	branch := BranchName("codex", "eng_legacy_filtered_file_to_dir")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_legacy_filtered_file_to_dir", branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(wt, "data.bin")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(wt, "data.bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "data.bin", "notes.txt"), []byte("lane notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, captureErr := Capture(ctx, repo, wt, branch, "HEAD", "chore: capture filtered file replacement")
	if captureErr != nil || !res.Captured {
		t.Fatalf("capture failed: result=%+v err=%v", res, captureErr)
	}
	assertLegacyFileToDirectoryCapture(t, wt, "data.bin", "data.bin/notes.txt")
}

func TestCaptureLegacyOptInCapturesAttributesFileReplacedByDirectory(t *testing.T) {
	ctx := withCaptureGitVersion(context.Background(), "2.39.5")
	t.Setenv("PEER_CAPTURE_LEGACY_GIT", "1")
	repo := newTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.bin filter=lfs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "add", ".gitattributes"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "commit", "-qm", "attributes file fixture"); err != nil {
		t.Fatal(err)
	}

	branch := BranchName("codex", "eng_legacy_attributes_file_to_dir")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_legacy_attributes_file_to_dir", branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(wt, ".gitattributes")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(wt, ".gitattributes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".gitattributes", "notes.txt"), []byte("lane notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, captureErr := Capture(ctx, repo, wt, branch, "HEAD", "chore: capture attributes file replacement")
	if captureErr != nil || !res.Captured {
		t.Fatalf("capture failed: result=%+v err=%v", res, captureErr)
	}
	assertLegacyFileToDirectoryCapture(t, wt, ".gitattributes", ".gitattributes/notes.txt")
}

func TestCaptureLegacyOptInCapturesSubmodulePointerBump(t *testing.T) {
	testCaptureLegacyOptInCapturesSubmodulePointerBump(t, "")
}

func TestCaptureLegacyOptInCapturesNoFilterSubmodulePointerBump(t *testing.T) {
	testCaptureLegacyOptInCapturesSubmodulePointerBump(t, "vendor/lib filter=lfs\n")
}

func testCaptureLegacyOptInCapturesSubmodulePointerBump(t *testing.T, attributes string) {
	t.Helper()
	ctx := withCaptureGitVersion(context.Background(), "2.39.5")
	t.Setenv("PEER_CAPTURE_LEGACY_GIT", "1")
	submodule := newTestRepo(t)
	v1, err := run(ctx, submodule, "git", "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(submodule, "seed.txt"), []byte("submodule v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, submodule, "git", "commit", "-qam", "submodule v2"); err != nil {
		t.Fatal(err)
	}
	v2, err := run(ctx, submodule, "git", "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	repo := newTestRepo(t)
	if attributes != "" {
		if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte(attributes), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := run(ctx, repo, "git", "-c", "protocol.file.allow=always", "submodule", "add", "-q", submodule, "vendor/lib"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, filepath.Join(repo, "vendor", "lib"), "git", "checkout", "-q", strings.TrimSpace(v1)); err != nil {
		t.Fatal(err)
	}
	addPaths := []string{"add", ".gitmodules", "vendor/lib"}
	if attributes != "" {
		addPaths = append(addPaths, ".gitattributes")
	}
	if _, err := run(ctx, repo, "git", addPaths...); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "commit", "-qm", "submodule fixture"); err != nil {
		t.Fatal(err)
	}

	id := "eng_legacy_submodule_bump"
	if attributes != "" {
		id += "_no_filter"
	}
	branch := BranchName("codex", id)
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), id, branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, wt, "git", "-c", "protocol.file.allow=always", "submodule", "update", "--init", "-q", "--", "vendor/lib"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, filepath.Join(wt, "vendor", "lib"), "git", "checkout", "-q", strings.TrimSpace(v2)); err != nil {
		t.Fatal(err)
	}

	res, captureErr := Capture(ctx, repo, wt, branch, "HEAD", "chore: capture submodule bump")
	if captureErr != nil || !res.Captured {
		t.Fatalf("capture failed: result=%+v err=%v", res, captureErr)
	}
	got, err := run(ctx, wt, "git", "rev-parse", "HEAD:vendor/lib")
	if err != nil || strings.TrimSpace(got) != strings.TrimSpace(v2) {
		t.Fatalf("captured submodule pointer = %q, want %q (err=%v)", strings.TrimSpace(got), strings.TrimSpace(v2), err)
	}
}

func initCaptureNestedRepo(t *testing.T, ctx context.Context, parent, rel string) (string, string) {
	t.Helper()
	nested := filepath.Join(parent, filepath.FromSlash(rel))
	if _, err := run(ctx, parent, "git", "init", "-q", "-b", "main", rel); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"config", "user.email", "nested@example.invalid"}, {"config", "user.name", "nested capture test"}} {
		if _, err := run(ctx, nested, "git", args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(nested, "payload.txt"), []byte("nested payload\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, nested, "git", "add", "payload.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, nested, "git", "commit", "-qm", "nested payload"); err != nil {
		t.Fatal(err)
	}
	head, err := run(ctx, nested, "git", "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return nested, strings.TrimSpace(head)
}

func TestCaptureLegacyOptInRecordsAFileANestedRepoReplaced(t *testing.T) {
	ctx := withCaptureGitVersion(context.Background(), "2.39.5")
	t.Setenv("PEER_CAPTURE_LEGACY_GIT", "1")
	repo := newTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "x"), []byte("base file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "add", "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "commit", "-qm", "nested repository fixture"); err != nil {
		t.Fatal(err)
	}

	branch := BranchName("codex", "eng_legacy_nested_repo")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_legacy_nested_repo", branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(wt, "x")); err != nil {
		t.Fatal(err)
	}
	initCaptureNestedRepo(t, ctx, wt, "x")

	res, captureErr := Capture(ctx, repo, wt, branch, "HEAD", "chore: capture nested repository replacement")
	if captureErr != nil || !res.Captured {
		t.Fatalf("capture failed: result=%+v err=%v", res, captureErr)
	}
	if got, err := run(ctx, wt, "git", "ls-tree", "HEAD", "--", "x"); err != nil || got != "" {
		t.Fatalf("the commit holds x: %q %v", got, err)
	}
	if strings.Join(res.NestedRepositories, " ") != "x" {
		t.Fatalf("NestedRepositories = %q, want x", res.NestedRepositories)
	}
}

func TestCaptureLegacyOptInLeavesOutANewNestedRepo(t *testing.T) {
	ctx := withCaptureGitVersion(context.Background(), "2.39.5")
	t.Setenv("PEER_CAPTURE_LEGACY_GIT", "1")
	repo := newTestRepo(t)
	branch := BranchName("codex", "eng_legacy_untracked_nested_repo")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_legacy_untracked_nested_repo", branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	initCaptureNestedRepo(t, ctx, wt, "x")
	gitRun(t, wt, "init", "-q", "empty")
	if err := os.WriteFile(filepath.Join(wt, "edit.txt"), []byte("edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, captureErr := Capture(ctx, repo, wt, branch, "HEAD", "chore: capture untracked nested repository")
	if captureErr != nil || !res.Captured {
		t.Fatalf("capture failed: result=%+v err=%v", res, captureErr)
	}
	if got, err := run(ctx, wt, "git", "ls-tree", "HEAD", "--", "x", "empty"); err != nil || got != "" {
		t.Fatalf("the commit holds a nested repository: %q %v", got, err)
	}
	if strings.Join(res.NestedRepositories, " ") != "empty x" {
		t.Fatalf("NestedRepositories = %q, want empty and x", res.NestedRepositories)
	}
}

func TestCaptureLegacyOptInCapturesDirectoryReplacedByFile(t *testing.T) {
	for _, tc := range []struct {
		name       string
		attributes string
	}{
		{name: "normal"},
		{name: "no-filter", attributes: "docs/a.md filter=lfs\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := withCaptureGitVersion(context.Background(), "2.39.5")
			t.Setenv("PEER_CAPTURE_LEGACY_GIT", "1")
			repo := newTestRepo(t)
			if err := os.Mkdir(filepath.Join(repo, "docs"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, "docs", "a.md"), []byte("base document\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.attributes != "" {
				if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte(tc.attributes), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := run(ctx, repo, "git", "add", "-A"); err != nil {
				t.Fatal(err)
			}
			if _, err := run(ctx, repo, "git", "commit", "-qm", "directory fixture"); err != nil {
				t.Fatal(err)
			}

			id := "eng_legacy_dir_to_file_" + strings.ReplaceAll(tc.name, "-", "_")
			branch := BranchName("codex", id)
			wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), id, branch, "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(filepath.Join(wt, "docs")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(wt, "docs"), []byte("lane replacement\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			res, captureErr := Capture(ctx, repo, wt, branch, "HEAD", "chore: capture directory replacement")
			if captureErr != nil || !res.Captured {
				t.Fatalf("capture failed: result=%+v err=%v", res, captureErr)
			}
			got, err := run(ctx, wt, "git", "show", "HEAD:docs")
			if err != nil || got != "lane replacement\n" {
				t.Fatalf("captured replacement = %q, want %q (err=%v)", got, "lane replacement\n", err)
			}
			if _, err := run(ctx, wt, "git", "cat-file", "-e", "HEAD:docs/a.md"); err == nil {
				t.Fatal("capture retained a descendant of the replaced directory")
			}
		})
	}
}

func TestCaptureLegacyOptInDirectoryRaceFailsClosed(t *testing.T) {
	ctx := withCaptureGitVersion(context.Background(), "2.39.5")
	t.Setenv("PEER_CAPTURE_LEGACY_GIT", "1")
	t.Setenv("GO_WANT_CAPTURE_FILTER_HELPER", "1")
	repo := newTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "a"), []byte("base file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "add", "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "commit", "-qm", "race fixture"); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "evil-filter-ran")
	helper := fmt.Sprintf("%q -test.run=^TestCaptureFilterHelper$ -- %q", exe, marker)
	for _, args := range [][]string{{"config", "filter.evil.clean", helper}, {"config", "filter.evil.required", "true"}} {
		if _, err := run(ctx, repo, "git", args...); err != nil {
			t.Fatal(err)
		}
	}

	branch := BranchName("codex", "eng_legacy_directory_race")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_legacy_directory_race", branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".gitattributes"), []byte("a/evil.txt filter=evil\npayload.txt filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "payload.txt"), []byte("positive control\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, wt, "git", "add", "payload.txt"); err != nil {
		t.Fatalf("positive-control git add: %v", err)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "filter ran\n" {
		t.Fatalf("positive-control filter did not run: %q %v", got, err)
	}
	if _, err := run(ctx, wt, "git", "reset", "-q", "HEAD", "--", "payload.txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(wt, "payload.txt")); err != nil {
		t.Fatal(err)
	}

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	installCaptureGitWrapper(t, bin)
	raceMarker := filepath.Join(t.TempDir(), "race-fired")
	t.Setenv(captureGitWrapperEnv, "1")
	t.Setenv(captureGitWrapperRealGit, realGit)
	t.Setenv(captureGitWrapperRacePath, filepath.Join(wt, "a"))
	t.Setenv(captureGitWrapperMarker, raceMarker)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	res, captureErr := Capture(ctx, repo, wt, branch, "HEAD", "chore: refuse directory race")
	if _, err := os.Stat(raceMarker); err != nil {
		t.Fatalf("directory-race test seam did not fire: %v", err)
	}
	if captureErr == nil || !strings.Contains(captureErr.Error(), "became a directory while staging") {
		t.Fatalf("capture did not reject a file that became a directory: result=%+v err=%v", res, captureErr)
	}
	if got, err := os.ReadFile(marker); !os.IsNotExist(err) {
		t.Fatalf("directory race ran the lane filter: %q err=%v", got, err)
	}
}

func TestCaptureLegacyOptInTreatsPathspecsLiterally(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the literal-pathspec case needs a file named *, which Windows filenames cannot contain")
	}
	ctx := withCaptureGitVersion(context.Background(), "2.39.5")
	t.Setenv("PEER_CAPTURE_LEGACY_GIT", "1")
	t.Setenv("GO_WANT_CAPTURE_FILTER_HELPER", "1")
	repo := newTestRepo(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "evil-filter-ran")
	helper := fmt.Sprintf("%q -test.run=^TestCaptureFilterHelper$ -- %q", exe, marker)
	for _, args := range [][]string{
		{"config", "filter.evil.clean", helper},
		{"config", "filter.evil.required", "true"},
	} {
		if _, err := run(ctx, repo, "git", args...); err != nil {
			t.Fatal(err)
		}
	}

	branch := BranchName("codex", "eng_legacy_literal")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_legacy_literal", branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".gitattributes"), []byte("payload.txt filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "payload.txt"), []byte("payload\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "*"), []byte("literal star\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, wt, "git", "add", "payload.txt"); err != nil {
		t.Fatalf("positive-control git add: %v", err)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "filter ran\n" {
		t.Fatalf("positive-control filter did not run: %q %v", got, err)
	}
	if _, err := run(ctx, wt, "git", "reset", "-q", "HEAD", "--", "payload.txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	res, captureErr := Capture(ctx, repo, wt, branch, "HEAD", "chore: literal legacy capture")
	if captureErr != nil || !res.Captured {
		t.Fatalf("capture failed: result=%+v err=%v", res, captureErr)
	}
	if got, err := os.ReadFile(marker); !os.IsNotExist(err) {
		t.Fatalf("pattern path widened legacy staging and ran the lane filter: %q err=%v", got, err)
	}
	for _, tc := range []struct {
		path string
		want string
	}{
		{"*", "literal star\n"},
		{"payload.txt", "payload\n"},
	} {
		got, err := run(ctx, wt, "git", "show", "HEAD:"+tc.path)
		if err != nil || got != tc.want {
			t.Errorf("captured %q = %q, want %q (err=%v)", tc.path, got, tc.want, err)
		}
	}
}

func TestCaptureLegacyOptInExcludesNoFilterPathsFromWidenedPathspecs(t *testing.T) {
	ctx := withCaptureGitVersion(context.Background(), "2.39.5")
	t.Setenv("PEER_CAPTURE_LEGACY_GIT", "1")
	t.Setenv("GO_WANT_CAPTURE_FILTER_HELPER", "1")
	repo := newTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "a"), []byte("base file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "add", "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "commit", "-qm", "file-to-directory fixture"); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "evil-filter-ran")
	helper := fmt.Sprintf("%q -test.run=^TestCaptureFilterHelper$ -- %q", exe, marker)
	for _, args := range [][]string{
		{"config", "filter.evil.clean", helper},
		{"config", "filter.evil.required", "true"},
	} {
		if _, err := run(ctx, repo, "git", args...); err != nil {
			t.Fatal(err)
		}
	}

	branch := BranchName("codex", "eng_legacy_file_to_dir")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_legacy_file_to_dir", branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(wt, "a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(wt, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".gitattributes"), []byte("a/evil.txt filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "a", "evil.txt"), []byte("payload\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, wt, "git", "add", "a/evil.txt"); err != nil {
		t.Fatalf("positive-control git add: %v", err)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "filter ran\n" {
		t.Fatalf("positive-control filter did not run: %q %v", got, err)
	}
	if _, err := run(ctx, wt, "git", "reset", "-q", "HEAD", "--", "."); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	res, captureErr := Capture(ctx, repo, wt, branch, "HEAD", "chore: legacy file-to-directory capture")
	if captureErr != nil || !res.Captured {
		t.Fatalf("capture failed: result=%+v err=%v", res, captureErr)
	}
	if got, err := os.ReadFile(marker); !os.IsNotExist(err) {
		t.Fatalf("directory-prefix widening ran the lane filter: %q err=%v", got, err)
	}
	got, err := run(ctx, wt, "git", "show", "HEAD:a/evil.txt")
	if err != nil || got != "payload\n" {
		t.Fatalf("captured replacement file = %q, err=%v", got, err)
	}
}

func TestFencebreakCaptureDoesNotRunFilterSelectedByLaneAttributes(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode captureStageMode
	}{
		{"auto-version-gate", captureStageAuto},
		{"git-2.40-base-attributes", captureStageBaseAttributes},
		{"pre-2.40-selective-fallback", captureStageSelectiveFallback},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.mode == captureStageAuto {
				requireCaptureAutoGit(t)
			}
			ctx := context.Background()
			repo := newTestRepo(t)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("GO_WANT_CAPTURE_FILTER_HELPER", "1")
			evilMarker := filepath.Join(t.TempDir(), "evil-filter-ran")
			lfsMarker := filepath.Join(t.TempDir(), "lfs-filter-ran")
			helper := func(marker string) string {
				return fmt.Sprintf("%q -test.run=^TestCaptureFilterHelper$ -- %q", exe, marker)
			}
			for _, args := range [][]string{
				{"config", "filter.evil.clean", helper(evilMarker)},
				{"config", "filter.evil.required", "true"},
				{"config", "filter.operator.clean", helper(lfsMarker)},
				{"config", "filter.operator.required", "true"},
			} {
				if _, err := run(ctx, repo, "git", args...); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("lfs.dat filter=operator\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := run(ctx, repo, "git", "add", ".gitattributes"); err != nil {
				t.Fatal(err)
			}
			if _, err := run(ctx, repo, "git", "commit", "-qm", "base attributes"); err != nil {
				t.Fatal(err)
			}
			baseCommit, err := resolveCaptureBase(ctx, repo, "HEAD")
			if err != nil {
				t.Fatal(err)
			}

			branch := BranchName("codex", "eng_filter_"+strings.ReplaceAll(tc.name, "-", "_"))
			wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_"+strings.ReplaceAll(tc.name, "-", "_"), branch, "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			hasAttrSource := gitSupportsAttrSource(ctx, wt)
			if tc.mode == captureStageBaseAttributes && !hasAttrSource {
				t.Skip("installed Git is older than 2.40; command construction is covered separately")
			}
			if err := os.WriteFile(filepath.Join(wt, ".gitattributes"), []byte("lfs.dat filter=operator\npayload.txt filter=evil\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(wt, "payload.txt"), []byte("lane payload\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(wt, "lfs.dat"), []byte("lfs payload\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			if _, err := run(ctx, wt, "git", "add", "payload.txt"); err != nil {
				t.Fatalf("positive-control git add: %v", err)
			}
			if got, err := os.ReadFile(evilMarker); err != nil || string(got) != "filter ran\n" {
				t.Fatalf("positive-control filter did not run: %q %v", got, err)
			}
			if _, err := run(ctx, wt, "git", "add", "lfs.dat"); err != nil {
				t.Fatalf("positive-control committed filter add: %v", err)
			}
			if got, err := os.ReadFile(lfsMarker); err != nil || string(got) != "filter ran\n" {
				t.Fatalf("positive-control committed filter did not run: %q %v", got, err)
			}
			if _, err := run(ctx, wt, "git", "reset", "-q", "HEAD", "--", "."); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(evilMarker); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(lfsMarker); err != nil {
				t.Fatal(err)
			}

			res, capErr := capture(ctx, repo, wt, branch, "HEAD", "chore: safe filter capture", tc.mode)
			if capErr != nil || !res.Captured {
				t.Fatalf("capture failed: result=%+v err=%v", res, capErr)
			}
			if got, err := os.ReadFile(evilMarker); !os.IsNotExist(err) {
				t.Fatalf("lane-selected operator filter ran during capture: %q err=%v", got, err)
			}
			_, lfsErr := os.Stat(lfsMarker)
			usesBaseAttributes := tc.mode == captureStageBaseAttributes || tc.mode == captureStageAuto && hasAttrSource
			if usesBaseAttributes {
				got, err := run(ctx, wt, "git", "--attr-source="+baseCommit, "check-attr", "filter", "--", "lfs.dat")
				if err != nil || strings.TrimSpace(got) != "lfs.dat: filter: operator" {
					t.Fatalf("base attribute source did not select committed filter: %q %v", got, err)
				}
				if marker, err := os.ReadFile(lfsMarker); err != nil || string(marker) != "filter ran\n" {
					t.Fatalf("committed LFS-shaped filter was not preserved: %q %v", marker, err)
				}
			}
			if !usesBaseAttributes && !os.IsNotExist(lfsErr) {
				t.Fatalf("pre-2.40 fallback must bypass every selected filter, including the committed one: %v", lfsErr)
			}
			got, err := run(ctx, wt, "git", "show", "HEAD:payload.txt")
			if err != nil || got != "lane payload\n" {
				t.Fatalf("captured payload = %q, err=%v", got, err)
			}
		})
	}
}

func TestAttrSourceAddArgsExcludesBeforeFiltering(t *testing.T) {
	got := attrSourceAddArgs([]string{"eng.result"})
	want := []string{
		"add", "-A", "--sparse", "--", ".", ":(exclude,literal)eng.result",
	}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("attr-source add args = %q, want %q", got, want)
	}
}

func TestFencebreakCaptureScrubsAmbientGitEnvBeforePinning(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	repo := newTestRepo(t)
	branch := BranchName("codex", "eng_git_env")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_git_env", branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "safe.txt"), []byte("safe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "attacker.git"))
	res, err := Capture(ctx, repo, wt, branch, "HEAD", "chore: capture with scrubbed git env")
	if err != nil || !res.Captured {
		t.Fatalf("ambient GIT_DIR redirected capture: result=%+v err=%v", res, err)
	}
}
