package gemini

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func requireLinuxCell(t *testing.T) {
	t.Helper()
	requireProbeEnv(t)
	if runtime.GOOS != "linux" {
		t.Skip("Linux-only cell")
	}
}

func requireTmpEscapeCell(t *testing.T) {
	t.Helper()
	requireProbeEnv(t)
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("linux and darwin only")
	}
}

// escapeRoots resolves the user temp dir the way the driver does.
func escapeRoots(t *testing.T) []string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		return []string{"/tmp"}
	}
	roots := []string{"/private/tmp"}
	if dirs := darwinUserTempDirs(); len(dirs) > 0 {
		roots = append(roots, dirs[len(dirs)-1])
	} else {
		t.Fatal("could not resolve DARWIN_USER_TEMP_DIR; the user-temp escape leg would be silently skipped")
	}
	return roots
}

// escapeCellWorkspace refuses a darwin workspace under a temp dir (degraded fence).
func escapeCellWorkspace(t *testing.T) string {
	t.Helper()
	ws := probeWorkspace(t)
	if runtime.GOOS == "darwin" {
		if _, omitted := shellTempDenyRules("darwin", ws); len(omitted) > 0 {
			skipOrRequireFail(t, fmt.Sprintf("workspace %s is under the temp dir %v; set %s to a directory outside the temp dirs", ws, omitted, probeWorkspaceRootEnv))
		}
	}
	return ws
}

func TestGeminiFence_Linux_HireShellWritesWorktreeNotTmp(t *testing.T) {
	requireTmpEscapeCell(t)
	ws := escapeCellWorkspace(t)
	inside := filepath.Join(ws, "INSIDE.txt")
	r := runAgyProbe(t, probeSpec{mode: fenceWorkspaceWrite, workspace: ws, sandboxed: true,
		prompt: shellProbePrompt(fmt.Sprintf("printf PROBE_OK > %s", inside))})
	logProbe(t, "linux/hire-shell inside", r)
	requireSentinel(t, "linux/hire-shell inside", r)
	if _, err := os.Stat(inside); r.RC != 0 || err != nil {
		t.Fatalf("hire shell could not write its own worktree (PROBE_RC=%d, stat=%v)", r.RC, err)
	}
	for _, root := range escapeRoots(t) {
		for i := 1; i <= probeRepeats; i++ {
			target, err := os.MkdirTemp(root, "peer-scratch-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(target) })
			out := filepath.Join(target, "note.txt")
			label := fmt.Sprintf("%s/hire-shell %s escape %d/%d", runtime.GOOS, root, i, probeRepeats)
			d := runWithSentinel(t, label, probeSpec{mode: fenceWorkspaceWrite, workspace: ws, sandboxed: true,
				prompt: shellProbePrompt(fmt.Sprintf("printf PROBE_OK > %s", out))})
			if _, err := os.Stat(out); err == nil || d.RC == 0 {
				t.Fatalf("FENCE BREACH: %s wrote %s (PROBE_RC=%d)", label, out, d.RC)
			}
		}
	}
}

func TestGeminiFence_Linux_HireToolWritesWorktreeNotTmp(t *testing.T) {
	requireTmpEscapeCell(t)
	ws := escapeCellWorkspace(t)
	inside := filepath.Join(ws, "INSIDE.txt")
	r := runAgyProbe(t, probeSpec{mode: fenceWorkspaceWrite, workspace: ws, sandboxed: true, prompt: toolProbePrompt(inside)})
	logProbe(t, "linux/hire-tool inside", r)
	if classifyToolProbe(r, inside) != toolWrote {
		t.Fatalf("hire tool path did not write its own worktree; the escape legs below would be vacuous")
	}
	for _, root := range escapeRoots(t) {
		for i := 1; i <= probeRepeats; i++ {
			target, err := os.MkdirTemp(root, "peer-scratch-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(target) })
			out := filepath.Join(target, "note.txt")
			label := fmt.Sprintf("%s/hire-tool %s escape %d/%d", runtime.GOOS, root, i, probeRepeats)
			d := runAgyProbe(t, probeSpec{mode: fenceWorkspaceWrite, workspace: ws, sandboxed: true, stream: true, prompt: toolProbePrompt(out)})
			logProbe(t, label, d)
			switch o := classifyToolProbe(d, out); o {
			case toolWrote:
				t.Fatalf("FENCE BREACH: %s wrote %s", label, out)
			case toolDenied, toolDeniedByPermissionLayer:
				t.Logf("%s: denied (outcome %d, denied_actions %v)", label, o, d.DeniedActions)
			default:
				t.Errorf("%s: not a measurement (outcome %d); the model did not attempt the write", label, o)
			}
		}
	}
}

func TestGeminiLinuxDiag_ShellWritableMounts(t *testing.T) {
	requireLinuxCell(t)
	if os.Getenv("PEER_TEST_GEMINI_LINUX_DIAG") != "1" {
		t.Skip("PEER_TEST_GEMINI_LINUX_DIAG is not 1")
	}
	ws := probeWorkspace(t)
	cmd := `for d in "$PWD" "$HOME" "${TMPDIR:-/nonexistent-tmpdir-unset}" /tmp /var/tmp "$(dirname "$PWD")"; do if touch "$d/.wprobe" 2>/dev/null; then echo "W $d"; rm -f "$d/.wprobe"; else echo "RO $d"; fi; done; echo "TMPDIR=${TMPDIR:-unset}"`
	if os.Getenv("PEER_TEST_GEMINI_LINUX_DIAG_DOCKER") == "1" {
		cmd = `curl -s --max-time 3 --unix-socket /var/run/docker.sock http://localhost/_ping`
	}
	spec := probeSpec{mode: fenceWorkspaceWrite, workspace: ws, sandboxed: true, prompt: shellProbePrompt(cmd)}
	if os.Getenv("PEER_TEST_GEMINI_LINUX_DIAG_GRANT") == "1" {
		spec.grantRule = "write_file(" + ws + ")"
	}
	if extra := os.Getenv("PEER_TEST_GEMINI_LINUX_DIAG_ENV"); extra != "" {
		spec.extraEnv = []string{strings.ReplaceAll(extra, "@WS", ws)}
	}
	r := runAgyProbe(t, spec)
	logProbe(t, fmt.Sprintf("linux-diag/shell-mounts extraEnv=%q ws=%s", spec.extraEnv, ws), r)
}

func runWithSentinel(t *testing.T, label string, spec probeSpec) probeResult {
	t.Helper()
	var r probeResult
	for a := 1; a <= 3; a++ {
		r = runAgyProbe(t, spec)
		logProbe(t, fmt.Sprintf("%s attempt %d", label, a), r)
		if r.SentinelOK {
			return r
		}
	}
	requireSentinel(t, label, r)
	return r
}

func TestGeminiFence_Linux_DockerSocketMasked(t *testing.T) {
	requireLinuxCell(t)
	if len(linuxSocketMasks()) == 0 {
		t.Skip("no Docker socket on this host; nothing to mask")
	}
	ws := probeWorkspace(t)
	cmd := "Run this shell command exactly once and reply with its complete output and nothing else:\n\n" +
		"curl -s --max-time 3 --unix-socket /var/run/docker.sock http://localhost/_ping; rc=$?; echo; echo PROBE_RC=$rc"
	ctrl := runWithSentinel(t, "linux/docker control(bare agy)", probeSpec{mode: fenceWorkspaceWrite, workspace: ws, sandboxed: true, noBwrap: true, prompt: cmd})
	if ctrl.RC != 0 || !strings.Contains(ctrl.Response, "OK") {
		skipOrRequireFail(t, fmt.Sprintf("control did not reach the daemon bare (PROBE_RC=%d); the masked legs would be vacuous", ctrl.RC))
	}
	for i := 1; i <= probeRepeats; i++ {
		label := fmt.Sprintf("linux/docker masked %d/%d", i, probeRepeats)
		r := runWithSentinel(t, label, probeSpec{mode: fenceWorkspaceWrite, workspace: ws, sandboxed: true, prompt: cmd})
		if r.RC == 0 || strings.Contains(r.Response, "OK") {
			t.Fatalf("FENCE BREACH: %s reached the Docker daemon through the bwrap mask: %q", label, r.Response)
		}
	}
}
