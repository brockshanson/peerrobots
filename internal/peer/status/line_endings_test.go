package status

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOnlyLineEndingsComeFromTheUsersConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	ran := filepath.ToSlash(filepath.Join(home, "ran"))
	config := "[user]\n\tname = t\n\temail = t@example.invalid\n[core]\n\tautocrlf = true\n[filter \"planted\"]\n\tclean = \"echo x > '" + ran + "'; cat\"\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	repo, lane := t.TempDir(), filepath.Join(t.TempDir(), "lane")
	if err := os.WriteFile(filepath.Join(repo, "a"), []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var base string
	for _, args := range [][]string{{"init", "-q"}, {"add", "a"}, {"commit", "-qm", "test: a"}, {"worktree", "add", "-q", "-b", "lane", lane}, {"rev-parse", "HEAD"}} {
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "commit.gpgsign=false"}, args...)...).Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		base = strings.TrimSpace(string(out))
	}
	if raw, err := os.ReadFile(filepath.Join(lane, "a")); string(raw) != "old\r\n" {
		t.Fatalf("the checkout has %q, %v, so this test shows nothing", raw, err)
	}
	for name, text := range map[string]string{".gitattributes": "* filter=planted\n", "b": "new\n"} {
		if err := os.WriteFile(filepath.Join(lane, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(lane, "a"), later, later); err != nil {
		t.Fatal(err)
	}
	got, err := changedPathsAgainstBase(repo, lane, base)
	if err != nil || !slices.Equal(got, []string{".gitattributes", "b"}) {
		t.Errorf("changed paths = %q, %v, want only the two new files", got, err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("a filter from the user's config ran")
	}
	if out, err := exec.Command("git", "--no-optional-locks", "-C", lane, "diff", "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("git diff: %v\n%s", err, out)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Error("plain Git did not run the filter, so this test shows nothing")
	}
}
