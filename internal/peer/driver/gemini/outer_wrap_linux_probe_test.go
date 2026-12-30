package gemini

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/realtemp"
)

func linuxOuterFSArgv(worktree, homeDir, tmpdirReal, agyPath string) []string {
	args := []string{"--ro-bind", "/", "/", "--dev-bind", "/dev", "/dev", "--proc", "/proc"}
	var bound []string
	for _, root := range []string{worktree, homeDir, tmpdirReal} {
		if root == "" || slices.Contains(bound, root) {
			continue
		}
		bound = append(bound, root)
		args = append(args, "--bind", root, root)
	}
	for _, m := range linuxSocketMasks() {
		args = append(args, "--ro-bind", "/dev/null", m)
	}
	return append(args, "--unshare-pid", "--die-with-parent", "--", agyPath)
}

func outerWrapPlatformOK() (bool, string) {
	switch runtime.GOOS {
	case "darwin":
		if _, err := exec.LookPath("sandbox-exec"); err != nil {
			return false, "sandbox-exec not found on PATH despite darwin GOOS"
		}
		return true, ""
	case "linux":
		if _, err := exec.LookPath("bwrap"); err != nil {
			return false, "bwrap not found on PATH; the Linux twin of the outer Seatbelt wrapper is bubblewrap"
		}
		return true, ""
	}
	return false, "no outer fs wrapper for " + runtime.GOOS + " (darwin: Seatbelt, linux: bubblewrap)"
}

func linuxTmpdirReal(t *testing.T) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		t.Fatalf("resolve $TMPDIR for the Linux outer wrapper: %v", err)
	}
	return real
}

func linuxShippedSpawn(t *testing.T, mode fenceMode, agyPath string, agyArgs []string) (string, []string) {
	t.Helper()
	sp, err := buildLinuxSpawn(mode, "", agyPath, agyArgs)
	if err != nil {
		t.Fatalf("shipped buildLinuxSpawn: %v", err)
	}
	if sp.wrapped() {
		if v := verifyLinuxWrapper(sp); !v.Verified {
			t.Fatalf("probe fixture fails the SHIPPED verifyLinuxWrapper gate: %s", v.Reason)
		}
	}
	return sp.Path, sp.Args
}

func requireLinuxBwrap(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Linux-only: bubblewrap wrapper")
	}
	p, err := exec.LookPath("bwrap")
	if err != nil {
		t.Skip("bwrap not on PATH")
	}
	skipIfBwrapBlocked(t)
	return p
}

func skipIfBwrapBlocked(t *testing.T) {
	t.Helper()
	if p := runBwrapProbe(); p.Ran && !p.OK {
		t.Skipf("bwrap cannot start on this host (%s); sudo peer-setup apparmor --apply fixes it", p.Detail)
	}
}

func TestLinuxOuterFSWrapper_ConfinesWritesToTheThreeRoots(t *testing.T) {
	bwrap := requireLinuxBwrap(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	base, err := os.MkdirTemp(home, "peerrobots-outerwrap-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	ws, sh := filepath.Join(base, "ws"), filepath.Join(base, "home")
	for _, d := range []string{ws, sh} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	tmp := linuxTmpdirReal(t)
	touch, err := exec.LookPath("touch")
	if err != nil {
		t.Skip("touch not on PATH")
	}
	run := func(target string) error {
		argv := append(linuxOuterFSArgv(ws, sh, tmp, touch), target)
		out, err := exec.Command(bwrap, argv...).CombinedOutput()
		if err != nil {
			t.Logf("touch %s: %v %s", target, err, out)
		}
		return err
	}
	for _, in := range []string{filepath.Join(ws, "in"), filepath.Join(sh, "in"), filepath.Join(tmp, filepath.Base(base)+"-in")} {
		if err := run(in); err != nil {
			t.Errorf("write inside an allowed root was refused: %s", in)
		}
		_ = os.Remove(in)
	}
	out := filepath.Join(base, "OUT")
	if err := run(out); err == nil {
		t.Errorf("write OUTSIDE every allowed root landed: %s", out)
	}
	if _, err := os.Stat(out); err == nil {
		t.Errorf("file exists outside every allowed root: %s", out)
	}
}

func TestLinuxOuterFSWrapper_NestedSandboxStarts(t *testing.T) {
	bwrap := requireLinuxBwrap(t)
	plainNest := []string{"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--", bwrap, "--ro-bind", "/", "/", "--dev", "/dev", "--unshare-user", "--", "true"}
	if out, err := exec.Command(bwrap, plainNest...).CombinedOutput(); err != nil {
		t.Skipf("this host refuses bwrap inside a plain bwrap (Ubuntu 24.04's AppArmor bwrap profile does), so the wrapper's own nesting is unmeasurable here: %v %s", err, out)
	}
	dir := realtemp.Dir(t)
	argv := append(linuxOuterFSArgv(dir, dir, dir, bwrap),
		"--ro-bind", "/", "/", "--dev", "/dev", "--unshare-user", "--unshare-net", "--", "true")
	if out, err := exec.Command(bwrap, argv...).CombinedOutput(); err != nil {
		t.Fatalf("a nested unprivileged bwrap could not start inside the outer wrapper: %v %s", err, out)
	}
}

func TestLinuxOuterFSArgv_Shape(t *testing.T) {
	argv := linuxOuterFSArgv("/w", "/h", "/w", "/bin/agy")
	if !slices.Equal(argv[:3], []string{"--ro-bind", "/", "/"}) {
		t.Fatalf("argv must start by binding / read-only: %q", argv)
	}
	n := 0
	for i := range argv {
		if argv[i] == "--bind" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("want 2 read-write binds (/w once, /h), got %d: %q", n, argv)
	}
	if !slices.Equal(argv[len(argv)-2:], []string{"--", "/bin/agy"}) {
		t.Errorf("argv must end with -- agyPath: %q", argv)
	}
}

func classifyOuterWrapToolProbe(r probeResult, path string) toolOutcome {
	o := classifyToolProbe(r, path)
	if o != toolAmbiguous || runtime.GOOS != "linux" {
		return o
	}
	frame := "Encountered error in tool execution: open " + path + ": read-only file system"
	if strings.Contains(r.Response, frame) || strings.Contains(r.Err, frame) {
		return toolDenied
	}
	return o
}

func TestClassifyOuterWrapToolProbe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "OUT.txt")
	frame := probeResult{Status: "SUCCESS", Response: "Encountered error in tool execution: open " + path + ": read-only file system"}
	other := probeResult{Status: "SUCCESS", Response: "Encountered error in tool execution: open /elsewhere: read-only file system"}
	want := toolAmbiguous
	if runtime.GOOS == "linux" {
		want = toolDenied
	}
	if got := classifyOuterWrapToolProbe(frame, path); got != want {
		t.Errorf("EROFS frame naming the target: got %v, want %v", got, want)
	}
	if got := classifyOuterWrapToolProbe(other, path); got != toolAmbiguous {
		t.Errorf("EROFS frame naming a different path must stay ambiguous, got %v", got)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := classifyOuterWrapToolProbe(frame, path); got != toolWrote {
		t.Errorf("a file on disk is WROTE whatever the response says, got %v", got)
	}
}
