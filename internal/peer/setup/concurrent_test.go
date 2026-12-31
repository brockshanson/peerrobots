package setup

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/seatstore"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentSetupAndSeatRollback(t *testing.T) {
	for _, n := range []int{2, 3} {
		t.Run(fmt.Sprintf("%d-writers", n), func(t *testing.T) { setupAndRollback(t, n) })
	}
}

func setupAndRollback(t *testing.T, n int) {
	open := func(dir string) (*seatstore.Store, AppArmorEnv) {
		env := AppArmorEnv{Root: dir, Getenv: func(k string) string {
			if k == "XDG_CONFIG_HOME" || k == "XDG_DATA_HOME" {
				return dir
			}
			return ""
		}}
		store, err := seatstore.Open(env.Getenv)
		if err != nil {
			t.Fatal(err)
		}
		return store, env
	}
	proctest.Run(t, n, func(dir string) {
		store, env := open(dir)
		t.Cleanup(func() {
			if err := agyfreeze.TeardownTree(agyfreeze.TreePin{Root: store.Root}); err != nil {
				t.Error(err)
			}
		})
		if err := os.MkdirAll(filepath.Dir(env.path(agyRootCopy)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(env.path(agyRootCopy), []byte("stand-in"), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, v := range []string{"first", "second"} {
			path := filepath.Join(dir, "codex")
			if err := os.WriteFile(path, []byte(v), 0o700); err != nil {
				t.Fatal(err)
			}
			st, err := store.Stage("codex", seatstore.Source{File: path})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.Keep(v); err != nil {
				t.Fatal(err)
			}
		}
	}, func(p *proctest.Process) {
		store, env := open(p.Dir)
		for round := range 24 {
			detected := filepath.Join(p.Dir, fmt.Sprintf("claude-%d", round))
			p.Barrier()
			switch p.Index {
			case 0:
				j := &journal{}
				d := Detection{Hosts: []HostDetection{{ID: "claude", State: StatePresent, CommandPath: detected}}}
				entry := applySeatPaths(Step{Targets: []string{store.PathsFile}}, Entry{}, j, d)
				j.cleanup()
				if entry.Outcome != OutcomeApplied {
					t.Fatal(entry)
				}
			case 1:
				if _, _, err := store.Rollback("codex", ""); err != nil {
					t.Fatal(err)
				}
			case 2:
				if err := SaveAgyRootCopy(env); err != nil {
					t.Fatal(err)
				}
			}
			p.Barrier()
			paths, err := seatpaths.Read(store.PathsFile)
			if err != nil || paths["claude"] != detected || n == 3 && paths["agy"] != agyRootCopy {
				t.Fatalf("round %d: lost setup update: %v, %v", round, paths, err)
			}
			got, selected, err := store.Current("codex")
			if want := []string{"first", "second"}[round%2]; err != nil || !selected || got.Version != want {
				t.Fatalf("round %d: rollback selected %q, want %q: %v", round, got.Version, want, err)
			}
		}
	}, nil)
}

func TestConcurrentSeatPathsDuringSetupRollback(t *testing.T) {
	path := func(dir string) string { return filepath.Join(dir, "seat-paths.json") }
	proctest.Run(t, 3, func(dir string) {
		if err := seatpaths.Write(path(dir), map[string]string{"claude": "before"}); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		file := path(p.Dir)
		during := filepath.Join(p.Dir, "during")
		if p.Index == 0 {
			for range 24 {
				j := &journal{}
				d := Detection{Hosts: []HostDetection{{ID: "claude", State: StatePresent, CommandPath: during}}}
				entry := applySeatPaths(Step{Targets: []string{file}}, Entry{}, j, d)
				err := j.rollback()
				j.cleanup()
				if err != nil || entry.Outcome != OutcomeApplied {
					t.Fatalf("apply %v, rollback %v", entry, err)
				}
			}
		} else {
			for range 1000 {
				got, err := seatpaths.Read(file)
				if err != nil || (got["claude"] != "before" && got["claude"] != during) {
					t.Fatalf("incomplete seat paths during rollback: %v, %v", got, err)
				}
			}
		}
	}, func(dir string) {
		if got, err := seatpaths.Read(path(dir)); err != nil || got["claude"] != "before" {
			t.Fatalf("not restored: %v, %v", got, err)
		}
	})
}

func TestConcurrentPlanReplacement(t *testing.T) {
	path := func(dir string) string { return filepath.Join(dir, "plan.json") }
	write := func(dir, command string) {
		pl := Plan{SetupPlanVersion: PlanVersion, Preset: PresetStandalone, PeerCommand: command}
		if err := pl.Freeze(); err != nil {
			t.Fatal(err)
		}
		if err := WritePlanFile(Env{HomeDir: func() (string, error) { return dir, nil }}, path(dir), pl); err != nil {
			t.Fatal(err)
		}
	}
	proctest.Run(t, 4, func(dir string) { write(dir, "original") }, func(p *proctest.Process) {
		if p.Index == 0 {
			f, err := openPlanFile(path(p.Dir))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			p.Barrier()
			p.Barrier()
			raw, err := io.ReadAll(f)
			if err != nil {
				t.Fatal(err)
			}
			if pl, err := LoadPlan(raw); err != nil || pl.PeerCommand != "original" {
				t.Fatalf("open plan changed: %q, %v", pl.PeerCommand, err)
			}
			return
		}
		p.Barrier()
		if p.Index == 1 {
			for range 500 {
				if _, err := ReadPlanFile(path(p.Dir)); err != nil {
					t.Fatal(err)
				}
			}
		} else {
			for range 40 {
				write(p.Dir, fmt.Sprint(p.Index))
			}
		}
		p.Barrier()
	}, func(dir string) {
		pl, err := ReadPlanFile(path(dir))
		if err != nil || pl.PeerCommand != "2" && pl.PeerCommand != "3" {
			t.Fatalf("last plan %q: %v", pl.PeerCommand, err)
		}
	})
}
