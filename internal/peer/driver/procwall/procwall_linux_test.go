//go:build linux

package procwall

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const canary = "PEER_WALL_CANARY=fake-value"

func decoy(t *testing.T) string {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	cmd.Env = []string{canary}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	environ := filepath.Join("/proc", strconv.Itoa(cmd.Process.Pid), "environ")
	for range 1000 {
		if raw, err := os.ReadFile(environ); err == nil && bytes.Contains(raw, []byte(canary)) {
			return environ
		}
	}
	t.Skipf("control: this host does not expose %s even without the wall", environ)
	return ""
}

func shell(t *testing.T, m method, bwrap, script string) string {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Dir = t.TempDir()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := start(cmd, m, bwrap); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	return out.String()
}

func TestWallHidesOtherProcessesEnvironment(t *testing.T) {
	environ := decoy(t)
	script := "cat " + environ + " || true; mkdir a b; echo hi > a/f; mv a/f b/f; cat b/f"
	if got := shell(t, none, "", script); !strings.Contains(got, canary) {
		t.Fatalf("control: an unwalled child must read the canary, got %q", got)
	}
	ran := false
	if landlockABI() >= 2 {
		ran = true
		if got := shell(t, landlock, "", script); strings.Contains(got, canary) || !strings.Contains(got, "hi\n") {
			t.Errorf("landlock: got %q, want no canary and a working move", got)
		}
	}
	if m, path := pick(0, exec.LookPath, func(p string) bool {
		return exec.Command(p, "--ro-bind", "/", "/", "--", "/bin/true").Run() == nil
	}); m == bubblewrap {
		ran = true
		if got := shell(t, bubblewrap, path, script); strings.Contains(got, canary) || !strings.Contains(got, "hi\n") {
			t.Errorf("bubblewrap: got %q, want no canary and a working move", got)
		}
	}
	if !ran {
		t.Skip("neither Landlock nor bubblewrap works here")
	}
}

func TestWallLeavesThisProcessUnrestricted(t *testing.T) {
	if landlockABI() < 2 {
		t.Skip("no Landlock")
	}
	for range 20 {
		shell(t, landlock, "", "true")
	}
	var restricted []string
	for range 200 {
		restricted = nil
		threads, err := filepath.Glob("/proc/self/task/*/status")
		if err != nil || len(threads) == 0 {
			t.Fatalf("list threads: %v (%d)", err, len(threads))
		}
		for _, path := range threads {
			if raw, err := os.ReadFile(path); err == nil && strings.Contains(string(raw), "NoNewPrivs:\t1\n") {
				restricted = append(restricted, path)
			}
		}
		if len(restricted) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("restricted threads stayed in this process: %v", restricted)
}

func TestWallNeverRestrictsTheMainThread(t *testing.T) {
	if landlockABI() < 2 {
		t.Skip("no Landlock")
	}
	own := filepath.Join("/proc", strconv.Itoa(os.Getpid()), "environ")
	for i := range 300 {
		if got := shell(t, landlock, "", "cat "+own+" 2>/dev/null | wc -c"); strings.TrimSpace(got) != "0" {
			t.Fatalf("start %d: the seat read %s bytes of this process's environment", i, strings.TrimSpace(got))
		}
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil || !strings.Contains(string(status), "NoNewPrivs:\t0\n") {
		t.Fatalf("the main thread was restricted (err=%v)", err)
	}
}

func TestPickPrefersLandlockThenBubblewrap(t *testing.T) {
	found := func(string) (string, error) { return "/usr/bin/bwrap", nil }
	missing := func(string) (string, error) { return "", errors.New("missing") }
	yes, no := func(string) bool { return true }, func(string) bool { return false }
	for _, c := range []struct {
		name   string
		abi    int
		look   func(string) (string, error)
		starts func(string) bool
		want   method
	}{
		{"new kernel", 2, found, yes, landlock},
		{"ABI 1 breaks renames", 1, found, yes, bubblewrap},
		{"old kernel, bwrap blocked", 0, found, no, none},
		{"old kernel, no bwrap", 1, missing, yes, none},
	} {
		if got, _ := pick(c.abi, c.look, c.starts); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestStartLeavesBwrapAlone(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "bwrap")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\ngrep NoNewPrivs /proc/self/status\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(fake)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := Start(cmd); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(out.String()); len(got) != 2 || got[1] != "0" {
		t.Fatalf("bwrap was started behind the wall: %q", out.String())
	}
}

func TestTheQuickCheckNeedsAWorkingWall(t *testing.T) {
	decoy(t)
	m, bwrap := choose()
	if m == none {
		t.Skip("no wall here")
	}
	if err := quickCheck(m, bwrap); err != nil {
		t.Errorf("a working wall: %v", err)
	}
	if err := quickCheck(method(99), ""); err == nil || !strings.Contains(err.Error(), "was not stopped") {
		t.Errorf("a wall that does nothing: %v", err)
	}
	if err := quickCheck(none, ""); err != nil {
		t.Errorf("no wall, which the seat's own claims already say: %v", err)
	}
}

func BenchmarkQuickCheck(b *testing.B) {
	m, bwrap := choose()
	var took []time.Duration
	for b.Loop() {
		start := time.Now()
		if err := quickCheck(m, bwrap); err != nil {
			b.Fatal(err)
		}
		took = append(took, time.Since(start))
	}
	slices.Sort(took)
	b.ReportMetric(float64(took[len(took)/2].Microseconds())/1000, "median-ms")
	b.ReportMetric(float64(took[len(took)*95/100].Microseconds())/1000, "p95-ms")
}

func TestStartingAnAgentKeepsEarlierSandboxesAlive(t *testing.T) {
	if landlockABI() < 2 {
		t.Skip("this kernel starts no agent through Landlock")
	}
	for i := range 40 {
		sandbox := exec.Command("sleep", "60")
		sandbox.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
		if err := sandbox.Start(); err != nil {
			t.Fatal(err)
		}
		ended := make(chan error, 1)
		go func() { ended <- sandbox.Wait() }()
		shell(t, landlock, "", "true")
		select {
		case err := <-ended:
			t.Fatalf("start %d ended a sandbox that was running: %v", i, err)
		case <-time.After(20 * time.Millisecond):
		}
		_ = sandbox.Process.Kill()
		<-ended
	}
}
