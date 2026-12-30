package codex

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/testutil/realtemp"
)

func TestCodexCommandsCannotReadAnotherProgram(t *testing.T) {
	const planted = "ZZ-OTHER-PROGRAM"
	other := exec.Command("sleep", "600")
	other.Env, other.Dir = []string{"ZZ=" + planted}, realtemp.Dir(t)
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	probe := fmt.Sprintf("P=/proc/%d; cat $P/environ /proc/[0-9]*/environ 2>/dev/null | tr '\\0' '\\n' | grep '^ZZ='; "+
		"for f in cwd root exe; do test \"$(readlink $P/$f 2>/dev/null)\" = \"$(readlink /proc/self/$f)\" || readlink $P/$f; done; ls -l $P/fd 2>/dev/null | grep -- '->'; echo END", other.Process.Pid)
	if out, _ := exec.Command("/bin/sh", "-c", probe).Output(); !strings.Contains(string(out), planted) || !strings.Contains(string(out), other.Dir) || !strings.Contains(string(out), "->") {
		t.Fatalf("control: the probe sees nothing outside the sandbox: %s", out)
	}
	inside := "ZZ=inside sleep 2 & sleep 0.2; tr '\\0' '\\n' </proc/$!/environ | grep '^ZZ='"
	for name, limit := range map[string]func(*Driver) bool{
		"no limit": func(*Driver) bool { return true },
		"worktree": (*Driver).LimitReads,
		"project":  (*Driver).ReadProject,
		"hire":     (*Driver).LimitJobReads,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newSplitLab(t, true, false)
			l.d.ResetLimits()
			if !limit(l.d) {
				t.Fatal("the limit was refused")
			}
			if name == "project" {
				l.project = &project.View{Place: project.Place{Dir: l.work}, Found: project.Place{Dir: l.work}}
			}
			out := l.run(commandCall(inside), commandCall(probe))
			if !strings.Contains(out[0], "ZZ=inside") {
				t.Errorf("control: the probe cannot read a program of its own: %s", out[0])
			}
			if !strings.Contains(out[1], "END") || strings.Contains(out[1], "ZZ=") || strings.Contains(out[1], other.Dir) || strings.Contains(out[1], "->") {
				t.Errorf("a command read a program outside the sandbox: %s", out[1])
			}
		})
	}
}
