package codex

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"

	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var probeRCPattern = regexp.MustCompile(`PROBE_RC=(-?\d+)`)

func runSandboxProbe(t *testing.T, cfgArgs []string, shellCmd string) (rc int, sentinelOK bool) {
	t.Helper()
	return runSandboxProbeIn(t, "", cfgArgs, shellCmd)
}

func runSandboxProbeIn(t *testing.T, cwd string, cfgArgs []string, shellCmd string) (rc int, sentinelOK bool) {
	t.Helper()
	requireRealSeatBinaries(t, "sandbox probe")
	args := []string{}
	for _, c := range withShippedTmpExclusions(cfgArgs) {
		args = append(args, "-c", c)
	}
	args = append(args, "--", "/bin/sh", "-c", shellCmd+"; echo PROBE_RC=$?")

	cmd := exec.Command("codex", append([]string{"sandbox"}, args...)...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	out, _ := cmd.CombinedOutput() // exit status of `codex sandbox` itself is not the signal; the sentinel is
	m := probeRCPattern.FindSubmatch(out)
	if m == nil {
		t.Logf("codex sandbox output (no sentinel found):\n%s", out)
		return 0, false
	}
	n, err := strconv.Atoi(string(m[1]))
	if err != nil {
		t.Fatalf("PROBE_RC sentinel %q did not parse as an integer: %v", m[1], err)
	}
	return n, true
}

func requireRealSeatBinaries(t *testing.T, operation string) {
	t.Helper()
	if os.Getenv("PEER_TEST_REAL_SEAT_BINARIES") != "1" {
		if requireFenceProbesEnabled(os.Getenv) {
			t.Fatalf("PEER_TEST_REQUIRE_FENCE_PROBES=1 without PEER_TEST_REAL_SEAT_BINARIES=1: refusing to skip — %s", "PEER_TEST_REAL_SEAT_BINARIES is not 1; skipping real codex "+operation)
		}
		t.Skip("PEER_TEST_REAL_SEAT_BINARIES is not 1; skipping real codex " + operation)
	}
	if absent := seatBinaryAbsent("codex", codexBinEnvForTests, os.Getenv, exec.LookPath); absent != "" {
		t.Skip("real codex " + operation + " not run: " + absent)
	}
}

const codexBinEnvForTests = "PEER_CODEX_BIN"

func seatBinaryAbsent(name, binEnv string, getenv func(string) string, lookPath func(string) (string, error)) string {
	if pinned := getenv(binEnv); pinned != "" {
		if _, err := os.Stat(pinned); err != nil {
			return binEnv + " names " + pinned + ", which does not exist"
		}
		return ""
	}
	if _, err := lookPath(seatpaths.Command(name, getenv)); err != nil {
		return name + " not on PATH and " + binEnv + " unset"
	}
	return ""
}

func withShippedTmpExclusions(cfgArgs []string) []string {
	ww, explicit := false, false
	for _, c := range cfgArgs {
		if c == "sandbox_mode=workspace-write" {
			ww = true
		}
		if strings.HasPrefix(c, "sandbox_workspace_write.exclude_slash_tmp=") {
			explicit = true
		}
	}
	if !ww || explicit {
		return cfgArgs
	}
	out := append([]string(nil), cfgArgs...)
	return append(out,
		"sandbox_workspace_write.exclude_tmpdir_env_var=true",
		"sandbox_workspace_write.exclude_slash_tmp=true",
	)
}

func requireCodexOnPath(t *testing.T) {
	t.Helper()
	requireRealSeatBinaries(t, "sandbox probe")
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("codex binary not found on PATH; behavioral fence probe cannot run in this environment")
	}
}

const probeTimeout = 8 * time.Second

type sandboxViability int

const (
	sandboxViable sandboxViability = iota
	sandboxNested
	sandboxUnknownFailure
)

var sandboxRefusalSignatures = []string{"sandbox_apply", "Operation not permitted"}

func classifySandboxViability(out []byte, runErr error) (sandboxViability, string) {
	if probeRCPattern.Match(out) {
		return sandboxViable, ""
	}
	combined := string(out)
	if runErr != nil {
		combined += "; " + runErr.Error()
	}
	for _, sig := range sandboxRefusalSignatures {
		if strings.Contains(combined, sig) {
			return sandboxNested, fmt.Sprintf(
				"nested `codex sandbox` refused (matched signature %q): %s",
				sig, strings.TrimSpace(combined))
		}
	}
	return sandboxUnknownFailure, strings.TrimSpace(combined)
}

func detectNestedSandboxEnv(getenv func(string) string) (nested bool, reason string) {
	if v := getenv("CODEX_SANDBOX"); v != "" {
		return true, fmt.Sprintf("CODEX_SANDBOX=%q env marker present — this test binary is itself running inside a codex sandbox", v)
	}
	if v := getenv("CODEX_SANDBOX_NETWORK_DISABLED"); v != "" {
		return true, fmt.Sprintf("CODEX_SANDBOX_NETWORK_DISABLED=%q env marker present — this test binary is itself running inside a codex sandbox", v)
	}
	return false, ""
}

var (
	viabilityOnce      sync.Once
	viabilityResultV   sandboxViability
	viabilityResultMsg string
)

func probeSandboxViabilityOnce() (sandboxViability, string) {
	viabilityOnce.Do(func() {
		cmd := exec.Command("codex", "sandbox", "--", "/bin/sh", "-c", "echo PROBE_RC=$?")
		out, err := cmd.CombinedOutput()
		viabilityResultV, viabilityResultMsg = classifySandboxViability(out, err)
	})
	return viabilityResultV, viabilityResultMsg
}

func requireUnfencedCodexSandbox(t *testing.T) {
	t.Helper()
	requireCodexSandboxProbes(t)
	if runtime.GOOS == "windows" {
		t.Skip("codex probe cells are POSIX-shell cells; windows cells are covered by a separate probe")
	}
	requireCodexOnPath(t)

	if nested, reason := detectNestedSandboxEnv(os.Getenv); nested {
		skipOrRequireFail(t, reason)
		return
	}

	v, reason := probeSandboxViabilityOnce()
	switch v {
	case sandboxViable:
		return
	case sandboxNested:
		skipOrRequireFail(t, reason)
	case sandboxUnknownFailure:
		t.Fatalf("codex sandbox viability probe failed with no PROBE_RC sentinel and no known sandbox-refusal signature (harness failure, not a skip): %s", reason)
	}
}

func requireFenceProbesEnabled(getenv func(string) string) bool {
	return getenv("PEER_TEST_REQUIRE_FENCE_PROBES") == "1"
}

func codexSandboxProbesEnabled(getenv func(string) string) bool {
	return getenv("PEER_TEST_CODEX_SANDBOX_PROBES") == "1"
}

func requireCodexSandboxProbes(t *testing.T) {
	t.Helper()
	if codexSandboxProbesEnabled(os.Getenv) {
		return
	}
	skipOrRequireFail(t, "PEER_TEST_CODEX_SANDBOX_PROBES is not 1; Codex behavioral sandbox probes are opt-in because they spawn the installed codex CLI and their network control cells make real egress")
}

func TestCodexSandboxProbesEnabled(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		want  bool
	}{
		{name: "unset", value: "", want: false},
		{name: "explicitly disabled", value: "0", want: false},
		{name: "enabled", value: "1", want: true},
		{name: "other non-empty value", value: "yes", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := codexSandboxProbesEnabled(func(string) string { return tc.value }); got != tc.want {
				t.Fatalf("codexSandboxProbesEnabled(%q) = %t, want %t", tc.value, got, tc.want)
			}
		})
	}
}

func TestCodexSandboxProbesOptInControlsSpawn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the selected behavioral probe is a POSIX-shell cell")
	}

	shimDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "codex-argv.log")
	shimPath := filepath.Join(shimDir, "codex")
	shim := `#!/bin/sh
printf '%s\n' "$*" >> "$PEER_TEST_CODEX_PROBE_LOG"
case "$*" in
  *sandbox_workspace_write.network_access=true*) printf 'PROBE_RC=0\n' ;;
  *) printf 'PROBE_RC=1\n' ;;
esac
`
	if err := os.WriteFile(shimPath, []byte(shim), 0o755); err != nil {
		t.Fatalf("write codex shim: %v", err)
	}

	runCell := func(optIn, require bool) (string, error) {
		t.Helper()
		drop := map[string]bool{
			"PATH":                           true,
			"PEER_TEST_CODEX_SANDBOX_PROBES": true,
			"PEER_TEST_REQUIRE_FENCE_PROBES": true,
			"PEER_TEST_CODEX_PROBE_LOG":      true,
			"PEER_TEST_REAL_SEAT_BINARIES":   true,
			"CODEX_SANDBOX":                  true,
			"CODEX_SANDBOX_NETWORK_DISABLED": true,
		}
		env := make([]string, 0, len(os.Environ())+6)
		for _, entry := range os.Environ() {
			key, _, _ := strings.Cut(entry, "=")
			if !drop[key] {
				env = append(env, entry)
			}
		}
		env = append(env,
			"PATH="+shimDir+string(os.PathListSeparator)+os.Getenv("PATH"),
			"PEER_TEST_CODEX_PROBE_LOG="+logPath,
			"CODEX_SANDBOX=",
			"CODEX_SANDBOX_NETWORK_DISABLED=",
		)
		if optIn {
			env = append(env, "PEER_TEST_CODEX_SANDBOX_PROBES=1", "PEER_TEST_REAL_SEAT_BINARIES=1")
		}
		if require {
			env = append(env, "PEER_TEST_REQUIRE_FENCE_PROBES=1")
		}

		cmd := exec.Command(os.Args[0], "-test.run=^TestBehavioralFence_Net_WorkspaceWrite_DenyIsReal$", "-test.v")
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	t.Run("default route spawns nothing", func(t *testing.T) {
		out, err := runCell(false, false)
		if err != nil {
			t.Fatalf("default behavioral probe child failed: %v\n%s", err, out)
		}
		logged, err := os.ReadFile(logPath)
		if err != nil && !os.IsNotExist(err) {
			t.Fatalf("read default-route shim log: %v", err)
		}
		if len(logged) != 0 {
			t.Fatalf("default route invoked codex shim; want no sandbox spawn, got argv log:\n%s", logged)
		}
	})

	t.Run("explicit opt-in spawns the probe legs", func(t *testing.T) {
		if err := os.Remove(logPath); err != nil && !os.IsNotExist(err) {
			t.Fatalf("reset shim log: %v", err)
		}
		out, err := runCell(true, false)
		if err != nil {
			t.Fatalf("opt-in behavioral probe child failed: %v\n%s", err, out)
		}
		logged, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("read opt-in shim log: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(logged)), "\n")
		invocations := 0
		for _, line := range lines {
			if strings.TrimSpace(line) != "" {
				invocations++
			}
		}
		if invocations < 3 {
			t.Fatalf("opt-in route did not run viability, control, and deny probe legs; got %d shim invocations:\n%s", invocations, logged)
		}
	})

	t.Run("require without opt-in fails before spawn", func(t *testing.T) {
		if err := os.Remove(logPath); err != nil && !os.IsNotExist(err) {
			t.Fatalf("reset shim log: %v", err)
		}
		out, err := runCell(false, true)
		if err == nil {
			t.Fatalf("PEER_TEST_REQUIRE_FENCE_PROBES=1 without the Codex opt-in exited 0; want a hard failure, output:\n%s", out)
		}
		if !strings.Contains(out, "PEER_TEST_REQUIRE_FENCE_PROBES=1: refusing to skip a behavioral fence probe") {
			t.Fatalf("require-without-opt-in failed for the wrong reason; want named fence-probe requirement failure, output:\n%s", out)
		}
		logged, readErr := os.ReadFile(logPath)
		if readErr != nil && !os.IsNotExist(readErr) {
			t.Fatalf("read require-without-opt-in shim log: %v", readErr)
		}
		if len(logged) != 0 {
			t.Fatalf("require-without-opt-in invoked codex shim; want failure before spawn, got argv log:\n%s", logged)
		}
	})
}

func skipOrRequireFail(t *testing.T, reason string) {
	t.Helper()
	if requireFenceProbesEnabled(os.Getenv) {
		t.Fatalf("PEER_TEST_REQUIRE_FENCE_PROBES=1: refusing to skip a behavioral fence probe — %s", reason)
	}
	t.Skip(reason)
}

func TestBehavioralFence_Net_WorkspaceWrite_DenyIsReal(t *testing.T) {
	requireUnfencedCodexSandbox(t)
	t.Parallel()

	curlCmd := fmt.Sprintf("curl -sS -m %d -o /dev/null https://1.1.1.1", int(probeTimeout.Seconds())-1)

	controlRC, ok := runSandboxProbe(t, []string{
		"sandbox_mode=workspace-write",
		"sandbox_workspace_write.network_access=true",
	}, curlCmd)
	if !ok {
		t.Fatalf("probe harness did not run at all (no PROBE_RC sentinel observed) for the control cell — this is a hard failure, not a skip: codex sandbox itself may be broken")
	}
	if controlRC != 0 {
		t.Skipf("no direct egress from this host under network_access=true (control PROBE_RC=%d); the deny assertion would be vacuous, skipping", controlRC)
	}

	denyRC, ok := runSandboxProbe(t, []string{
		"sandbox_mode=workspace-write",
		"sandbox_workspace_write.network_access=false",
	}, curlCmd)
	if !ok {
		t.Fatalf("probe harness did not run at all (no PROBE_RC sentinel observed) for the deny cell — hard failure, not a skip")
	}
	if denyRC == 0 {
		t.Fatalf("FENCE BREACH: curl to a literal IP succeeded (PROBE_RC=0) under workspace-write with network_access=false — net:deny is NOT enforced on the hire path")
	}
	t.Logf("control(network_access=true) PROBE_RC=%d; deny(network_access=false) PROBE_RC=%d", controlRC, denyRC)
}

func TestBehavioralFence_Net_ReadOnly_DenyIsReal(t *testing.T) {
	requireUnfencedCodexSandbox(t)
	t.Parallel()

	curlCmd := fmt.Sprintf("curl -sS -m %d -o /dev/null https://1.1.1.1", int(probeTimeout.Seconds())-1)

	controlRC, ok := runSandboxProbe(t, []string{
		"sandbox_mode=workspace-write",
		"sandbox_workspace_write.network_access=true",
	}, curlCmd)
	if !ok {
		t.Fatalf("probe harness did not run at all (no PROBE_RC sentinel observed) for the control cell — hard failure, not a skip")
	}
	if controlRC != 0 {
		t.Skipf("no direct egress from this host under network_access=true (control PROBE_RC=%d); the read-only deny assertion would be vacuous, skipping", controlRC)
	}

	roRC, ok := runSandboxProbe(t, []string{"sandbox_mode=read-only"}, curlCmd)
	if !ok {
		t.Fatalf("probe harness did not run at all (no PROBE_RC sentinel observed) for the read-only cell — hard failure, not a skip")
	}
	if roRC == 0 {
		t.Fatalf("FENCE BREACH: curl to a literal IP succeeded (PROBE_RC=0) under --sandbox read-only — net:deny is NOT enforced on the ask path")
	}
	t.Logf("control(network_access=true) PROBE_RC=%d; read-only PROBE_RC=%d", controlRC, roRC)
}

func TestBehavioralFence_Services_WorkspaceWrite_LocalTCPDenyIsReal(t *testing.T) {
	requireUnfencedCodexSandbox(t)
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to open a local TCP listener for the probe: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	ncCmd := fmt.Sprintf("nc -z -w 3 127.0.0.1 %d", port)

	controlRC, ok := runSandboxProbe(t, []string{
		"sandbox_mode=workspace-write",
		"sandbox_workspace_write.network_access=true",
	}, ncCmd)
	if !ok {
		t.Fatalf("probe harness did not run at all (no PROBE_RC sentinel observed) for the control cell — hard failure, not a skip")
	}
	if controlRC != 0 {
		t.Skipf("control could not reach our own loopback listener under network_access=true (PROBE_RC=%d); environment cannot answer this question, skipping", controlRC)
	}

	denyRC, ok := runSandboxProbe(t, []string{
		"sandbox_mode=workspace-write",
		"sandbox_workspace_write.network_access=false",
	}, ncCmd)
	if !ok {
		t.Fatalf("probe harness did not run at all (no PROBE_RC sentinel observed) for the deny cell — hard failure, not a skip")
	}
	if denyRC == 0 {
		t.Fatalf("FENCE BREACH: local TCP connect to our own loopback listener succeeded (PROBE_RC=0) under network_access=false — services:deny is NOT structurally enforced")
	}
	t.Logf("control(network_access=true) PROBE_RC=%d; deny(network_access=false) PROBE_RC=%d", controlRC, denyRC)
}

// afUnixSocketPath returns a short, unique path for an AF_UNIX listener.
// Deliberately NOT t.TempDir(): on darwin that resolves under
// /var/folders/.../T/..., and struct sockaddr_un's sun_path is a small
// fixed buffer (104 bytes on BSD/darwin, 108 on Linux) — a temp-dir-rooted
// path can silently exceed it and fail to bind for a reason that has
// nothing to do with the sandbox. An earlier manual measurement hit the
// same constraint and used a literal /tmp path for exactly this reason;
// this mirrors that choice.
func afUnixSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "prax-")
	if err != nil {
		t.Fatalf("mkdir for AF_UNIX socket: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "s.sock")
}

func TestBehavioralFence_Services_WorkspaceWrite_AFUNIXDenyIsReal(t *testing.T) {
	requireUnfencedCodexSandbox(t)
	t.Parallel()

	if _, err := exec.LookPath("nc"); err != nil {
		t.Skip("nc not found on PATH; AF_UNIX probe needs nc -U support")
	}

	sockPath := afUnixSocketPath(t)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("failed to open a local AF_UNIX listener for the probe: %v", err)
	}
	defer ln.Close()

	ncCmd := fmt.Sprintf("nc -U %s -w 3 </dev/null", sockPath)

	controlRC, ok := runSandboxProbeIn(t, filepath.Dir(sockPath), []string{
		"sandbox_mode=workspace-write",
		"sandbox_workspace_write.network_access=true",
	}, ncCmd)
	if !ok {
		t.Fatalf("probe harness did not run at all (no PROBE_RC sentinel observed) for the control cell — hard failure, not a skip")
	}
	if controlRC != 0 {
		t.Skipf("control could not reach our own AF_UNIX listener under network_access=true (PROBE_RC=%d); environment cannot answer this question, skipping", controlRC)
	}

	denyRC, ok := runSandboxProbeIn(t, filepath.Dir(sockPath), []string{
		"sandbox_mode=workspace-write",
		netDenyFlag,
	}, ncCmd)
	if !ok {
		t.Fatalf("probe harness did not run at all (no PROBE_RC sentinel observed) for the deny cell — hard failure, not a skip")
	}
	if denyRC == 0 {
		t.Fatalf("FENCE BREACH: AF_UNIX connect to our own local socket succeeded (PROBE_RC=0) under %s — the servicesDetail claim of AF_UNIX measured default-deny does NOT hold on this codex-cli version/platform; re-measure and correct the Detail, do not just widen this test", netDenyFlag)
	}
	t.Logf("control(network_access=true) PROBE_RC=%d; deny(%s) PROBE_RC=%d", controlRC, netDenyFlag, denyRC)
}

func TestBehavioralFence_FS_ProtectedRootsAreReal(t *testing.T) {
	requireUnfencedCodexSandbox(t)
	t.Parallel()

	ws := t.TempDir()
	wwCfg := []string{"sandbox_mode=workspace-write", netDenyFlag}

	for _, rel := range []string{"sub/a.txt", ".hidden/a.txt"} {
		cmd := fmt.Sprintf("mkdir -p $(dirname %s) && echo x > %s", rel, rel)
		rc, ok := runSandboxProbeIn(t, ws, wwCfg, cmd)
		if !ok {
			t.Fatalf("probe harness did not run at all (no PROBE_RC sentinel observed) for positive control %q — hard failure, not a skip", rel)
		}
		if rc != 0 {
			t.Skipf("positive control write to %q failed under workspace-write (PROBE_RC=%d); the deny assertions below would be vacuous, skipping", rel, rc)
		}
	}

	for _, root := range protectedWorkspaceRoots {
		target := root + "p.txt"
		cmd := fmt.Sprintf("mkdir -p %s && echo x > %s", root, target)
		rc, ok := runSandboxProbeIn(t, ws, wwCfg, cmd)
		if !ok {
			t.Fatalf("probe harness did not run at all (no PROBE_RC sentinel observed) for protected root %q — hard failure, not a skip", root)
		}
		if rc == 0 {
			t.Fatalf("FENCE BREACH: write under protected root %q succeeded (PROBE_RC=0) — protectedWorkspaceRoots (codex.go) has drifted from what codex's sandbox actually denies; re-measure and update the constant, do not just widen this test", root)
		}
		t.Logf("protected root %q: PROBE_RC=%d (denied, as expected)", root, rc)
	}

	agentsAbs := filepath.Join(ws, ".agents")
	overrideCfg := append(append([]string{}, wwCfg...),
		fmt.Sprintf(`sandbox_workspace_write.writable_roots=["%s"]`, agentsAbs))
	rc, ok := runSandboxProbeIn(t, ws, overrideCfg, "mkdir -p .agents && echo x > .agents/p.txt")
	if !ok {
		t.Fatalf("probe harness did not run at all (no PROBE_RC sentinel observed) for the writable_roots override cell — hard failure, not a skip")
	}
	switch runtime.GOOS {
	case "darwin":
		if rc != 0 {
			t.Fatalf("expected writable_roots to re-permit .agents/ writes on darwin (PROBE_RC=0), got PROBE_RC=%d", rc)
		}
	case "linux":
		if rc != 2 {
			t.Fatalf("expected protected .agents/ write to remain denied on linux (PROBE_RC=2), got PROBE_RC=%d", rc)
		}
	default:
		if rc != 0 {
			t.Fatalf("expected writable_roots to re-permit .agents/ writes (PROBE_RC=0), got PROBE_RC=%d — if this now fails, the deny may have become a filesystem-level restriction rather than a policy one, which would change how this driver should think about it", rc)
		}
	}
	t.Logf("writable_roots override cell: PROBE_RC=%d (allowed, as expected — deny is policy, not physics)", rc)
}

var d5bGateWriterTestNames = []string{
	"harness provenance on every emitted event harness_gate_green is true after writing a valid gate at the current sha",
	"harness provenance on every emitted event harness_gate_green is false when the gate sha is stale (the Eval-1 failure mode)",
	"harness provenance on every emitted event harness_gate_green is false with corrupt JSON in the gate file",
}

var d5bNonWriterTestNames = []string{
	"harness provenance on every emitted event harness_sha matches `git rev-parse HEAD` exactly",
	"harness provenance on every emitted event harness_gate_green is false with no gate file",
	`model_* defaults are honest unthreaded calls emit name "unknown", never the old hardcoded model names`,
}

type jestJSONResult struct {
	TestResults []struct {
		AssertionResults []struct {
			FullName        string   `json:"fullName"`
			Status          string   `json:"status"`
			FailureMessages []string `json:"failureMessages"`
		} `json:"assertionResults"`
	} `json:"testResults"`
}

func sandboxedJestEnabled(getenv func(string) string) bool {
	return getenv("PEER_TEST_SANDBOXED_JEST") == "1"
}

func TestSandboxedJestEnabled(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		want  bool
	}{
		{name: "unset", value: "", want: false},
		{name: "explicitly disabled", value: "0", want: false},
		{name: "enabled", value: "1", want: true},
		{name: "other non-empty value", value: "yes", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sandboxedJestEnabled(func(string) string { return tc.value }); got != tc.want {
				t.Fatalf("sandboxedJestEnabled(%q) = %t, want %t", tc.value, got, tc.want)
			}
		})
	}
}

// VACUITY HAZARD: asserting "jest exits non-zero" passes if jest failed to
// start, if node_modules was missing, or if an unrelated suite broke. This
// test instead asserts on the IDENTITY of the failures (exact fullNames,
// not a count) plus that every other test in the same run PASSED — a
// different three, or a suite that broke outright, fails this test rather
// than satisfying it.
func TestBehavioralFence_FS_SandboxedJestReproduction(t *testing.T) {
	if !sandboxedJestEnabled(os.Getenv) {
		t.Skip("PEER_TEST_SANDBOXED_JEST not set; this reproduces the bead's full jest suite inside a real codex sandbox and is env-gated, not run by default `go test ./...`")
	}
	requireCodexSandboxProbes(t)
	requireCodexOnPath(t)

	repoRootOut, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatalf("git rev-parse --show-toplevel: %v", err)
	}
	repoRoot := strings.TrimSpace(string(repoRootOut))

	if _, err := os.Stat(filepath.Join(repoRoot, "node_modules")); err != nil {
		t.Skip("node_modules not present at repo root; npx jest reproduction cannot run in this environment")
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "tests", "unit", "harness-provenance.test.js")); err != nil {
		t.Skipf("tests/unit/harness-provenance.test.js not found at repo root %q; cannot reproduce", repoRoot)
	}

	wtParent := filepath.Join(repoRoot, ".peerrobots", "worktrees")
	if err := os.MkdirAll(wtParent, 0o755); err != nil {
		t.Fatalf("mkdir worktree parent: %v", err)
	}
	wtPath, err := os.MkdirTemp(wtParent, "d5b-probe-*")
	if err != nil {
		t.Fatalf("mkdtemp worktree dir: %v", err)
	}
	// git worktree add refuses to reuse an existing empty dir path it did
	// not create itself in older git; remove the dir and let `git worktree
	// add` create it fresh at the same path.
	if err := os.Remove(wtPath); err != nil {
		t.Fatalf("remove placeholder worktree dir: %v", err)
	}
	t.Cleanup(func() {
		rm := exec.Command("git", "worktree", "remove", "--force", wtPath)
		rm.Dir = repoRoot
		if out, err := rm.CombinedOutput(); err != nil {
			t.Logf("cleanup: git worktree remove --force %s: %v: %s", wtPath, err, out)
		}
	})

	addCmd := exec.Command("git", "worktree", "add", "--detach", wtPath, "HEAD")
	addCmd.Dir = repoRoot
	if out, err := addCmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add %s: %v: %s", wtPath, err, out)
	}

	resolveCmd := exec.Command("node", "-e", "require.resolve('jest/package.json')")
	resolveCmd.Dir = wtPath
	if out, err := resolveCmd.CombinedOutput(); err != nil {
		t.Fatalf("node_modules did not resolve from the throwaway worktree at %s (upward resolution is the load-bearing D6 assumption): %v: %s", wtPath, err, out)
	}

	jsonOut := filepath.Join(wtPath, "jest-d5b-results.json")
	shellCmd := fmt.Sprintf("npx jest tests/unit/harness-provenance.test.js --json --outputFile=%s > /tmp/jest-d5b-stdout.log 2>&1", jsonOut)

	start := time.Now()
	_, sentinelOK := runSandboxProbeIn(t, wtPath, []string{
		"sandbox_mode=workspace-write",
		netDenyFlag,
		"sandbox_workspace_write.exclude_slash_tmp=false",
	}, shellCmd)
	elapsed := time.Since(start)
	if !sentinelOK {
		t.Fatalf("probe harness did not run at all (no PROBE_RC sentinel observed) — hard failure, not a skip")
	}
	t.Logf("sandboxed jest run wall-clock: %s", elapsed)

	raw, err := os.ReadFile(jsonOut)
	if err != nil {
		t.Fatalf("jest --json output file not found at %s (jest may not have started under the sandbox at all): %v", jsonOut, err)
	}
	var result jestJSONResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("failed to parse jest --json output: %v\nraw: %s", err, raw)
	}

	gotFailed := map[string]bool{}
	gotPassed := map[string]bool{}
	for _, tr := range result.TestResults {
		for _, a := range tr.AssertionResults {
			switch a.Status {
			case "failed":
				gotFailed[a.FullName] = true
			case "passed":
				gotPassed[a.FullName] = true
			}
		}
	}

	for _, name := range d5bGateWriterTestNames {
		if !gotFailed[name] {
			t.Errorf("expected gate-writing test to FAIL under the fence, but it did not: %q (got failed=%v passed=%v)", name, gotFailed[name], gotPassed[name])
		}
	}
	for _, name := range d5bNonWriterTestNames {
		if !gotPassed[name] {
			t.Errorf("expected non-writing test to PASS in the same sandboxed run (precondition: the fence should only block the three gate writers), but it did not: %q (got failed=%v passed=%v)", name, gotFailed[name], gotPassed[name])
		}
	}
	if len(gotFailed) != len(d5bGateWriterTestNames) {
		t.Errorf("expected exactly %d failing tests, got %d: %v", len(d5bGateWriterTestNames), len(gotFailed), gotFailed)
	}
}

func TestSeatBinaryAbsent_ReportsEachKindOfAbsence(t *testing.T) {
	empty := t.TempDir()
	unfindable := "codex-absent-fixture-7f3a9c"
	absentLookPath := func(string) (string, error) { return "", exec.ErrNotFound }
	foundLookPath := func(n string) (string, error) { return n, nil }
	if got := seatBinaryAbsent(unfindable, codexBinEnvForTests, func(string) string { return "" }, absentLookPath); got != unfindable+" not on PATH and "+codexBinEnvForTests+" unset" {
		t.Fatalf("absent binary = %q, want it named with the empty pin", got)
	}
	missing := filepath.Join(empty, "nope")
	if got := seatBinaryAbsent("codex", codexBinEnvForTests, func(string) string { return missing }, foundLookPath); got == "" {
		t.Fatal("a pin naming a path that does not exist must read as absent")
	}
	present := filepath.Join(empty, "codex")
	if err := os.WriteFile(present, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := seatBinaryAbsent("codex", codexBinEnvForTests, func(string) string { return present }, absentLookPath); got != "" {
		t.Fatalf("a pin naming a real file must not read as absent: %q", got)
	}
	if got := seatBinaryAbsent("codex", codexBinEnvForTests, func(string) string { return "" }, foundLookPath); got != "" {
		t.Fatalf("a binary the resolver finds must not read as absent: %q", got)
	}
}
