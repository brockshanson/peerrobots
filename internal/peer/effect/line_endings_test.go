package effect

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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
	lane := fixture(t)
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
	s := watch(mainOf(lane), lane, false, "", "").Observe(context.Background(), time.Now())
	if s.Added == nil || *s.Added != 2 || *s.Deleted != 0 {
		t.Errorf("two new one-line files count as %+v", s)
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
