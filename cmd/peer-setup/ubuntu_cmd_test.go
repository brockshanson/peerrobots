package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/setup"
)

func TestUbuntuRunsNothingWithoutAClearYes(t *testing.T) {
	root := t.TempDir()
	for p, body := range map[string]string{"proc/sys/kernel/apparmor_restrict_unprivileged_userns": "1\n", "codex": ""} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldEnv, oldAsk, oldIn, oldRun := newAppArmorEnv, ubuntuCanAsk, ubuntuIn, ubuntuRun
	t.Cleanup(func() { newAppArmorEnv, ubuntuCanAsk, ubuntuIn, ubuntuRun = oldEnv, oldAsk, oldIn, oldRun })

	for _, tc := range []struct {
		name, answer string
		args         []string
		terminal     bool
		failAt       int
		wantRuns     int
		wantExit     int
	}{
		{name: "dry run", args: []string{"--dry-run"}, terminal: true, answer: "y\n", wantExit: exitOK},
		{name: "no terminal", answer: "y\n", wantExit: 1},
		{name: "enter alone", terminal: true, answer: "\n", wantExit: 1},
		{name: "end of input", terminal: true, wantExit: 1},
		{name: "no", terminal: true, answer: "no\n", wantExit: 1},
		{name: "unclear", terminal: true, answer: "yep\n", wantExit: 1},
		{name: "unknown flag", terminal: true, answer: "y\n", args: []string{"--yes"}, wantExit: exitUsage},
		{name: "yes", terminal: true, answer: "Y\n", wantRuns: 3, wantExit: exitOK},
		{name: "a failed step stops the rest", terminal: true, answer: "yes\n", failAt: 1, wantRuns: 1, wantExit: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ran := []string{}
			newAppArmorEnv = func() setup.AppArmorEnv {
				return setup.AppArmorEnv{
					GOOS: "linux", Root: root, EUID: 1000, Getenv: func(string) string { return "" },
					Lstat: func(string) (setup.AppArmorPathInfo, error) { return setup.AppArmorPathInfo{Mode: 0o755}, nil },
					LookPath: func(n string) (string, error) {
						if n == "codex" || n == "apt-get" || n == "bwrap" && len(ran) > 0 {
							return "/usr/bin/" + n, nil
						}
						return "", errors.New("not found")
					},
					Run: func(string, ...string) ([]byte, error) {
						if len(ran) > 2 {
							return nil, nil
						}
						return nil, errors.New("exit 1")
					},
				}
			}
			ubuntuCanAsk = func() bool { return tc.terminal }
			ubuntuIn = strings.NewReader(tc.answer)
			ubuntuRun = func(s setup.UbuntuStep, _, _ *os.File) error {
				ran = append(ran, s.Command())
				if s.Input != "" {
					if err := os.MkdirAll(filepath.Join(root, "etc/apparmor.d"), 0o755); err != nil {
						t.Fatal(err)
					}
					return os.WriteFile(filepath.Join(root, "etc/apparmor.d/peerrobots-userns"), []byte(s.Input), 0o644)
				}
				if len(ran) == tc.failAt {
					return errors.New("exit 100")
				}
				return nil
			}
			null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer null.Close()
			if got := runUbuntu(tc.args, null, null); got != tc.wantExit || len(ran) != tc.wantRuns {
				t.Fatalf("exit %d, ran %q", got, ran)
			}
		})
	}
}

func TestUbuntuTakesBackAPermissionThatStopsBubblewrap(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"proc/sys/kernel", "etc/apparmor.d"} {
		if err := os.MkdirAll(filepath.Join(root, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "proc/sys/kernel/apparmor_restrict_unprivileged_userns"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldEnv, oldAsk, oldIn, oldRun := newAppArmorEnv, ubuntuCanAsk, ubuntuIn, ubuntuRun
	t.Cleanup(func() { newAppArmorEnv, ubuntuCanAsk, ubuntuIn, ubuntuRun = oldEnv, oldAsk, oldIn, oldRun })
	newAppArmorEnv = func() setup.AppArmorEnv {
		return setup.AppArmorEnv{GOOS: "linux", Root: root, EUID: 1000, Getenv: func(string) string { return "" },
			Lstat: func(string) (setup.AppArmorPathInfo, error) { return setup.AppArmorPathInfo{Mode: 0o755}, nil },
			LookPath: func(n string) (string, error) {
				if n == "codex" || n == "bwrap" {
					return "/usr/bin/" + n, nil
				}
				return "", errors.New("not found")
			},
			Run: func(string, ...string) ([]byte, error) { return nil, errors.New("exit 1") }}
	}
	ubuntuCanAsk, ubuntuIn = func() bool { return true }, strings.NewReader("y\n")
	var ran []string
	stuck := false
	ubuntuRun = func(s setup.UbuntuStep, _, _ *os.File) error {
		ran = append(ran, strings.Join(s.Argv[1:3], " "))
		if stuck && s.Argv[2] == "-R" {
			return errors.New("still loaded")
		}
		if s.Input == "" {
			return nil
		}
		return os.WriteFile(filepath.Join(root, "etc/apparmor.d/peerrobots-userns"), []byte(s.Input), 0o644)
	}
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	const file = " /etc/apparmor.d/peerrobots-userns"
	if got, want := runUbuntu(nil, null, null), "tee"+file+"|apparmor_parser -r|apparmor_parser -R|rm"+file; got != 1 || strings.Join(ran, "|") != want {
		t.Errorf("exit %d, ran %q, want %q", got, ran, want)
	}
	stuck, ran, ubuntuIn = true, nil, strings.NewReader("y\n")
	if got, want := runUbuntu(nil, null, null), "tee"+file+"|apparmor_parser -r|apparmor_parser -R"; got != 1 || strings.Join(ran, "|") != want {
		t.Errorf("a permission that stays loaded lost its file: exit %d, ran %q, want %q", got, ran, want)
	}
}
