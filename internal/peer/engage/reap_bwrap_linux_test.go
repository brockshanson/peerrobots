//go:build linux

// reap_bwrap_linux_test.go answers: does `peer hire kill`
// (killVoiceProcess, signalling the lease's Pid and ProviderPid) take down a
// Linux gemini provider, given that ProviderPid is bwrap's pid rather than
// agy's? The gemini package's TestGeminiLinuxReap_* answer sibling
// questions; this one needs the engage lease path, so it lives here.
//
// The worker is this test binary re-executed as a Setsid child (the shape
// of a detached hire worker) running the real gemini.ExecRunner. The bwrap
// argv comes from outerfence.LinuxBwrapArgv, the shape production launches.
package engage

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

const reapWorkerEnv = "PEER_TEST_ENGAGE_REAP_WORKER"

const appArmorUsernsSysctl = "/proc/sys/kernel/apparmor_restrict_unprivileged_userns"

const fakeAgyReapScript = `#!/bin/sh
# $$ is the pid inside bwrap's pid namespace; the test maps it to the host
# pid (hostPid).
d="$PEER_REAP_MARKERS"
sh -c 'echo $$ > "$0/group.pid.tmp" && mv "$0/group.pid.tmp" "$0/group.pid"; exec sleep 300' "$d" &
setsid sh -c 'echo $$ > "$0/session.pid.tmp" && mv "$0/session.pid.tmp" "$0/session.pid"; exec sleep 300' "$d" &
echo $$ > "$d/agy.pid.tmp" && mv "$d/agy.pid.tmp" "$d/agy.pid"
exec sleep 300
`

func reapPidFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s never appeared: the worker did not run bwrap and the fake agy", path)
	return 0
}

func reapAlive(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	return i < 0 || i+2 >= len(s) || s[i+2] != 'Z'
}

func TestGeminiLinuxReap_LeaseKillKillsTree(t *testing.T) {
	leaseKillTree(t, true)
}

func TestGeminiLinuxReap_LeaseKillBare(t *testing.T) {
	leaseKillTree(t, false)
}

func requireBwrapReap(t *testing.T, bwrap, socket string) {
	t.Helper()
	argv := outerfence.LinuxBwrapArgv([]string{socket}, nil, "/bin/true")
	out, err := exec.Command(bwrap, argv...).CombinedOutput()
	if err == nil {
		return
	}

	restrict := "unavailable"
	if value, readErr := os.ReadFile(appArmorUsernsSysctl); readErr == nil {
		restrict = strings.TrimSpace(string(value))
	}
	t.Skipf("bwrap cannot start the mount and PID namespace with the socket mask this test needs: %v %s; kernel.apparmor_restrict_unprivileged_userns=%s", err, strings.TrimSpace(string(out)), restrict)
}

func leaseKillTree(t *testing.T, wrapped bool) {
	t.Helper()
	bwrap, err := exec.LookPath("bwrap")
	if err != nil && wrapped {
		t.Skip("bwrap not on PATH: the reaping tests need the real bubblewrap")
	}
	dir := t.TempDir()
	sock := filepath.Join(dir, "docker.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	agy := filepath.Join(dir, "agy")
	if err := os.WriteFile(agy, []byte(fakeAgyReapScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if wrapped {
		requireBwrapReap(t, bwrap, sock)
	}
	markers := t.TempDir()
	argv := append(outerfence.LinuxBwrapArgv([]string{sock}, nil, agy), "-p", "reap")
	spawnPath := bwrap
	if !wrapped {
		spawnPath, argv = agy, []string{"-p", "reap"}
	}

	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bwrapFile := filepath.Join(markers, "bwrap.pid")
	cmd := exec.Command(bin, "-test.run=^$")
	cmd.Env = append(os.Environ(),
		reapWorkerEnv+"=1",
		"PEER_REAP_MARKERS="+markers,
		"PEER_REAP_SPAWN_PATH="+spawnPath,
		"PEER_REAP_SPAWN_ARGS="+strings.Join(argv, "\x1f"),
		"PEER_REAP_BWRAP_PID="+bwrapFile,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(waited) }()

	provider := reapPidFile(t, bwrapFile)
	host := func(name string) int {
		ns := reapPidFile(t, filepath.Join(markers, name))
		pid := hostPid(provider, ns)
		if pid == 0 {
			t.Fatalf("no host process under %d has namespace pid %d (%s)", provider, ns, name)
		}
		return pid
	}
	procs := []struct {
		name string
		pid  int
	}{
		{"worker", cmd.Process.Pid},
		{"bwrap", provider},
		{"agy", host("agy.pid")},
		{"group grandchild", host("group.pid")},
		{"session grandchild", host("session.pid")},
	}
	t.Cleanup(func() {
		for _, p := range procs {
			if reapAlive(p.pid) {
				_ = syscall.Kill(p.pid, syscall.SIGKILL)
			}
		}
		<-waited
	})

	leaseDir := t.TempDir()
	const id = "reap-voice"
	writeTestLease(t, leaseDir, id, cmd.Process.Pid)
	lease, err := supervisor.LoadLease(leaseDir, id)
	if err != nil {
		t.Fatal(err)
	}
	providerPid := procs[1].pid
	lease.ProviderPid = &providerPid
	writeTestLeaseRecord(t, leaseDir, lease)

	signaled, kerr := killVoiceProcess(leaseDir, id, supervisor.DefaultPidProbe, killGraceTerminate)
	if !signaled || kerr != nil {
		t.Fatalf("killVoiceProcess = %v, %v; want signaled, no error", signaled, kerr)
	}
	<-waited

	mustDie := procs
	if !wrapped {
		mustDie = procs[:4]
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		alive := false
		for _, p := range mustDie {
			alive = alive || reapAlive(p.pid)
		}
		if !alive {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, p := range mustDie {
		if reapAlive(p.pid) {
			t.Errorf("%s (pid %d) still alive after the lease kill", p.name, p.pid)
		}
	}
	if !wrapped {
		time.Sleep(200 * time.Millisecond)
		if s := procs[4]; !reapAlive(s.pid) {
			t.Errorf("%s (pid %d) died: the bare-spawn known gap has closed; require it to die above", s.name, s.pid)
		}
	}
}

func maybeRunReapWorker() {
	if os.Getenv(reapWorkerEnv) != "1" {
		return
	}
	args := strings.Split(os.Getenv("PEER_REAP_SPAWN_ARGS"), "\x1f")
	pidFile := os.Getenv("PEER_REAP_BWRAP_PID")
	var stderr bytes.Buffer
	_, err := gemini.ExecRunner{}.Run(context.Background(), os.Getenv("PEER_REAP_SPAWN_PATH"), args, "", os.Environ(), &stderr, nil, func(pid int) {
		_ = os.WriteFile(pidFile+".tmp", []byte(strconv.Itoa(pid)), 0o600)
		_ = os.Rename(pidFile+".tmp", pidFile)
	})
	fmt.Fprintf(os.Stderr, "reap worker: Run returned %v\n", err)
	os.Exit(3)
}

// hostPid maps a pid the fake agy recorded ($$, which inside bwrap's pid
// namespace is the namespace's pid) to the host pid the test signals and
// polls: the descendant of root whose innermost NSpid is nsPid. On a bare
// spawn there is no namespace and the two are the same pid.
func hostPid(root, nsPid int) int {
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
		if err != nil {
			continue
		}
		var ns []string
		ppid := 0
		for _, line := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(line, "NSpid:"); ok {
				ns = strings.Fields(v)
			}
			if v, ok := strings.CutPrefix(line, "PPid:"); ok {
				ppid, _ = strconv.Atoi(strings.TrimSpace(v))
			}
		}
		if len(ns) == 0 || ns[len(ns)-1] != strconv.Itoa(nsPid) {
			continue
		}
		if pid == root {
			return pid
		}
		for p, hops := ppid, 0; p > 1 && hops < 64; hops++ {
			if p == root {
				return pid
			}
			p = parentPid(p)
		}
	}
	return 0
}

func parentPid(pid int) int {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "PPid:"); ok {
			p, _ := strconv.Atoi(strings.TrimSpace(v))
			return p
		}
	}
	return 0
}
