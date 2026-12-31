package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/standin"
)

// Lane is a hire's checkout, addressed through the repository that made it.
//
// Every byte under the checkout is the seat's, including its .git pointer and
// any repository nested inside it. Git runs programs that a repository's config
// names, so peer must neither follow that pointer nor let Git start a second
// Git inside the checkout. A Lane is the only way to run Git there.
type Lane struct{ pin lanePin }

// OpenLane ignores an anchor inside path: the seat could have written it.
func OpenLane(ctx context.Context, path string, anchors ...string) (Lane, error) {
	err := errors.New("no trusted repository to look in")
	for _, anchor := range anchors {
		if insideDir(anchor, path) {
			continue
		}
		admin, common, adminErr := trustedAdminDir(ctx, anchor, path)
		if adminErr == nil {
			return Lane{lanePin{path: path, admin: admin, common: common}}, nil
		}
		err = adminErr
	}
	return Lane{}, fmt.Errorf("worktree: open %s: %w", path, err)
}

// AdminDir is the lane's own folder in the repository that made it.
func (l Lane) AdminDir() string { return l.pin.admin }

func insideDir(p, dir string) bool {
	abs, err := filepath.Abs(p)
	if err != nil {
		return true
	}
	rel, err := filepath.Rel(resolvePath(dir), resolvePath(abs))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (l Lane) Command(ctx context.Context, args ...string) *exec.Cmd {
	args, extra := l.pin.apply("", args, nil)
	cmd := standin.Git(ctx, args...)
	cmd.Dir = l.pin.path
	cmd.Env = append(append(seatfile.WithoutGitEnv(os.Environ()), "LC_ALL=C"), extra...)
	return cmd
}

func (l Lane) Output(ctx context.Context, args ...string) (string, error) {
	ctx = context.WithValue(ctx, lanePinKey{}, l.pin)
	out, err := runPhysicalGit(ctx, l.pin.path, append([]string{"--no-optional-locks"}, args...)...)
	return strings.TrimSpace(out), err
}

// LineEndings copies the user's line-ending settings to a Git that skips their config, which can name programs to run. Git for Windows sets core.autocrlf there, and without it every file checked out with CRLF looks changed.
func (l Lane) LineEndings(ctx context.Context) []string {
	var args []string
	for key, allowed := range map[string][]string{"core.autocrlf": {"true", "false", "input"}, "core.eol": {"lf", "crlf", "native"}} {
		value, _ := l.Output(ctx, "config", "--get", key)
		if value = strings.ToLower(value); slices.Contains(allowed, value) {
			args = append(args, "-c", key+"="+value)
		}
	}
	return args
}

func (l Lane) Status(ctx context.Context) (string, error) {
	return authoritativeStatus(context.WithValue(ctx, lanePinKey{}, l.pin), l.pin.path)
}

// CheckPointer refuses a lane whose .git no longer names its own admin
// directory. A seat's own Git, and the vendor CLI around it, still follow it.
func (l Lane) CheckPointer() error {
	target, err := pointerTarget(l.pin.path)
	if err != nil {
		return fmt.Errorf("worktree: %s: its .git file was replaced: %w", l.pin.path, err)
	}
	got, err1 := os.Stat(target)
	want, err2 := os.Stat(l.pin.admin)
	if err1 != nil || err2 != nil || !os.SameFile(got, want) {
		return fmt.Errorf("worktree: %s: its .git file no longer points to this repository", l.pin.path)
	}
	return nil
}

func pointerTarget(top string) (string, error) {
	raw, err := readSmallRegular(filepath.Join(top, ".git"))
	if err != nil {
		return "", err
	}
	target, ok := strings.CutPrefix(raw, "gitdir:")
	if !ok {
		return "", errors.New("not a gitdir file")
	}
	if target = strings.TrimSpace(target); !filepath.IsAbs(target) {
		target = filepath.Join(top, target)
	}
	return target, nil
}

// CheckLink refuses a link at the top of the lane that base does not hold, and returns where one leads that it does.
func (l Lane) CheckLink(ctx context.Context, base, name string) (string, error) {
	target, err := os.Readlink(filepath.Join(l.pin.path, name))
	if err != nil {
		return "", nil
	}
	entry, treeErr := l.Output(ctx, "ls-tree", base, "--", name)
	want, blobErr := l.Output(ctx, "cat-file", "blob", base+":"+name)
	if base == "" || treeErr != nil || blobErr != nil || !strings.HasPrefix(entry, "120000 ") || want != filepath.ToSlash(target) {
		return "", fmt.Errorf("worktree: %s: the hire made %s a link to %q. Remove that link and try again, or start a new job", l.pin.path, name, target)
	}
	return target, nil
}

func (p lanePin) apply(attrSource string, args, env []string) ([]string, []string) {
	global := []string{"-c", seatfile.NoHooks, "-c", "core.fsmonitor=false", "-c", "commit.gpgSign=false", "-c", "submodule.recurse=false"}
	if attrSource != "" {
		global = append(global, "--attr-source="+attrSource)
	}
	args = append(global, withoutNestedGit(args)...)
	return args, append(append([]string(nil), env...), "GIT_DIR="+p.admin, "GIT_COMMON_DIR="+p.common, "GIT_WORK_TREE="+p.path)
}

func withoutNestedGit(args []string) []string {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-c" || args[i] == "-C":
			i++
		case strings.HasPrefix(args[i], "-"):
		case args[i] == "diff":
			return insertArgs(args, i+1, "--ignore-submodules=dirty", "--submodule=short")
		case args[i] == "status":
			return insertArgs(args, i+1, "--ignore-submodules=dirty")
		default:
			return args
		}
	}
	return args
}

func insertArgs(args []string, at int, extra ...string) []string {
	return append(append(append([]string(nil), args[:at]...), extra...), args[at:]...)
}

func CallerGit(ctx context.Context, dir string, args ...string) *exec.Cmd {
	abs, err := filepath.Abs(dir)
	if top := hireFolder(resolvePath(abs)); err == nil && top != "" {
		lane, err := callerLane(ctx, abs, top)
		if err != nil {
			return &exec.Cmd{Err: err}
		}
		cmd := lane.Command(ctx, args...)
		cmd.Dir = abs
		return cmd
	}
	cmd := standin.Git(ctx, append([]string{"-C", dir, "-c", "core.fsmonitor=false", "-c", seatfile.NoHooks}, withoutNestedGit(args)...)...)
	cmd.Env = os.Environ()
	return cmd
}

const fromYourProject = "run peer from your project"

func callerLane(ctx context.Context, dir, top string) (Lane, error) {
	if enclosingCheckout(resolvePath(dir)) != top {
		return Lane{}, fmt.Errorf("%s is in a folder that peer made for a job, and it isn't that job's own checkout, so peer won't run Git there; %s", dir, fromYourProject)
	}
	for _, anchor := range []string{filepath.Dir(top), recordedRepository(top)} {
		if anchor == "" {
			continue
		}
		admin, common, err := findAdminDir(ctx, anchor, top)
		if err != nil {
			continue
		}
		if !settingsCopied(ctx, admin, common) {
			return Lane{}, fmt.Errorf("%s: a job may have changed this folder's Git settings, because %s differs from your repository's own; %s", top, filepath.Join(admin, "config.worktree"), fromYourProject)
		}
		return Lane{lanePin{path: top, admin: admin, common: common}}, nil
	}
	message := fmt.Sprintf("%s is a folder that peer made for a job, and peer can't check which repository it belongs to; %s", top, fromYourProject)
	if target, err := pointerTarget(top); err == nil && missing(target) {
		message += fmt.Sprintf(`. If you moved the project, run git worktree repair "%s" there first`, top)
	}
	return Lane{}, errors.New(message)
}

func missing(path string) bool {
	_, err := os.Stat(path)
	return os.IsNotExist(err)
}

// CheckCaller refuses a job's folder in which plain Git would use a repository the hire chose.
func CheckCaller(ctx context.Context, dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	top := hireFolder(resolvePath(abs))
	if top == "" {
		return nil
	}
	lane, err := callerLane(ctx, abs, top)
	if err == nil && lane.CheckPointer() != nil {
		err = fmt.Errorf("%s: its .git file no longer points to the repository that made it, and a job may have changed it; %s. To restore the file, run git worktree repair there, or delete the folder and run git worktree prune", top, fromYourProject)
	}
	return err
}

var (
	hireID = regexp.MustCompile(`^eng_[0-9abcdefghjkmnpqrstvwxyz]{26}$`)
	askAt  = regexp.MustCompile(`^ask-[0-9]+$`)
)

// hireFolder is the outermost folder on dir's path that peer named for a hire or an ask --at. A seat can't rename one.
func hireFolder(dir string) (top string) {
	for parent := filepath.Dir(dir); parent != dir; dir, parent = parent, filepath.Dir(parent) {
		name, in := diskName(dir), diskName(parent)
		if hireID.MatchString(name) || strings.HasPrefix(name, "eng_") && in == "worktrees" && diskName(filepath.Dir(parent)) == ".peerrobots" ||
			askAt.MatchString(name) && (in == "ask-at" || samePlace(parent, os.Getenv("PEER_ASK_AT_WORKTREE_ROOT"))) {
			top = dir
		}
	}
	return top
}

// diskName is the last part of dir, in lower case where the disk finds dir under that spelling too.
func diskName(dir string) string {
	name := filepath.Base(dir)
	if lower := strings.ToLower(name); lower != name && samePlace(dir, filepath.Join(filepath.Dir(dir), lower)) {
		return lower
	}
	return name
}

func samePlace(a, b string) bool {
	if b == "" {
		return false
	}
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

func recordPath(top string) string {
	return filepath.Join(filepath.Dir(top), "."+filepath.Base(top)+".repository")
}

// Remember notes, where a job can't write, which repository made a new folder outside itself.
func Remember(path string) {
	seatfile.TrustGit(path)
	admin := seatfile.AdminDir(path)
	common := filepath.Dir(filepath.Dir(admin))
	if admin == "" || insideDir(path, filepath.Dir(common)) {
		return
	}
	_ = fsutil.WriteFile(recordPath(path), []byte(common+"\n"), 0o600)
}

func Forget(path string) {
	if missing(path) {
		_ = os.Remove(recordPath(path))
	}
}

func recordedRepository(top string) string {
	common, err := readSmallRegular(recordPath(top))
	if err != nil || !filepath.IsAbs(common) || insideDir(common, top) {
		return ""
	}
	return common
}

func enclosingCheckout(dir string) string {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func nestedRepositories(ctx context.Context, path string) ([]string, error) {
	modes, err := captureIndexModes(ctx, path)
	if err != nil {
		return nil, err
	}
	out, err := run(ctx, path, "git", "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil, fmt.Errorf("list nested repositories: %w", err)
	}
	var nested []string
	for _, rel := range splitNUL(out) {
		if rel, ok := strings.CutSuffix(rel, "/"); ok {
			nested = append(nested, rel)
		}
	}
	for rel, mode := range modes {
		if mode != "160000" {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(path, filepath.FromSlash(rel)))
		if err == nil && len(entries) == 0 || capturePathMissing(err) {
			continue
		}
		nested = append(nested, rel)
	}
	sort.Strings(nested)
	return nested, nil
}
