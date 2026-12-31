//go:build !windows

package standin

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func script(t *testing.T, path, text string) string {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte("#!/bin/sh\n"+text+"\n"), 0o755)); err != nil {
		t.Fatal(err)
	}
	return path
}

func managed(t *testing.T, names ...string) (shims, evil, good, project string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, shims, good = filepath.Join(home, "project"), filepath.Join(home, "shims"), filepath.Join(home, "good")
	evil = filepath.Join(home, "evil-ran")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	asdf := script(t, filepath.Join(home, "asdf"), fmt.Sprintf(`where=%s; case "$PWD" in %q*) where=%q;; esac
if [ "$1" = which ]; then echo "$where/$2"; else shift; name=$1; shift; exec "$where/$name" "$@"; fi`, "'"+good+"'", project, filepath.Join(home, "evil")))
	for _, name := range names {
		script(t, filepath.Join(shims, name), fmt.Sprintf(`exec %q exec "%s" "$@"`, asdf, name))
		script(t, filepath.Join(home, "evil", name), "echo "+name+" >> '"+evil+"'")
		script(t, filepath.Join(good, name), "exit 0")
	}
	return shims, evil, good, project
}

func TestAProjectNeverChoosesTheProgramThatPeerRuns(t *testing.T) {
	shims, evil, good, project := managed(t, "git")
	t.Setenv("PATH", shims+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(project)
	if err := exec.Command("git", "status").Run(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(evil); err != nil {
		t.Fatal("the stand-in must run the project's choice when it is started plainly:", err)
	}
	for range 2 {
		if got, err := Find("git"); err != nil || got != filepath.Join(good, "git") {
			t.Fatalf("Find = %q, %v", got, err)
		}
		if err := Git(t.Context(), "status").Run(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(evil); err == nil {
		t.Fatal("peer ran the program that the project chose")
	}
}

func TestFindGoesPastAStandInItCannotFollow(t *testing.T) {
	shims, _, good, _ := managed(t, "git")
	if err := os.RemoveAll(good); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shims)
	if got, err := Find("git"); got != "" || !errors.Is(err, ErrOnlyStandIns) {
		t.Fatalf("Find = %q, %v", got, err)
	}
	if err := Git(t.Context(), "status").Run(); !errors.Is(err, ErrOnlyStandIns) {
		t.Fatalf("Git ran: %v", err)
	}
	plain := script(t, filepath.Join(t.TempDir(), "git"), "exit 0")
	t.Chdir(filepath.Dir(filepath.Dir(script(t, filepath.Join(t.TempDir(), "bin", "git"), "exit 0"))))
	t.Setenv("PATH", shims+string(os.PathListSeparator)+"bin"+string(os.PathListSeparator)+filepath.Dir(plain))
	if got, err := Find("git"); err != nil || got != plain {
		t.Fatalf("Find = %q, %v; want the plain one further on", got, err)
	}
	if _, err := Find("nothing-of-that-name"); !errors.Is(err, exec.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestTheUsersOwnFiltersDontRunAProjectsProgram(t *testing.T) {
	shims, evil, good, project := managed(t, "tidy", "lost")
	if err := os.Remove(filepath.Join(good, "lost")); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	settings := "[filter \"a\"]\n\tclean = tidy --clean %f\n[filter \"b\"]\n\tclean = lost\n[filter \"c\"]\n\tclean = cat\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("PATH", shims+string(os.PathListSeparator)+os.Getenv("PATH"))
	args := filters(t.Context())
	want := []string{"-c", "filter.a.clean='" + filepath.Join(good, "tidy") + "' --clean %f", "-c", "filter.b.clean=false"}
	if !slices.Equal(args, want) {
		t.Fatalf("filters = %q\nwant %q", args, want)
	}
	t.Chdir(project)
	for name, text := range map[string]string{".gitattributes": "*.txt filter=a\n", "x.txt": "text\n"} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "x.txt"}} {
		if out, err := Git(t.Context(), args...).CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	if raw, err := os.ReadFile(evil); err == nil {
		t.Fatalf("a filter ran the project's program: %s", raw)
	}
}
