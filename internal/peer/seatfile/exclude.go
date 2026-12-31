package seatfile

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
)

// ExcludeFromGit does nothing when it can't trust dir/.git, which the seat can rewrite.
func ExcludeFromGit(dir, entry, comment string) {
	base, rel := dir, ".git"
	info, err := os.Lstat(filepath.Join(dir, ".git"))
	if err != nil {
		return
	}
	if !info.IsDir() {
		admin := AdminDir(dir)
		if admin == "" {
			return
		}
		base, rel = filepath.Dir(filepath.Dir(admin)), "."
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.Mkdir(filepath.Join(rel, "info"), 0o755)
	name := filepath.Join(rel, "info", "exclude")
	if info, err := root.Lstat(name); err == nil && !info.Mode().IsRegular() {
		return
	}
	f, err := root.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	if links, err := linkCount(f); err != nil || links > 1 {
		return
	}
	// Git readers on Windows must still be able to read the first byte of exclude.
	sidecar, err := root.OpenFile(name+".peer.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return
	}
	unlock, err := lockfile.AcquireFile(sidecar, 5*time.Second)
	if err != nil {
		return
	}
	defer unlock()
	existing, err := root.ReadFile(name)
	if err != nil || strings.Contains(string(existing), entry) {
		return
	}
	_, _ = f.WriteString("\n# " + comment + "\n" + entry + "\n")
}

// holds reports whether path, which has no links, is in dir. It compares folders because macOS ignores capitals.
func holds(dir, path string) bool {
	top, err := os.Stat(dir)
	if err != nil {
		return true
	}
	for at := path; ; {
		if fi, err := os.Stat(at); err != nil || os.SameFile(fi, top) {
			return true
		}
		up := filepath.Dir(at)
		if up == at {
			return false
		}
		at = up
	}
}

// readAdminDir follows dir/.git to dir's own folder in a repository, or returns "" unless that repository is outside dir and points back at it. A job can build such a repository, so only TrustGit and StillPointsHome may ask. The path has no links, because a seat could redirect one after the checks.
func readAdminDir(dir string) string {
	raw, err := Read(dir, ".git")
	admin, ok := strings.CutPrefix(string(raw), "gitdir:")
	if err != nil || !ok {
		return ""
	}
	if admin = strings.TrimSpace(admin); !filepath.IsAbs(admin) {
		admin = filepath.Join(dir, admin)
	}
	if admin, err = filepath.Abs(admin); err != nil {
		return ""
	}
	if admin, err = RealPath(admin); err != nil || holds(dir, admin) {
		return ""
	}
	back, err := Read(admin, "gitdir")
	if err != nil || filepath.Base(filepath.Dir(admin)) != "worktrees" {
		return ""
	}
	owner := filepath.Dir(strings.TrimSpace(string(back)))
	if !filepath.IsAbs(owner) {
		owner = filepath.Join(admin, owner)
	}
	got, err1 := os.Stat(owner)
	want, err2 := os.Stat(dir)
	if err1 != nil || err2 != nil || !os.SameFile(got, want) {
		return ""
	}
	return admin
}
