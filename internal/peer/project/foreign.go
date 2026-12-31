package project

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

func checkoutAbove(dir string) string {
	home, err := os.UserHomeDir()
	if err == nil {
		home, err = seatfile.RealPath(home)
	}
	for up := filepath.Dir(dir); up != dir; dir, up = up, filepath.Dir(up) {
		if err == nil && holds(up, home) || aroundWindowsHome(up) {
			return ""
		}
		if _, err := os.Lstat(filepath.Join(up, ".git")); err == nil {
			return up
		}
	}
	return ""
}

type ForeignError struct {
	Git    string
	Stores []string
	Link   string
}

func (e *ForeignError) Error() string {
	if len(e.Stores) == 0 {
		return fmt.Sprintf("%s is not part of a layout that Git makes, and could lead to another repository", e.Link)
	}
	var quoted []string
	for _, store := range e.Stores {
		quoted = append(quoted, strconv.Quote(store))
	}
	return fmt.Sprintf("it borrows objects from %s, and peer can't tell whether you set that up. If you did, add this to policy.yaml: `hire_reads: [%s]`. To stop borrowing, run `git --git-dir %s repack -a` and then delete %s",
		strings.Join(e.Stores, " and "), strings.Join(quoted, ", "), shelltext.Quote(runtime.GOOS, e.Git), filepath.Join(e.Git, "objects", "info", "alternates"))
}

func foreignWhy(p Place, lenders []string) string {
	if err := Foreign(p.Git, p.Dir, lenders); err != nil {
		return err.Error()
	}
	return ""
}

func Foreign(git, dir string, lenders []string) error {
	var roots []string
	for _, root := range append([]string{git, dir}, lenders...) {
		if real, err := jobplaces.Resolve(root); err == nil && root != "" {
			roots = append(roots, real)
		}
	}
	if filepath.Base(git) == ".git" {
		roots = append(roots, filepath.Dir(git))
	}
	var l layout
	if err := l.repository(git, ""); err != nil {
		return l.refused(git, err)
	}
	var foreign []string
	from := ""
	for _, repo := range l.repos {
		stores, err := jobplaces.Stores(filepath.Join(repo, "objects"))
		if err != nil {
			return err
		}
		for _, store := range stores {
			if !slices.ContainsFunc(roots, func(root string) bool { return holds(root, store) }) {
				foreign, from = append(foreign, store), cmp.Or(from, repo)
			} else if err := l.noLinks(store); err != nil {
				return l.refused(git, err)
			}
		}
	}
	if slices.Sort(foreign); len(foreign) > 0 {
		return &ForeignError{Git: from, Stores: slices.Compact(foreign)}
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitWait)
	defer cancel()
	out, _ := gitAt(ctx, git, "config", "--get", "extensions.refstorage").Output()
	if kind := strings.TrimSpace(string(out)); !slices.Contains([]string{"", "files", "reftable"}, kind) {
		return &ForeignError{Git: git, Link: "its setting extensions.refStorage"}
	}
	return nil
}

var (
	errLayout   = errors.New("not a layout that Git makes")
	mayLink     = []string{"hooks", "info", "config", "config.worktree", "description", "annex", "lfs", "rr-cache", "svn"}
	historyDirs = []string{"objects", "refs", "logs", "reftable"}
)

type layout struct {
	repos []string
	odd   string
}

func (l *layout) refused(git string, err error) error {
	if errors.Is(err, errLayout) {
		return &ForeignError{Git: git, Link: l.odd}
	}
	return errors.New("peer could not read every file in its Git folder")
}

func (l *layout) refuse(path string) error {
	l.odd = path
	return errLayout
}

func isLink(d fs.DirEntry) bool { return d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 }

func gone(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (l *layout) noLinks(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && isLink(d) {
			return l.refuse(path)
		}
		return gone(err)
	})
}

func (l *layout) repository(dir, owner string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return gone(err)
	}
	l.repos = append(l.repos, dir)
	for _, d := range entries {
		path := filepath.Join(dir, d.Name())
		switch name := strings.ToLower(d.Name()); {
		case slices.Contains(mayLink, name), strings.HasPrefix(name, "."):
			continue
		case isLink(d):
			return l.refuse(path)
		case name == "commondir":
			if owner == "" || !leadsTo(path, dir, owner) {
				return l.refuse(path)
			}
		case !d.IsDir():
			continue
		case slices.Contains(historyDirs, name):
			err = l.noLinks(path)
		case name == "worktrees":
			err = l.worktrees(path, dir)
		default:
			err = l.folder(path)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (l *layout) worktrees(dir, owner string) error {
	trees, err := os.ReadDir(dir)
	if err != nil {
		return gone(err)
	}
	for _, tree := range trees {
		path := filepath.Join(dir, tree.Name())
		if isLink(tree) {
			return l.refuse(path)
		}
		if tree.IsDir() {
			if err := l.repository(path, owner); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *layout) folder(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return gone(err)
	}
	if slices.ContainsFunc(entries, func(d fs.DirEntry) bool { return strings.EqualFold(d.Name(), "HEAD") }) {
		return l.repository(dir, "")
	}
	for _, d := range entries {
		path := filepath.Join(dir, d.Name())
		if isLink(d) {
			return l.refuse(path)
		}
		if d.IsDir() {
			if err := l.folder(path); err != nil {
				return err
			}
		}
	}
	return nil
}

// leadsTo opens the path as Git does, because cleaning it first would read `link/..` differently.
func leadsTo(file, dir, owner string) bool {
	text, err := os.ReadFile(file)
	path := strings.TrimRight(string(text), "\r\n")
	if !filepath.IsAbs(path) {
		path = dir + string(filepath.Separator) + path
	}
	there, thereErr := os.Stat(path)
	here, hereErr := os.Stat(owner)
	return err == nil && thereErr == nil && hereErr == nil && os.SameFile(there, here)
}

func CheckHire(repo string, lenders []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), gitWait)
	defer cancel()
	out, err := worktree.CallerGit(ctx, repo, "rev-parse", "--path-format=absolute", "--show-toplevel", "--absolute-git-dir", "--git-common-dir").Output()
	lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	if err != nil || len(lines) != 3 {
		if GitOf(repo) != "" {
			return errors.New("Git doesn't say which folder is its checkout")
		}
		return nil
	}
	for i, line := range lines {
		if lines[i], err = seatfile.RealPath(filepath.FromSlash(strings.TrimSpace(line))); err != nil {
			return err
		}
	}
	top, admin, git := lines[0], lines[1], lines[2]
	if real, err := seatfile.RealPath(repo); err != nil || !holds(top, real) || !same(gitNamedIn(top), admin) || !belongs(ctx, top, admin, git) {
		return fmt.Errorf("%s leads to the repository %s, which doesn't list this folder as a checkout. If they belong together, `git worktree repair` or `git config core.worktree %s` links them", filepath.Join(top, ".git"), git, top)
	}
	return Foreign(git, top, lenders)
}
