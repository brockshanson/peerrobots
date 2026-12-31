package layouts

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
)

func Projects(t testing.TB, home string) map[string]string {
	t.Helper()
	at := func(parts ...string) string { return filepath.Join(append([]string{home}, parts...)...) }
	projects := map[string]string{
		"under home": at("code", "app"),
		"spaces":     at("My Code", "an app"),
		"signs":      at("code", "a #1 50% b & é"),
		"linked":     at("link"),
		"worktree":   at("trees", "app"),
		"volume":     filepath.Join(volume(t), "code", "app"),
	}
	git(t, at("code", "app"))
	git(t, at("My Code", "an app"))
	git(t, projects["signs"])
	git(t, at("other", "linked app"))
	git(t, at("main", "app"))
	git(t, projects["volume"])
	run(t, "git", "-C", at("main", "app"), "worktree", "add", "-q", "--detach", projects["worktree"])
	if err := os.Symlink(at("other", "linked app"), projects["linked"]); err != nil {
		t.Fatal(err)
	}
	return projects
}

func git(t testing.TB, dir string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "main.txt"), []byte("MAGENTA\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	run(t, "git", "-C", dir, "init", "-q")
	run(t, "git", "-C", dir, "add", ".")
	run(t, "git", "-C", dir, "-c", "user.name=x", "-c", "user.email=x@example.invalid", "commit", "-q", "-m", "x")
}

func volume(t testing.TB) string {
	t.Helper()
	image := filepath.Join(t.TempDir(), "disk.sparseimage")
	name := fmt.Sprintf("peer test %d", os.Getpid())
	free, err := lockfile.Acquire("/private/tmp/peer-test-one-mount-at-a-time.lock", 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer free()
	run(t, "hdiutil", "create", "-quiet", "-size", "64m", "-type", "SPARSE", "-fs", "APFS", "-volname", name, image)
	out := run(t, "hdiutil", "attach", "-nobrowse", "-owners", "on", image)
	at := strings.TrimSpace(out[strings.LastIndex(out, "/Volumes/"):])
	t.Cleanup(func() { run(t, "hdiutil", "detach", "-quiet", "-force", at) })
	return at
}

func run(t testing.TB, name string, args ...string) string {
	t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %q: %v %s", name, args, err, out)
	}
	return string(out)
}
