//go:build linux

package copilot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/testutil/realtemp"
)

func TestSeatStartsBehindTheProcessWall(t *testing.T) {
	if procwall.Check() != nil {
		t.Skip("this host has no wall")
	}
	script := "cat /proc/$PPID/environ 2>/dev/null | wc -c"
	for _, tap := range []*provstream.Tap{nil, provstream.New(context.Background(), newTelemetryMapper(t.TempDir(), 1), nil, "eng_x", "copilot", provstream.StallConfig{})} {
		checkWalled(t, script, tap)
	}
}

func checkWalled(t *testing.T, script string, tap *provstream.Tap) {
	t.Helper()
	var errout bytes.Buffer
	got, err := (ExecRunner{}).Run(context.Background(), "/bin/sh", []string{"-c", script}, t.TempDir(), []string{"PATH=/usr/bin:/bin"}, &errout, tap, nil)
	if err != nil {
		t.Fatalf("%v: %s", err, errout.String())
	}
	if strings.TrimSpace(string(got)) != "0" {
		t.Fatalf("the seat read %s bytes of peer's own environment", strings.TrimSpace(string(got)))
	}
}

func TestAHiresCommandsCannotReadAnotherProgramsEnvironment(t *testing.T) {
	if bwrap, err := exec.LookPath("bwrap"); err != nil || exec.Command(bwrap, "--ro-bind", "/", "/", "/bin/true").Run() != nil {
		t.Skip("bubblewrap cannot start here, so a hire cannot either")
	}
	other := exec.Command("sleep", "60")
	other.Env = []string{"ZZ_OTHER_PROGRAM=planted"}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	script := fmt.Sprintf("cat /proc/%d/environ /proc/[0-9]*/environ 2>/dev/null | tr '\\0' '\\n' | grep -c ^ZZ_OTHER_PROGRAM=; true", other.Process.Pid)
	if out, _ := exec.Command("/bin/sh", "-c", script).Output(); strings.TrimSpace(string(out)) == "0" {
		t.Fatal("the probe cannot see the planted variable outside the job")
	}
	for _, sites := range [][]string{nil, {"go.dev"}} {
		d := New(Config{Platform: "linux", WorkspaceWrite: true})
		d.sites = sites
		spawn, err := d.buildHireSpawnAt(&scopedHome{root: realtemp.Dir(t)}, realtemp.Dir(t), "/bin/sh", []string{"-c", script})
		if err != nil {
			t.Fatal(err)
		}
		var errout bytes.Buffer
		out, err := (ExecRunner{}).Run(context.Background(), spawn.path, spawn.args, t.TempDir(), []string{"PATH=/usr/bin:/bin"}, &errout, nil, nil)
		if err != nil || strings.TrimSpace(string(out)) != "0" {
			t.Errorf("sites %v: planted variables seen %q, err %v: %s", sites, out, err, errout.String())
		}
	}
}

func TestTheQuickCheckNeedsTheWholeWriteFence(t *testing.T) {
	if bwrap, err := exec.LookPath("bwrap"); err != nil || exec.Command(bwrap, "--ro-bind", "/", "/", "/bin/true").Run() != nil {
		t.Skip("bubblewrap cannot start here, so a hire cannot either")
	}
	was := nestedCheck
	t.Cleanup(func() { nestedCheck = was })
	nestedCheck = func(string) error { return nil }
	home := realtemp.Dir(t)
	d := New(Config{Platform: "linux", WorkspaceWrite: true, RealHome: home, Environ: func() []string { return nil }})
	work := realtemp.Dir(t)
	spawn, err := d.buildHireSpawnAt(&scopedHome{root: realtemp.Dir(t)}, work, "/bin/sh", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.quickCheckHire(context.Background(), spawn, work); err != nil {
		t.Fatalf("a whole fence: %v", err)
	}
	for want, mount := range map[string][]string{
		"a write outside the job's folder was not stopped":       {"--bind", home, home},
		"a write in the job's folder is allowed, but it did not": {"--ro-bind", work, work},
		"a look at its own process is allowed, but it did not":   {"--ro-bind", "/proc", "/proc"},
	} {
		broken := spawn
		broken.args = slices.Insert(slices.Clone(spawn.args), slices.Index(spawn.args, "--"), mount...)
		if err := d.quickCheckHire(context.Background(), broken, work); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", mount, err)
		}
	}
}

func TestACopilotJobIsRefusedWhereNoSandboxNests(t *testing.T) {
	was := nestedCheck
	t.Cleanup(func() { nestedCheck = was })
	nestedCheck = func(string) error { return errors.New("no sandbox inside bubblewrap") }
	for _, write := range []bool{false, true} {
		d := New(Config{Platform: "linux", WorkspaceWrite: write})
		if err := d.quickCheckHire(t.Context(), hireSpawn{path: "/usr/bin/bwrap"}, ""); err == nil || err.Error() != "no sandbox inside bubblewrap" {
			t.Errorf("write=%t: %v", write, err)
		}
	}
}
