// Package beadtest turns Beads on for a test's project.
package beadtest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Trust makes dir a repository if it isn't one, and says yes to Beads there in a settings folder that only this test uses. set is bead.SetTrust, which the bead package's own tests couldn't get from here.
func Trust(t testing.TB, set func(ctx context.Context, dir string, on bool) (string, bool, error), dir string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v\n%s", err, out)
		}
	}
	own := t.TempDir()
	if !strings.HasPrefix(os.Getenv("XDG_CONFIG_HOME"), filepath.Dir(own)+string(filepath.Separator)) {
		t.Setenv("XDG_CONFIG_HOME", own)
	}
	if _, _, err := set(context.Background(), dir, true); err != nil {
		t.Fatal(err)
	}
}
