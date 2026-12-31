package worktree

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/standin"
)

type lanePin struct {
	path   string
	admin  string
	common string
}

type lanePinKey struct{}

func pinLane(ctx context.Context, repoRoot, path string) (context.Context, error) {
	if pin, ok := ctx.Value(lanePinKey{}).(lanePin); ok && pin.path == path {
		return ctx, nil
	}
	if insideDir(repoRoot, path) {
		return ctx, fmt.Errorf("%s is a job's own folder, and the job may have changed which repository it belongs to; %s", path, runFrom(path))
	}
	admin, common, err := trustedAdminDir(ctx, repoRoot, path)
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, lanePinKey{}, lanePin{path: path, admin: admin, common: common}), nil
}

func runFrom(path string) string {
	from := filepath.Dir(recordedRepository(path))
	if from == "." {
		from = enclosingCheckout(filepath.Dir(resolvePath(path)))
	}
	if from == "" {
		return fromYourProject
	}
	return "run this command from " + from
}

// LinkedWorktreeIndexLockPath returns the index lock path in the linked
// worktree's operator-owned admin directory. It does not consult path/.git:
// that pointer is writable by a worktree-fenced seat and must not decide
// which repository-admin file an orchestrator may remove.
func LinkedWorktreeIndexLockPath(ctx context.Context, repoRoot, path string) (string, error) {
	admin, _, err := trustedAdminDir(ctx, repoRoot, path)
	if err != nil {
		return "", err
	}
	return filepath.Join(admin, "index.lock"), nil
}

func trustedAdminDir(ctx context.Context, repoRoot, path string) (admin, common string, err error) {
	admin, common, err = findAdminDir(ctx, repoRoot, path)
	if err == nil && !settingsCopied(ctx, admin, common) {
		return "", "", fmt.Errorf("worktree: pin lane: refusing %s/config.worktree, which an agent can write on some fences and which differs from the repository's own", admin)
	}
	return admin, common, err
}

func settingsCopied(ctx context.Context, admin, common string) bool {
	if _, err := os.Lstat(filepath.Join(admin, "config.worktree")); os.IsNotExist(err) {
		return true
	}
	list := func(dir string) ([]string, error) {
		text, err := readSmallRegular(filepath.Join(dir, "config.worktree"))
		if err != nil {
			return nil, err
		}
		cmd := standin.Git(ctx, "config", "--file", "-", "--no-includes", "--list", "-z")
		cmd.Dir, cmd.Env, cmd.Stdin = common, seatfile.WithoutGitEnv(os.Environ()), strings.NewReader(text+"\n")
		out, err := cmd.Output()
		return splitNUL(string(out)), err
	}
	folder, err1 := list(admin)
	repository, err2 := list(common)
	return err1 == nil && err2 == nil && !slices.ContainsFunc(folder, func(setting string) bool {
		name, _, _ := strings.Cut(setting, "\n")
		return strings.HasPrefix(name, "include") || name == "core.worktree" || name == "core.bare" || !slices.Contains(repository, setting)
	})
}

func findAdminDir(ctx context.Context, repoRoot, path string) (admin, common string, err error) {
	out, err := runBootstrapGit(ctx, repoRoot, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", "", fmt.Errorf("worktree: pin lane: resolve common dir of %s: %w", repoRoot, err)
	}
	common = strings.TrimSpace(out)
	want, err := os.Lstat(path)
	if err == nil && seatfile.IsJunction(want.Mode()) {
		err = junctionError(path)
	} else if err == nil {
		want, err = os.Stat(path)
	}
	if err != nil {
		return "", "", fmt.Errorf("worktree: pin lane: %w", err)
	}
	entries, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil {
		return "", "", fmt.Errorf("worktree: pin lane: %s has no linked worktrees: %w", common, err)
	}
	var matches []string
	for _, e := range entries {
		candidate := filepath.Join(common, "worktrees", e.Name())
		if fi, err := os.Lstat(candidate); err != nil || !fi.IsDir() {
			continue
		}
		back, err := readSmallRegular(filepath.Join(candidate, "gitdir"))
		if err != nil {
			continue
		}
		if !filepath.IsAbs(back) {
			back = filepath.Join(candidate, back)
		}
		if filepath.Base(back) != ".git" {
			continue
		}
		if got, err := os.Stat(filepath.Dir(back)); err == nil && os.SameFile(got, want) {
			matches = append(matches, candidate)
		}
	}
	if len(matches) != 1 {
		return "", "", fmt.Errorf("worktree: pin lane: %s matches %d linked worktrees of %s, want exactly 1", path, len(matches), repoRoot)
	}
	return matches[0], common, nil
}

func runBootstrapGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := standin.Git(ctx, args...)
	cmd.Dir = dir
	cmd.Env = append(seatfile.WithoutGitEnv(os.Environ()), "LC_ALL=C", "GIT_GRAFT_FILE="+os.DevNull)
	cmd.Env = append(cmd.Env, seatfile.NoFetch...)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out.String(), nil
}

func readSmallRegular(p string) (string, error) {
	f, err := seatfile.Open(filepath.Dir(p), filepath.Base(p))
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err == nil && len(b) > 4096 {
		err = fmt.Errorf("worktree: %s is not a small file", p)
	}
	return strings.TrimSpace(string(b)), err
}

func checkLaneHEAD(ctx context.Context, branchName string) error {
	pin, ok := ctx.Value(lanePinKey{}).(lanePin)
	if !ok {
		return nil
	}
	cd, err := readSmallRegular(filepath.Join(pin.admin, "commondir"))
	if err != nil {
		return fmt.Errorf("worktree: lane commondir: %w", err)
	}
	if !filepath.IsAbs(cd) {
		cd = filepath.Join(pin.admin, cd)
	}
	got, err1 := os.Stat(cd)
	want, err2 := os.Stat(pin.common)
	if err1 != nil || err2 != nil || !os.SameFile(got, want) {
		return fmt.Errorf("worktree: lane commondir %q is not the repository's common dir %q; refusing", cd, pin.common)
	}
	head, err := readSmallRegular(filepath.Join(pin.admin, "HEAD"))
	if err != nil {
		return fmt.Errorf("worktree: lane HEAD: %w", err)
	}
	if want := "ref: refs/heads/" + branchName; head != want {
		return fmt.Errorf("worktree: lane HEAD is %q, want %q; refusing to commit onto another ref", head, want)
	}
	return nil
}

func pinnedGit(ctx context.Context, dir, name string, args, env []string) ([]string, []string, bool) {
	pin, ok := ctx.Value(lanePinKey{}).(lanePin)
	if !ok || name != "git" || filepath.Clean(dir) != filepath.Clean(pin.path) {
		return args, env, false
	}
	source, _ := ctx.Value(captureAttrSourceKey{}).(string)
	args, env = pin.apply(source, args, env)
	return args, env, true
}
