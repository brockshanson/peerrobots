package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/setup"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func ubuntuProfile(dir string) (setup.AppArmorEnv, string) {
	e := setup.AppArmorEnv{GOOS: "linux", Root: dir, EUID: 1000, Getenv: func(string) string { return "" },
		Lstat: func(string) (setup.AppArmorPathInfo, error) { return setup.AppArmorPathInfo{Mode: 0o755}, nil },
		LookPath: func(n string) (string, error) {
			if n == "codex" || n == "bwrap" {
				return "/usr/bin/" + n, nil
			}
			return "", os.ErrNotExist
		},
		Run: func(name string, args ...string) ([]byte, error) {
			if name == "apparmor_parser" {
				return nil, nil
			}
			return nil, errors.New("unavailable")
		},
	}
	return e, filepath.Join(dir, "etc", "apparmor.d", setup.AppArmorProfileName)
}

func prepareUbuntu(t *testing.T) func(string) {
	return func(dir string) {
		_, profile := ubuntuProfile(dir)
		flag := filepath.Join(dir, "proc", "sys", "kernel", "apparmor_restrict_unprivileged_userns")
		for _, file := range []string{profile, flag} {
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(flag, []byte("1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConcurrentUbuntuUndo(t *testing.T) {
	proctest.Run(t, 2, prepareUbuntu(t), func(p *proctest.Process) {
		e, path := ubuntuProfile(p.Dir)
		if p.Index == 1 {
			p.Barrier()
			e.EUID, e.AgyPath = 0, "/usr/local/bin/agy"
			if _, err := setup.AppArmorApply(e); err != nil {
				t.Fatal(err)
			}
			return
		}
		newAppArmorEnv = func() setup.AppArmorEnv { return e }
		ubuntuCanAsk, ubuntuIn = func() bool { return true }, strings.NewReader("y\n")
		removed := false
		ubuntuRun = func(s setup.UbuntuStep, _, _ *os.File) error {
			switch s.Argv[1] {
			case "tee":
				return os.WriteFile(path, []byte(s.Input), 0o644)
			case "apparmor_parser":
				if s.Argv[2] == "-R" {
					p.Barrier()
					time.Sleep(100 * time.Millisecond)
				}
				return nil
			case "rm":
				removed = true
				return os.Remove(path)
			default:
				t.Fatalf("unexpected step %v", s.Argv)
				return nil
			}
		}
		if code, _, stderr := capture(t, "ubuntu"); code != 1 || !removed {
			t.Fatalf("expected rollback, exit %d: %s", code, stderr)
		}
	}, func(dir string) {
		e, _ := ubuntuProfile(dir)
		e.EUID, e.AgyPath = 0, "/usr/local/bin/agy"
		if st := setup.AppArmorCheck(e); !st.Current {
			t.Fatalf("Ubuntu rollback lost the successful profile (installed %v)", st.Installed)
		}
	})
}

func TestConcurrentUbuntuConfirmation(t *testing.T) {
	for _, change := range []string{"done", "different-steps"} {
		t.Run(change, func(t *testing.T) {
			proctest.Run(t, 2, prepareUbuntu(t), func(p *proctest.Process) {
				e, path := ubuntuProfile(p.Dir)
				if p.Index == 1 {
					p.Barrier()
					e.EUID, e.AgyPath = 0, "/usr/local/bin/agy"
					if _, err := setup.AppArmorApply(e); err != nil {
						t.Fatal(err)
					}
					p.Barrier()
					return
				}
				e.Run = func(string, ...string) ([]byte, error) {
					_, err := os.Stat(path)
					return nil, err
				}
				look := e.LookPath
				asked := false
				e.LookPath = func(n string) (string, error) {
					if change == "different-steps" && asked && (n == "claude" || n == "apt-get") {
						return "/usr/bin/" + n, nil
					}
					return look(n)
				}
				newAppArmorEnv = func() setup.AppArmorEnv { return e }
				ubuntuCanAsk = func() bool {
					asked = true
					p.Barrier()
					p.Barrier()
					return true
				}
				ubuntuIn = strings.NewReader("yes\n")
				var ran []string
				ubuntuRun = func(s setup.UbuntuStep, _, _ *os.File) error {
					ran = append(ran, s.Command())
					if s.Input != "" {
						return os.WriteFile(path, []byte(s.Input), 0o644)
					}
					return nil
				}
				code, _, stderr := capture(t, "ubuntu")
				e.EUID, e.AgyPath = 0, "/usr/local/bin/agy"
				current := setup.AppArmorCheck(e).Current
				if !asked || !current || len(ran) != 0 || change == "done" && code != exitOK ||
					change == "different-steps" && (code != 1 || !strings.Contains(stderr, "changed")) {
					t.Fatalf("asked=%v, kept profile=%v, exit=%d, ran=%v, stderr=%q", asked, current, code, ran, stderr)
				}
			}, nil)
		})
	}
}

func TestConcurrentUbuntuProfileReader(t *testing.T) {
	proctest.Run(t, 2, prepareUbuntu(t), func(p *proctest.Process) {
		e, path := ubuntuProfile(p.Dir)
		if p.Index == 1 {
			p.Barrier()
			if st := setup.AppArmorCheck(e); !st.Current {
				t.Fatalf("saw an incomplete profile (installed %v)", st.Installed)
			}
			return
		}
		loaded := false
		e.Run = func(string, ...string) ([]byte, error) {
			if loaded {
				return nil, nil
			}
			return nil, errors.New("not loaded")
		}
		newAppArmorEnv = func() setup.AppArmorEnv { return e }
		ubuntuCanAsk, ubuntuIn = func() bool { return true }, strings.NewReader("y\n")
		ubuntuRun = func(s setup.UbuntuStep, _, _ *os.File) error {
			if s.Input == "" {
				loaded = true
				return nil
			}
			if err := os.WriteFile(path, nil, 0o644); err != nil {
				return err
			}
			p.Barrier()
			time.Sleep(100 * time.Millisecond)
			return os.WriteFile(path, []byte(s.Input), 0o644)
		}
		if code, _, stderr := capture(t, "ubuntu"); code != exitOK || !loaded {
			t.Fatalf("expected stubbed profile load, exit %d: %s", code, stderr)
		}
	}, nil)
}

func TestConcurrentUbuntuCopies(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Ubuntu plan checks POSIX permissions on the bubblewrap copy")
	}
	proctest.Run(t, 3, func(dir string) {
		prepareUbuntu(t)(dir)
		for name, body := range map[string]string{
			"agy-input": "agy fixture", seatpaths.SystemBwrap: "bwrap fixture",
			"etc/passwd": "me:x:1000:1001::/h:/bin/sh\n", "etc/group": "mine:x:1001:\n",
			"etc/apparmor.d/bwrap": "profile bwrap /usr/bin/bwrap {\n  unpriv_bwrap\n}\n",
			"sys/kernel/security/apparmor/policy/profiles/peerrobots-bwrap.1/name": "peerrobots-bwrap",
		} {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}, func(p *proctest.Process) {
		e, profile := ubuntuProfile(p.Dir)
		e.Getenv = func(key string) string {
			switch key {
			case "XDG_CONFIG_HOME":
				return p.Dir
			case "PEER_AGY_BIN":
				return filepath.Join(p.Dir, "agy-input")
			}
			return ""
		}
		e.Run = func(string, ...string) ([]byte, error) { return nil, nil }
		newAppArmorEnv = func() setup.AppArmorEnv { return e }
		ubuntuCanAsk = func() bool { p.Barrier(); return true }
		ubuntuIn = strings.NewReader("y\n")
		copies := map[string]string{seatpaths.AgyRootCopy: "agy fixture", seatpaths.BwrapCopy: "bwrap fixture"}
		ubuntuRun = func(s setup.UbuntuStep, _, _ *os.File) error {
			switch s.Argv[1] {
			case "install":
				name := s.Argv[len(s.Argv)-1]
				body, ok := copies[name]
				if !ok {
					t.Fatalf("unexpected destination %q", name)
				}
				path := filepath.Join(p.Dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					return err
				}
				f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
				if err != nil {
					return err
				}
				_, err = f.WriteString(body)
				return errors.Join(err, f.Close())
			case "tee":
				return os.WriteFile(profile, []byte(s.Input), 0o600)
			case "apparmor_parser":
				return nil
			}
			return errors.New("unexpected step")
		}
		if code, out, stderr := capture(t, "ubuntu"); code != exitOK {
			t.Fatalf("exit %d: %s %s", code, out, stderr)
		}
		for name, want := range copies {
			raw, err := os.ReadFile(filepath.Join(p.Dir, name))
			if err != nil || string(raw) != want {
				t.Fatalf("unexpected %s: %v", name, err)
			}
		}
	}, nil)
}
