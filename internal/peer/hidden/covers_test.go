package hidden

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestFoldersOfReplacedSignInsAreCoveredOnLinux(t *testing.T) {
	other := filepath.Join(realTemp(t), "claude")
	home, getenv := world(t, "", map[string]string{"CLAUDE_CONFIG_DIR": other, "COPILOT_HOME": "relative"})
	gemini := filepath.Join(home, ".gemini", "antigravity-cli")
	want := []string{other, filepath.Join(home, ".claude"), filepath.Join(home, ".copilot"), gemini}
	for _, dir := range want {
		write(t, filepath.Join(dir, "beside"), "")
	}
	write(t, filepath.Join(gemini, "antigravity-oauth-token"), "made-up")
	for goos, covered := range map[string]bool{"linux": true, "darwin": false} {
		files, err := Load(getenv, goos)
		if err != nil {
			t.Fatal(err)
		}
		got := files.Covered().Paths
		for _, dir := range want {
			if slices.Contains(got, dir) != covered || slices.Contains(files.Paths, dir) {
				t.Errorf("%s: %s covered %v in %q", goos, dir, !covered, got)
			}
		}
		if slices.Contains(got, filepath.Join(home, ".codex")) || slices.Contains(got, filepath.Join(home, ".gemini")) {
			t.Errorf("%s: a folder that other tools use is covered: %q", goos, got)
		}
		if covered && slices.Contains(got, filepath.Join(gemini, "antigravity-oauth-token")) {
			t.Errorf("a file inside a covered folder is listed too: %q", got)
		}
		c, in := files.CoverOver(filepath.Join(gemini, "brain", "x"))
		if in != covered || in && c.SignIn != filepath.Join(gemini, "antigravity-oauth-token") {
			t.Errorf("%s: %+v %v", goos, c, in)
		}
		if _, in := files.CoverOver(filepath.Join(home, "work")); in {
			t.Errorf("%s: a folder outside is covered", goos)
		}
	}
}

func TestFilesForOneTurnAreAddedOnce(t *testing.T) {
	root := realTemp(t)
	write(t, filepath.Join(root, "keys", "npmrc"), "")
	write(t, filepath.Join(root, "pip.conf"), "")
	listed := Files{Paths: []string{filepath.Join(root, "keys")}}
	got := listed.With([]string{filepath.Join(root, "pip.conf"), filepath.Join(root, "keys", "npmrc")}).Paths
	if want := []string{filepath.Join(root, "keys"), filepath.Join(root, "pip.conf")}; !slices.Equal(got, want) || len(listed.Paths) != 1 {
		t.Errorf("got %q, want %q; the list itself is %q", got, want, listed.Paths)
	}
}

func TestAFolderIsNotCoveredForAnOpenedSignInOrAWholeHome(t *testing.T) {
	home, getenv := world(t, "hidden: {open: [~/.claude/.credentials.json]}\n", nil)
	write(t, filepath.Join(home, ".claude", ".credentials.json"), "made-up")
	files, err := Load(func(k string) string {
		if k == "COPILOT_HOME" {
			return home
		}
		return getenv(k)
	}, "linux")
	if err != nil {
		t.Fatal(err)
	}
	if got := files.Covered().Paths; slices.Contains(got, filepath.Join(home, ".claude")) || slices.Contains(got, home) {
		t.Errorf("covered %q", got)
	}
}
