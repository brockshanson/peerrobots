//go:build linux

// reap_linux_test.go answers: a Linux hire
// spawns `bwrap --die-with-parent -- agy`, so the provider pid the lease
// records is bwrap's, not agy's. These tests run the REAL bwrap around a
// fake agy that forks the two kinds of descendant a real agy can leave
// behind (its language server, fenceconfig.go agyTmpdirDroppings), both
// holding agy's stdout open:
//
//   - a group grandchild: a plain background child, same process group;
//   - a session grandchild: one that calls setsid(2) and so leaves the group.
//
// TestGeminiLinuxReap_WorkerDeathEndsSandbox's worker and the engage
// package's TestGeminiLinuxReap_LeaseKillKillsTree cover the other two of
// the four questions.
package gemini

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
)

const reapWorkerEnv = "PEER_TEST_GEMINI_REAP_WORKER"

const fakeAgyReapScript = `#!/bin/sh
if [ "$1" = "--version" ]; then echo "%s"; exit 0; fi
# $$ is the pid inside bwrap's pid namespace; the test maps it to the host
# pid (hostPid).
d="$PEER_REAP_MARKERS"
sh -c 'echo $$ > "$0/group.pid.tmp" && mv "$0/group.pid.tmp" "$0/group.pid"; exec sleep 300' "$d" &
setsid sh -c 'echo $$ > "$0/session.pid.tmp" && mv "$0/session.pid.tmp" "$0/session.pid"; exec sleep 300' "$d" &
echo $$ > "$d/agy.pid.tmp" && mv "$d/agy.pid.tmp" "$d/agy.pid"
exec sleep 300
`

type reapFixture struct {
	markers string
	spawn   outerSpawn
	env     []string
}

// newReapFixture forces buildLinuxSpawn down its wrapped branch with the
// REAL bwrapLookPath (TestBuildLinuxSpawn stubs it, so proves nothing
// here) by pointing the socket candidates at a throwaway AF_UNIX socket.
// With wrapped false it points them at nothing, the bare spawn a host
// without a Docker socket gets: no bwrap, so no pid namespace, and
// process-group kill is the only reaper.
func newReapFixture(t *testing.T, wrapped bool) *reapFixture {
	t.Helper()
	if _, err := exec.LookPath("bwrap"); err != nil && wrapped {
		t.Skip("bwrap not on PATH: the reaping tests need the real bubblewrap")
	}
	if wrapped {
		skipIfBwrapBlocked(t)
	}
	prev := linuxSocketCandidates
	t.Cleanup(func() { linuxSocketCandidates = prev })

	linuxSocketCandidates = nil
	if wrapped {
		sockDir := t.TempDir()
		sock := filepath.Join(sockDir, "s")
		l, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		linuxSocketCandidates = []string{sock}
	}

	if !wrapped {
		withUsernsProbe(t, usernsProbe{})
		old := bwrapLookPath
		t.Cleanup(func() { bwrapLookPath = old })
		bwrapLookPath = func() (string, error) { return "", exec.ErrNotFound }
	}

	bin := t.TempDir()
	script := fmt.Sprintf(fakeAgyReapScript, agyVersionMeasured)
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	spawn, err := buildLinuxSpawn(fenceWorkspaceWrite, "", filepath.Join(bin, "agy"), []string{"-p", "reap"})
	if err != nil {
		t.Fatal(err)
	}
	if wrapped != spawn.wrapped() || wrapped != (filepath.Base(spawn.Path) == "bwrap") {
		t.Fatalf("want wrapped=%v, got %s %q", wrapped, spawn.Path, spawn.Args)
	}
	markers := t.TempDir()
	return &reapFixture{
		markers: markers,
		spawn:   spawn,
		env:     append(os.Environ(), "PEER_REAP_MARKERS="+markers),
	}
}

type reapPids struct{ bwrap, agy, group, session int }

func (p reapPids) all() []reaped {
	return []reaped{{"bwrap", p.bwrap}, {"agy", p.agy}, {"group grandchild", p.group}, {"session grandchild", p.session}}
}

func waitPidFile(t *testing.T, path string) int {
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
	t.Fatalf("fake agy never wrote %s: bwrap did not run it", path)
	return 0
}

func (f *reapFixture) waitPids(t *testing.T, bwrapPid int) reapPids {
	t.Helper()
	p := reapPids{
		bwrap:   bwrapPid,
		agy:     mustHostPid(t, bwrapPid, waitPidFile(t, filepath.Join(f.markers, "agy.pid"))),
		group:   mustHostPid(t, bwrapPid, waitPidFile(t, filepath.Join(f.markers, "group.pid"))),
		session: mustHostPid(t, bwrapPid, waitPidFile(t, filepath.Join(f.markers, "session.pid"))),
	}
	t.Cleanup(func() {
		for _, r := range p.all() {
			if procAlive(r.pid) {
				_ = syscall.Kill(r.pid, syscall.SIGKILL)
			}
		}
	})
	return p
}

// procAlive is true while pid exists and is not a zombie. A zombie has
// already died; it only waits for its parent to collect it, and kill(pid, 0)
// would still report it.
func procAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	// The state field follows the parenthesised comm, which may hold spaces.
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	return i < 0 || i+2 >= len(s) || s[i+2] != 'Z'
}

type reaped struct {
	name string
	pid  int
}

func assertGone(t *testing.T, within time.Duration, procs ...reaped) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		anyAlive := false
		for _, p := range procs {
			anyAlive = anyAlive || procAlive(p.pid)
		}
		if !anyAlive {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, p := range procs {
		if procAlive(p.pid) {
			t.Errorf("%s (pid %d) still alive %v later", p.name, p.pid, within)
		}
	}
}

func (f *reapFixture) runAsync(t *testing.T, ctx context.Context) (int, <-chan error) {
	t.Helper()
	pidc := make(chan int, 1)
	done := make(chan error, 1)
	go func() {
		var stderr bytes.Buffer
		_, err := ExecRunner{}.Run(ctx, f.spawn.Path, f.spawn.Args, "", f.env, &stderr, nil, func(pid int) { pidc <- pid })
		done <- err
	}()
	select {
	case pid := <-pidc:
		return pid, done
	case err := <-done:
		t.Fatalf("Run returned before reporting a pid: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("Run never reported a pid")
	}
	return 0, nil
}

func assertReturns(t *testing.T, done <-chan error, within time.Duration) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(within):
		t.Errorf("Runner.Run had not returned %v after the provider tree should have ended", within)
	}
}

func TestGeminiLinuxReap_CtxCancelKillsTree(t *testing.T) {
	f := newReapFixture(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bwrapPid, done := f.runAsync(t, ctx)
	p := f.waitPids(t, bwrapPid)

	cancel()
	assertGone(t, 5*time.Second, p.all()...)
	assertReturns(t, done, 10*time.Second)
}

func TestGeminiLinuxReap_AgyDeathEndsBwrap(t *testing.T) {
	f := newReapFixture(t, true)
	bwrapPid, done := f.runAsync(t, context.Background())
	p := f.waitPids(t, bwrapPid)

	if err := syscall.Kill(p.agy, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	assertGone(t, 5*time.Second, p.all()...)
	assertReturns(t, done, 10*time.Second)
}

func TestGeminiLinuxReap_Bare(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(t *testing.T, cancel context.CancelFunc, p reapPids)
	}{
		{"cancel", func(t *testing.T, cancel context.CancelFunc, _ reapPids) { cancel() }},
		{"agy death", func(t *testing.T, _ context.CancelFunc, p reapPids) {
			if err := syscall.Kill(p.agy, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReapFixture(t, false)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			agyPid, done := f.runAsync(t, ctx)
			p := f.waitPids(t, agyPid)
			if p.bwrap != p.agy {
				t.Fatalf("bare spawn: the provider pid %d is not agy's %d", p.bwrap, p.agy)
			}
			tc.end(t, cancel, p)
			all := p.all()
			assertGone(t, 5*time.Second, all[1:3]...)
			assertReturns(t, done, 10*time.Second)
			assertKnownGap(t, all[3])
		})
	}
}

func assertKnownGap(t *testing.T, p reaped) {
	t.Helper()
	time.Sleep(200 * time.Millisecond)
	if !procAlive(p.pid) {
		t.Errorf("%s (pid %d) died: the bare-spawn known gap has closed; move it into assertGone", p.name, p.pid)
	}
}

func TestGeminiLinuxReap_WorkerDeathEndsSandbox(t *testing.T) {
	f := newReapFixture(t, true)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bwrapFile := filepath.Join(f.markers, "bwrap.pid")
	cmd := exec.Command(bin, "-test.run=^$")
	cmd.Env = append(f.env,
		reapWorkerEnv+"=1",
		"PEER_REAP_SPAWN_PATH="+f.spawn.Path,
		"PEER_REAP_SPAWN_ARGS="+strings.Join(f.spawn.Args, "\x1f"),
		"PEER_REAP_BWRAP_PID="+bwrapFile,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(waited) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-waited })

	p := f.waitPids(t, waitPidFile(t, bwrapFile))
	if err := syscall.Kill(cmd.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-waited
	assertGone(t, 5*time.Second, p.all()...)
}

func maybeRunReapWorker() {
	if os.Getenv(reapWorkerEnv) != "1" {
		return
	}
	args := strings.Split(os.Getenv("PEER_REAP_SPAWN_ARGS"), "\x1f")
	pidFile := os.Getenv("PEER_REAP_BWRAP_PID")
	var stderr bytes.Buffer
	_, err := ExecRunner{}.Run(context.Background(), os.Getenv("PEER_REAP_SPAWN_PATH"), args, "", os.Environ(), &stderr, nil, func(pid int) {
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

func mustHostPid(t *testing.T, root, nsPid int) int {
	t.Helper()
	if pid := hostPid(root, nsPid); pid > 0 {
		return pid
	}
	t.Fatalf("no host process under %d has namespace pid %d", root, nsPid)
	return 0
}
