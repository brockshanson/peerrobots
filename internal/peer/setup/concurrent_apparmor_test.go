package setup

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func profileFixture(t *testing.T, dir string) AppArmorEnv {
	t.Helper()
	f := &fakeAA{parseOK: true}
	e := f.env(t, 0)
	e.Root = dir
	if e.path(appArmorProfileFile) != filepath.Join(dir, "etc", "apparmor.d", AppArmorProfileName) {
		t.Fatal("profile outside fixture")
	}
	return e
}

func TestConcurrentProfile(t *testing.T) {
	proctest.Run(t, 3, func(dir string) {
		e := profileFixture(t, dir)
		if err := os.MkdirAll(e.path(appArmorDir), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := AppArmorApply(e); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		e := profileFixture(t, p.Dir)
		st := AppArmorCheck(e)
		if !st.Current || st.Profile == "" {
			t.Fatal("no current profile")
		}
		p.Barrier()
		for i := range 24 {
			if p.Index != 0 {
				if _, err := AppArmorApply(e); err != nil {
					t.Fatal(err)
				}
			}
			for range 10 {
				if data, err := fsutil.ReadFile(st.ProfilePath); err != nil || string(data) != st.Profile {
					t.Fatalf("round %d: %d profile bytes, want %d: %v", i, len(data), len(st.Profile), err)
				}
			}
		}
	}, nil)
}

func TestConcurrentProfileCleanup(t *testing.T) {
	for _, action := range []string{"remove", "failed-load"} {
		t.Run(action, func(t *testing.T) {
			proctest.Run(t, 2, func(dir string) {
				e := profileFixture(t, dir)
				if err := os.MkdirAll(e.path(appArmorDir), 0o700); err != nil {
					t.Fatal(err)
				}
				if _, err := AppArmorApply(e); err != nil {
					t.Fatal(err)
				}
			}, func(p *proctest.Process) {
				e := profileFixture(t, p.Dir)
				if p.Index == 0 {
					e.Run = func(name string, args ...string) ([]byte, error) {
						if name != "apparmor_parser" {
							t.Fatalf("unexpected fixture call %s", name)
						}
						p.Barrier()
						time.Sleep(75 * time.Millisecond)
						if action == "failed-load" {
							return nil, errors.New("fixture parser refused")
						}
						return nil, nil
					}
					if action == "failed-load" {
						if _, err := AppArmorApply(e); err == nil {
							t.Fatal("expected parser refusal")
						}
					} else if _, err := AppArmorRemove(e); err != nil {
						t.Fatal(err)
					}
					return
				}
				p.Barrier()
				e.AgyPath = "/usr/local/bin/agy"
				if _, err := AppArmorApply(e); err != nil {
					t.Fatal(err)
				}
			}, func(dir string) {
				e := profileFixture(t, dir)
				e.AgyPath = "/usr/local/bin/agy"
				if st := AppArmorCheck(e); !st.Current {
					t.Fatalf("cleanup removed the successful writer's profile, installed=%t", st.Installed)
				}
			})
		})
	}
}

func TestProfileReaderDoesNotWaitForSetup(t *testing.T) {
	e := profileFixture(t, t.TempDir())
	if err := os.MkdirAll(e.path(appArmorDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.path(appArmorProfileFile), []byte("installed"), 0o600); err != nil {
		t.Fatal(err)
	}
	holder := e
	unlock, err := holder.LockProfile()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	start := time.Now()
	got, err := e.readProfile()
	if err != nil || string(got) != "installed" || time.Since(start) > 10*time.Second {
		t.Fatalf("read %q after %s: %v", got, time.Since(start), err)
	}
}
