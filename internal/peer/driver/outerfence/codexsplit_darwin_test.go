package outerfence

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func fencedShell(t *testing.T, wrap []string, dir, script string) string {
	t.Helper()
	cmd := exec.Command("/usr/bin/sandbox-exec", append(wrap, "-c", script)...)
	cmd.Dir, cmd.Env = dir, []string{"PATH=/usr/bin:/bin"}
	out, _ := cmd.CombinedOutput()
	return string(out)
}

func codexFixture(t *testing.T) string {
	t.Helper()
	if IsNestedSeatbeltRefusal(DefaultNestProber()) {
		t.Skip("already inside a sandbox")
	}
	root := realDir(t)
	for _, name := range []string{"work/f", "work/.git/f", "work/.codex/f", "work/.agents/f", "user/f", "user/.codex/auth.json", "user/Library/Keychains/f", "serve/f"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("CANARY\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func names(dir string) string {
	return "cd / && set -- " + dir + "/*; [ -n \"${1%%*\\*}\" ] && echo OK"
}

func TestTheProcessWithTheSignInStartsNothingAndSeesNoJobFiles(t *testing.T) {
	root := codexFixture(t)
	user := filepath.Join(root, "user")
	work, linked := filepath.Join(user, "code", "work"), filepath.Join(user, "dotfiles", "AGENTS.md")
	if err := errors.Join(os.Mkdir(filepath.Join(user, "code"), 0o700), os.Mkdir(filepath.Dir(linked), 0o700), os.Rename(filepath.Join(root, "work"), work),
		os.WriteFile(linked, []byte("OWN\n"), 0o600), os.WriteFile(linked+".other", []byte("CANARY\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	wrap, err := CodexMain{Program: "/bin/bash", Helper: "/bin/date", Worktree: work, UserHome: user,
		CodexHome: filepath.Join(user, ".codex"), SignIn: filepath.Join(user, ".codex", "auth.json"), Linked: []string{linked}}.Wrap(root)
	if err != nil {
		t.Fatal(err)
	}
	for script, allowed := range map[string]bool{
		"read x < " + user + "/.codex/auth.json && echo OK":    true,
		"read x < " + user + "/Library/Keychains/f && echo OK": true,
		"echo x > " + user + "/.codex/new && echo OK":          true,
		"/bin/date >/dev/null && echo OK":                      true,
		"/bin/ls / >/dev/null && echo OK":                      false,
		"/bin/bash -c 'echo OK'":                               false,
		"read x < " + user + "/f && echo OK":                   false,
		"read x < " + linked + " && echo OK":                   true,
		"read x < " + linked + ".other && echo OK":             false,
		names(user):                                              true,
		names(user + "/code"):                                    true,
		names(user + "/dotfiles"):                                false,
		names(work):                                              false,
		"read x < " + work + "/f && echo OK":                     false,
		"[ -e " + work + "/.codex ] && echo OK":                  false,
		"echo x > " + work + "/new && echo OK":                   false,
		"read x < /System/Volumes/Data" + user + "/f && echo OK": false,
	} {
		if out, _ := exec.Command("/bin/bash", "-c", script).CombinedOutput(); !strings.Contains(string(out), "OK") {
			t.Errorf("%s: does not work outside the fence, so it shows nothing: %s", script, out)
		}
		if out := fencedShell(t, wrap, root, script); strings.Contains(out, "OK") != allowed {
			t.Errorf("%s: allowed=%v, want %v: %s", script, !allowed, allowed, out)
		}
	}
}

func TestTheCommandServerKeepsToItsJob(t *testing.T) {
	root := codexFixture(t)
	work, user := filepath.Join(root, "work"), filepath.Join(root, "user")
	for _, server := range []CommandServer{{}, {ReadOnly: true, ReadAnything: true}} {
		paths := JobPaths{Worktree: work, Home: filepath.Join(root, "serve"), Keychains: filepath.Join(root, "serve"), Program: "/bin/bash",
			LogFile: filepath.Join(root, "serve", "log"), ProxyPort: 1, Hidden: []string{filepath.Join(user, ".codex")}, Commands: &server}
		profile, err := MaterializeDarwinJobProfile(root, paths)
		if err != nil {
			t.Fatal(err)
		}
		wrap := DarwinJobWrapperArgv(profile, paths)
		for script, allowed := range map[string]bool{
			"/bin/cat f && echo OK":                                                 true,
			"echo x > new && echo OK":                                               !server.ReadOnly,
			"/bin/cat " + user + "/f && echo OK":                                    server.ReadAnything,
			"/bin/cat " + user + "/.codex/auth.json && echo OK":                     false,
			"/bin/cat /System/Volumes/Data" + user + "/.codex/auth.json && echo OK": false,
			"echo x > .git/f && echo OK":                                            false,
			"echo x > .codex/f && echo OK":                                          false,
			"echo x > .agents/f && echo OK":                                         false,
			"echo x > " + user + "/new && echo OK":                                  false,
		} {
			control := exec.Command("/bin/bash", "-c", script)
			control.Dir = work
			if out, _ := control.CombinedOutput(); !strings.Contains(string(out), "OK") {
				t.Errorf("%s: does not work outside the fence, so it shows nothing: %s", script, out)
			}
			if out := fencedShell(t, wrap, work, script); strings.Contains(out, "OK") != allowed {
				t.Errorf("%+v %s: want allowed=%v: %s", server, script, allowed, out)
			}
		}
	}
}
