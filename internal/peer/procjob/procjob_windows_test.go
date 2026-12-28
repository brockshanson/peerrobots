//go:build windows

package procjob

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const roleEnv = "PROCJOB_TEST_ROLE"

func TestMain(m *testing.M) {
	switch os.Getenv(roleEnv) {
	case "child":
		gc := exec.Command(os.Args[0], "-test.run=^$")
		gc.Env = append(os.Environ(), roleEnv+"=grandchild")
		gc.Stdout = os.Stdout // the grandchild holds the child's stdout pipe
		if err := gc.Start(); err != nil {
			os.Exit(3)
		}
		_ = os.WriteFile(os.Getenv("PROCJOB_TEST_PIDFILE"), []byte(strconv.Itoa(gc.Process.Pid)), 0o644)
		time.Sleep(time.Minute)
		os.Exit(0)
	case "grandchild":
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func alive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

func startTree(t *testing.T, start func(*exec.Cmd) (*Job, error), extraEnv ...string) (cmd *exec.Cmd, job *Job, grandchild int) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "gc.pid")
	cmd = exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(append(os.Environ(), roleEnv+"=child", "PROCJOB_TEST_PIDFILE="+pidFile), extraEnv...)
	job, err := start(cmd)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(pidFile); err == nil && len(b) > 0 {
			grandchild, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			return cmd, job, grandchild
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("grandchild never reported its pid")
	return
}

func waitGone(t *testing.T, within time.Duration, pids ...int) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		any := false
		for _, p := range pids {
			if alive(p) {
				any = true
			}
		}
		if !any {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, p := range pids {
		if alive(p) {
			t.Errorf("pid %d still alive %s after the kill", p, within)
			if pr, err := os.FindProcess(p); err == nil {
				_ = pr.Kill()
			}
		}
	}
}

func TestTerminate_ReapsTheGrandchild(t *testing.T) {
	cmd, job, gc := startTree(t, Start)
	if job == nil {
		t.Fatal("Start returned no job on a host that supports them")
	}
	defer job.Close()
	if err := job.Terminate(); err != nil {
		t.Fatalf("Terminate: %v", err)
	}
	waitGone(t, 2*time.Second, cmd.Process.Pid, gc)
	_ = cmd.Wait()
}

func TestClose_ReapsWhatIsLeft(t *testing.T) {
	cmd, job, gc := startTree(t, Start)
	if err := job.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	waitGone(t, 2*time.Second, cmd.Process.Pid, gc)
	_ = cmd.Wait()
}

func TestTerminateNamed_FromOutside(t *testing.T) {
	name := EngagementJobName(fmt.Sprintf("eng_procjob_%d", time.Now().UnixNano()))
	named, err := newJob(name)
	if err != nil {
		t.Fatal(err)
	}
	defer named.Close()
	startInNamed := func(cmd *exec.Cmd) (*Job, error) {
		cmd.SysProcAttr = nil
		j, err := Start(cmd) // own job first, nested under the named one below
		if err != nil {
			return nil, err
		}
		ph, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
		if err != nil {
			return j, err
		}
		defer windows.CloseHandle(ph)
		return j, windows.AssignProcessToJobObject(named.h, ph)
	}
	cmd, own, gc := startTree(t, startInNamed)
	defer own.Close()

	found, err := TerminateNamed(name)
	if err != nil || !found {
		t.Fatalf("TerminateNamed = %v, %v; want found", found, err)
	}
	waitGone(t, 2*time.Second, cmd.Process.Pid, gc)
	_ = cmd.Wait()

	if found, err := TerminateNamed(name + "-absent"); found || err != nil {
		t.Fatalf("absent job: found=%v err=%v, want not found and no error", found, err)
	}
}

func TestControl_ProcessKillLeavesTheGrandchild(t *testing.T) {
	cmd, _, gc := startTree(t, func(c *exec.Cmd) (*Job, error) { return nil, c.Start() })
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	time.Sleep(200 * time.Millisecond)
	if !alive(gc) {
		t.Fatal("grandchild died with its parent; the tree-kill tests above prove nothing")
	}
	if pr, err := os.FindProcess(gc); err == nil {
		_ = pr.Kill()
	}
}
