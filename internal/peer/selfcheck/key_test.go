package selfcheck

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestJobsThatDifferOnlyInTheirOwnPathsShareAHash(t *testing.T) {
	launch := func(root, token string) Launch {
		return Launch{Args: []string{"exec", "-C", root + "/work", "ws://127.0.0.1/" + token}, Env: []string{"HOME=" + root, "PATH=" + root + "/bin"},
			Settings: map[string]string{root + "/config": "root = " + root}, Policy: "(deny " + root + "/work)(allow " + root + ")",
			PerJob: map[string]string{root: "root", root + "/work": "worktree", token: "token", "": "empty"}}
	}
	first := launch("/tmp/a", "111")
	if first.Hash() != launch("/tmp/much-longer", "2222").Hash() {
		t.Error("two jobs that differ only in their own paths have different hashes")
	}
	beside := func(root, work string) string {
		return Launch{Args: []string{root, work}, PerJob: map[string]string{root: "root", work: "worktree"}}.Hash()
	}
	if beside("/tmp/a", "/tmp/a-work") != beside("/tmp/a", "/tmp/b") {
		t.Error("a path that starts with another one was not replaced as a whole")
	}
	windows := func(root string) string {
		return Launch{Args: []string{root + `\work`}, Settings: map[string]string{"settings": `{"dir":"` + strings.ReplaceAll(root, `\`, `\\`) + `\\work","url":"file:///` + strings.ReplaceAll(root, `\`, "/") + `"}`},
			PerJob: map[string]string{root: "root"}}.Hash()
	}
	if windows(`C:\a`) != windows(`C:\Temp\longer`) {
		t.Error("a Windows path in JSON or with forward slashes was not replaced")
	}
	for name, change := range map[string]func(*Launch){
		"option":       func(l *Launch) { l.Args = append(l.Args, "--x") },
		"joined":       func(l *Launch) { l.Args = []string{"exec -C", "/tmp/a/work", "ws://127.0.0.1/111"} },
		"environment":  func(l *Launch) { l.Env = append(l.Env, "NEW=1") },
		"settings":     func(l *Launch) { l.Settings = map[string]string{"/tmp/a/config": "other"} },
		"policy":       func(l *Launch) { l.Policy += "(allow default)" },
		"another path": func(l *Launch) { l.Policy = "(deny /tmp/a/work)(allow /tmp/a/work)" },
	} {
		l := launch("/tmp/a", "111")
		change(&l)
		if l.Hash() == first.Hash() {
			t.Errorf("%s: a changed launch has the same hash", name)
		}
	}
	reordered := launch("/tmp/a", "111")
	reordered.Env = []string{"PATH=other", "HOME=other"}
	if reordered.Hash() != first.Hash() {
		t.Error("the order or the values of the environment changed the hash")
	}
}

func TestTheInstallHashCoversEveryFile(t *testing.T) {
	build := func(change func(root string) error) string {
		root := filepath.Join(t.TempDir(), "app")
		if err := os.MkdirAll(filepath.Join(root, "lib"), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, text := range map[string]string{"run": "a", "lib/helper": "b"} {
			if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if runtime.GOOS != "windows" {
			if err := os.Symlink("run", filepath.Join(root, "link")); err != nil {
				t.Fatal(err)
			}
		}
		if err := change(root); err != nil {
			t.Fatal(err)
		}
		t.Chdir(root)
		hash, err := HashInstall(".")
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	same := func(string) error { return nil }
	want := build(same)
	if build(same) != want {
		t.Fatal("two equal installs have different hashes")
	}
	changes := map[string]func(string) error{
		"helper":   func(r string) error { return os.WriteFile(filepath.Join(r, "lib", "helper"), []byte("c"), 0o644) },
		"new file": func(r string) error { return os.WriteFile(filepath.Join(r, "new"), nil, 0o644) },
		"renamed":  func(r string) error { return os.Rename(filepath.Join(r, "run"), filepath.Join(r, "ran")) },
	}
	if runtime.GOOS != "windows" {
		changes["link"] = func(r string) error {
			_ = os.Remove(filepath.Join(r, "link"))
			return os.Symlink("lib", filepath.Join(r, "link"))
		}
		changes["mode"] = func(r string) error { return os.Chmod(filepath.Join(r, "run"), 0o755) }
	}
	for name, change := range changes {
		if build(change) == want {
			t.Errorf("%s: a changed install has the same hash", name)
		}
	}
	if _, err := HashInstall(); err == nil {
		t.Error("no files gave a hash")
	}
	if _, err := HashInstall(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Error("a missing install gave a hash")
	}
}

func TestThisSystemNoticesAManagedPolicy(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("not measured on this system")
	}
	policy := filepath.Join(t.TempDir(), "managed.json")
	read := func() System {
		t.Helper()
		s, err := ThisSystem(map[string]string{"node": "24"}, policy)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	none := read()
	k := testKey()
	k.System = none
	if _, err := k.name(); err != nil || none.Settings[policy] != "none" {
		t.Errorf("%v %+v", err, none)
	}
	seen := map[string]bool{"none": true}
	for _, text := range []string{"a", "b"} {
		if err := os.WriteFile(policy, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := read().Settings[policy]; seen[got] {
			t.Errorf("%q: a changed policy was not noticed", text)
		} else {
			seen[got] = true
		}
	}
}

func TestThisSystemNoticesAnUpdatedSandboxProgram(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no bubblewrap on Windows")
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	read := func() string {
		t.Helper()
		s, err := ThisSystem(nil)
		if err != nil {
			t.Fatal(err)
		}
		return s.Settings["bwrap"]
	}
	seen := map[string]bool{read(): true}
	path := filepath.Join(bin, "bwrap")
	for _, mode := range []os.FileMode{0o755, 0o111} {
		for _, text := range []string{"old", "newer"} {
			_ = os.Remove(path)
			if err := os.WriteFile(path, []byte(text), mode); err != nil {
				t.Fatal(err)
			}
			got := read()
			if seen[got] || got != read() {
				t.Errorf("mode %v, %q: %q", mode, text, got)
			}
			seen[got] = true
		}
	}
}

func TestPromiseALinkedPolicyThatChangesNeedsANewCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need rights on Windows")
	}
	folder, target := t.TempDir(), filepath.Join(t.TempDir(), "requirements.toml")
	if err := os.Symlink(target, filepath.Join(folder, "requirements.toml")); err != nil {
		t.Fatal(err)
	}
	hash := func() string {
		got, err := HashInstall(folder)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	missing := hash()
	seen := []string{missing}
	for _, text := range []string{"a = 1\n", "a = 2\n"} {
		if err := os.WriteFile(target, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if now := hash(); slices.Contains(seen, now) {
			t.Errorf("the link's target changed to %q, and the hash did not", text)
		} else if now != hash() {
			t.Error("the same target has two hashes")
		} else {
			seen = append(seen, now)
		}
	}
}
