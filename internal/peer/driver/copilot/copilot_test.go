package copilot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
	"github.com/peerrobots/peerrobots/internal/testutil/realtemp"
)

type fakeRunner struct {
	stdout, stderr []byte
	usageOutput    []byte
	logOutput      []byte
	err            error
	mutatePinned   func(string) error
	args, env      []string
	dir, name      string
	atRun          func()
}

func TestSpawnEnvScrubsWSLInteropAtTheDriverBoundary(t *testing.T) {
	previousInfo, previousScrub := copilotWSLInfo, scrubWSLInteropEnvFn
	copilotWSLInfo = func() wsl.Info { return wsl.Info{Detected: true} }
	called := false
	scrubWSLInteropEnvFn = func(env []string) []string {
		called = true
		return scrubWSLInteropEnv(env)
	}
	t.Cleanup(func() { copilotWSLInfo, scrubWSLInteropEnvFn = previousInfo, previousScrub })
	if got := scrubWSLInteropEnv([]string{"PATH=/bin", "WSL_INTEROP=/run/WSL/socket", "WSL_DISTRO_NAME=Ubuntu", "WSLENV=FOO/u"}); !reflect.DeepEqual(got, []string{"PATH=/bin"}) {
		t.Fatalf("Copilot WSL scrub helper = %q, want only non-interop entries", got)
	}
	r := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
	d := testDriver(t, r)
	d.cfg.Environ = func() []string {
		return []string{"PATH=/usr/bin:/bin", "HOME=/ambient", "USER=octo", "TMPDIR=/tmp", "TERM=xterm", "WSL_INTEROP=/run/WSL/socket", "WSL_DISTRO_NAME=Ubuntu", "WSLENV=FOO/u"}
	}
	if _, err := d.Invoke(context.Background(), engagement(), "reply"); err != nil {
		t.Fatal(err)
	}
	if !called || strings.Contains(strings.Join(r.env, "\n"), "WSL_") {
		t.Fatalf("Copilot Invoke missed its WSL scrub boundary: called=%t env=%q", called, r.env)
	}
}

type signInPreflightRunner struct {
	budget time.Duration
	calls  [][]string
	envs   [][]string
	help   []byte
	state  []byte
	atRun  func()
}

func (r *signInPreflightRunner) Run(ctx context.Context, _ string, args []string, _ string, env []string, _ *bytes.Buffer, _ *provstream.Tap, _ func(int)) ([]byte, error) {
	if deadline, ok := ctx.Deadline(); ok {
		r.budget = time.Until(deadline)
	}
	r.calls = append(r.calls, append([]string(nil), args...))
	r.envs = append(r.envs, append([]string(nil), env...))
	if r.atRun != nil {
		r.atRun()
	}
	switch strings.Join(args, " ") {
	case "--help --no-auto-update":
		return r.help, nil
	case "status --no-auto-update":
		return r.state, nil
	default:
		return nil, fmt.Errorf("unexpected provider command %q", args)
	}
}

func (r *fakeRunner) Run(_ context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, tap *provstream.Tap, _ func(int)) ([]byte, error) {
	r.name, r.args, r.dir, r.env = name, append([]string(nil), args...), dir, append([]string(nil), env...)
	if r.atRun != nil {
		r.atRun()
	}
	if r.mutatePinned != nil {
		if err := r.mutatePinned(name); err != nil {
			return nil, err
		}
	}
	if stderrW != nil {
		_, _ = stderrW.Write(r.stderr)
	}
	if r.usageOutput != nil {
		for i, arg := range args {
			if arg == "--usage-output-file" && i+1 < len(args) {
				if err := os.WriteFile(args[i+1], r.usageOutput, 0o600); err != nil {
					return nil, err
				}
			}
		}
	}
	if r.logOutput != nil {
		for i, arg := range args {
			if arg == "--log-dir" && i+1 < len(args) {
				if err := os.MkdirAll(args[i+1], 0o700); err != nil {
					return nil, err
				}
				if err := os.WriteFile(filepath.Join(args[i+1], "process-fake.log"), r.logOutput, 0o600); err != nil {
					return nil, err
				}
			}
		}
	}
	if tap != nil {
		for _, line := range bytes.Split(r.stdout, []byte("\n")) {
			if len(line) > 0 {
				tap.Line(line)
			}
		}
	}
	return r.stdout, r.err
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func testHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".copilot"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := "// Copilot preserves comments in its real config\n{\"loggedInUsers\":[{\"host\":\"github.com\",\"login\":\"octo\",\"kind\":\"github\"}],\"lastLoggedInUser\":{\"host\":\"github.com\",\"login\":\"octo\"},\"authTokens\":{\"github.com:octo:github\":{\"token\":\"fixture\"}},\"trustedFolders\":[\"/must-not-copy\"]}\n"
	if err := os.WriteFile(filepath.Join(home, ".copilot", "config.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

func testBinary(t *testing.T) string {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		return binary
	}
	// Windows cannot delete a hard link to a program that is running.
	body, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	binary = filepath.Join(t.TempDir(), "copilot.exe")
	if err := os.WriteFile(binary, body, 0o700); err != nil {
		t.Fatal(err)
	}
	return binary
}

func testDriver(t *testing.T, runner Runner) *Driver {
	t.Helper()
	binary := testBinary(t)
	return New(Config{
		Runner: runner, BlobRoot: filepath.Join(t.TempDir(), "blobs"), RealHome: testHome(t), SessionRoot: realtemp.Dir(t),
		Binary: binary, Platform: "other", Environ: func() []string {
			return []string{"PATH=/usr/bin:/bin", "HOME=/ambient", "USER=octo", "TMPDIR=/tmp", "GOCACHE=/parent/go-build", "GOTMPDIR=/parent/go-tmp", "TERM=xterm", "LANG=en_US.UTF-8", "LC_ALL=C", "LC_TIME=C", "COPILOT_GITHUB_TOKEN=leak", "GH_TOKEN=leak", "GITHUB_TOKEN=leak", "COPILOT_ALLOW_ALL=true", "COPILOT_PROVIDER_X=leak", "COPILOT_OFFLINE=1", "SSH_AUTH_SOCK=/secret"}
		},
	})
}

func nativeFixtureExecutable(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func nativeFixtureBytes(body string) []byte {
	if runtime.GOOS == "windows" {
		return []byte("MZ" + body)
	}
	return []byte("\x7fELF" + body)
}

func TestInvokeAuthenticationFailureArchivesRedactedVendorLog(t *testing.T) {
	const token = "ya29.a0AfH6SMAExampleCopilotVendorLog"
	runner := &fakeRunner{
		stderr:    []byte("Error: No authentication information found. token=" + token),
		logOutput: []byte(`{"access_token":"` + token + `","event":"authenticated request failed"}`),
		err:       errors.New("exit status 1"),
	}
	d := testDriver(t, runner)
	env, err := d.Invoke(context.Background(), engagement(), "offline sign-in failure")
	if err != nil {
		t.Fatalf("Invoke returned Go error: %v", err)
	}
	if env.Status != envelope.StatusError || env.Error == nil || env.VendorLog == nil {
		t.Fatalf("authentication failure lost its terminal record: %#v", env)
	}
	stored, err := os.ReadFile(env.VendorLog.BlobPath)
	if err != nil {
		t.Fatalf("read redacted log: %v", err)
	}
	if strings.Contains(string(stored), token) || strings.Contains(env.Error.Message, token) {
		t.Fatalf("authentication token survived failure handling: log=%q error=%q", stored, env.Error.Message)
	}
	if !strings.Contains(string(stored), "[REDACTED]") || !strings.Contains(string(stored), "authenticated request failed") {
		t.Fatalf("authentication log was not redacted: log=%q error=%q", stored, env.Error.Message)
	}
	if env.Error.Message != "Copilot is not signed in; run `copilot login`" {
		t.Fatalf("authentication error = %q, want the classified remedy rather than a raw runner diagnostic", env.Error.Message)
	}
	if !containsArg(runner.args, "--log-dir") {
		t.Fatalf("Copilot invocation omitted its scoped vendor-log directory: %q", runner.args)
	}
}

func TestInvokeRecordsSpawnIdentityInsteadOfFenceIdentity(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "copilot-fence")
	second := filepath.Join(root, "copilot-spawn")
	for path, data := range map[string][]byte{
		first:  []byte("\x7fELFcopilot fence binary"),
		second: []byte("\x7fELFcopilot spawn binary"),
	} {
		if err := os.WriteFile(path, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runner := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
	d := testDriver(t, runner)
	d.cfg.Binary = first
	d.cfg.VersionProbe = func() string { return copilotVersionMeasured }
	if _, err := d.Fence(fence.MinimalRequest()); err != nil {
		t.Fatalf("Fence: %v", err)
	}
	fenceIdentity := d.SeatIdentity()
	if fenceIdentity.SHA256 == nil {
		t.Fatalf("Fence did not record its selected executable: %+v", fenceIdentity)
	}
	d.cfg.Binary = second
	if _, err := d.Invoke(context.Background(), engagement(), "reply OK"); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	spawnIdentity := d.SeatIdentity()
	if spawnIdentity.SHA256 == nil || *spawnIdentity.SHA256 == *fenceIdentity.SHA256 {
		t.Fatalf("spawn identity = %+v, want a digest for the post-fence selected binary rather than %+v", spawnIdentity, fenceIdentity)
	}
	if spawnIdentity.Version != nil {
		t.Fatalf("spawn identity paired the fence binary's version with a changed spawn executable: %+v", spawnIdentity)
	}
}

func TestInvokeRefusesSamePathChangedFenceBinaryBeforeRunner(t *testing.T) {
	for _, copied := range []bool{false, true} {
		t.Run(map[bool]string{false: "linked", true: "copied"}[copied], func(t *testing.T) {
			root := t.TempDir()
			seat := filepath.Join(root, nativeFixtureExecutable("copilot-seat"))
			if err := os.WriteFile(seat, nativeFixtureBytes("copilot fence binary"), 0o755); err != nil {
				t.Fatal(err)
			}
			runner := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
			d := testDriver(t, runner)
			if copied {
				oldSymlink := symlinkFn
				symlinkFn = func(string, string) error { return errors.New("symlink privilege unavailable") }
				t.Cleanup(func() { symlinkFn = oldSymlink })
				d.cfg.Platform = "windows"
			}
			d.cfg.Binary = seat
			d.cfg.VersionProbe = func() string { return copilotVersionMeasured }
			if _, err := d.Fence(fence.MinimalRequest()); err != nil {
				t.Fatalf("Fence: %v", err)
			}
			d.spawnEnvFinalizer = func(_ driver.SeatID, env []string) ([]string, error) {
				target := seat
				if home := d.homes[engagement().EngagementID]; home != nil && home.copilotCopiedFrom != "" {
					target = home.copilotPath
				}
				if copied && target == seat {
					return nil, errors.New("test: Windows fallback did not copy the seat binary")
				}
				if err := os.WriteFile(target, nativeFixtureBytes("copilot changed binary"), 0o755); err != nil {
					return nil, err
				}
				return env, nil
			}
			env, err := d.Invoke(context.Background(), engagement(), "reply OK")
			if err != nil {
				t.Fatalf("Invoke returned Go error: %v", err)
			}
			if env.Error == nil || env.Error.Code != "seat_unavailable" || !strings.Contains(env.Error.Message, "changed since Fence") {
				t.Fatalf("changed same-path binary envelope = %#v error=%+v", env, env.Error)
			}
			if runner.name != "" {
				t.Fatal("provider runner started after the Fence-time source hash changed")
			}
		})
	}
}

func TestResumeRefusesAReopenedCopyThatNoLongerMatchesFence(t *testing.T) {
	root := t.TempDir()
	seat := filepath.Join(root, nativeFixtureExecutable("copilot-seat"))
	if err := os.WriteFile(seat, nativeFixtureBytes("copilot fence binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldSymlink := symlinkFn
	symlinkFn = func(string, string) error { return errors.New("symlink privilege unavailable") }
	t.Cleanup(func() { symlinkFn = oldSymlink })
	firstRunner := &fakeRunner{stdout: fixture(t, "resume-turn1-1.0.121.jsonl")}
	first := testDriver(t, firstRunner)
	first.cfg.Platform = "windows"
	first.cfg.Binary = seat
	first.cfg.VersionProbe = func() string { return copilotVersionMeasured }
	if _, err := first.Fence(fence.MinimalRequest()); err != nil {
		t.Fatalf("Fence: %v", err)
	}
	e := engagement()
	env, err := first.Invoke(context.Background(), e, "first")
	if err != nil || env.Continuation.ID == nil {
		t.Fatalf("first Invoke = %+v, %v", env, err)
	}
	copied := first.homes[e.EngagementID].copilotPath
	secondRunner := &fakeRunner{stdout: fixture(t, "resume-turn2-1.0.121.jsonl")}
	cfg := first.cfg
	cfg.Runner = secondRunner
	second := New(cfg)
	if _, err := second.Fence(fence.MinimalRequest()); err != nil {
		t.Fatalf("second Fence: %v", err)
	}
	if err := os.Remove(copied); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copied, nativeFixtureBytes("stale or tampered copy"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: env.Continuation.ID}
	if err := second.PreflightSignIn(context.Background(), e); err == nil || !strings.Contains(err.Error(), "refused the agent's own copy") {
		t.Fatalf("sign-in check ran a copy that no longer matches Fence: %v", err)
	}
	resumed, err := second.Resume(context.Background(), e, "second")
	if err != nil {
		t.Fatalf("Resume returned Go error: %v", err)
	}
	if resumed.Error == nil || resumed.Error.Code != "seat_unavailable" || !strings.Contains(resumed.Error.Message, "changed since Fence") {
		t.Fatalf("reopened changed copy envelope error = %+v", resumed.Error)
	}
	if secondRunner.name != "" {
		t.Fatal("provider runner started from a reopened copy that no longer matches Fence")
	}
}

func TestInvokeDowngradesFenceAfterPinnedCopyChanges(t *testing.T) {
	for _, tc := range []struct {
		name        string
		usageOutput []byte
	}{
		{name: "normal completion"},
		{name: "usage capture failure", usageOutput: []byte("not JSON")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			seat := filepath.Join(root, nativeFixtureExecutable("copilot-seat"))
			if err := os.WriteFile(seat, nativeFixtureBytes("copilot fence binary"), 0o755); err != nil {
				t.Fatal(err)
			}
			runner := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl"), usageOutput: tc.usageOutput, mutatePinned: replacePinnedSeatCopy}
			d := testDriver(t, runner)
			d.cfg.Binary = seat
			d.cfg.VersionProbe = func() string { return copilotVersionMeasured }
			grant, err := d.Fence(fence.MinimalRequest())
			if err != nil {
				t.Fatalf("Fence: %v", err)
			}
			env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "post-run", Turn: 1, Fence: grant}, "reply OK")
			if err != nil {
				t.Fatalf("Invoke returned Go error: %v", err)
			}
			assertBinaryIdentityDowngrade(t, env)
		})
	}
}

func replacePinnedSeatCopy(path string) error {
	if err := agyfreeze.Unfreeze(path); err != nil {
		return err
	}
	return os.WriteFile(path, nativeFixtureBytes("changed pinned seat"), 0o755)
}

func assertBinaryIdentityDowngrade(t *testing.T, env *envelope.Envelope) {
	t.Helper()
	if env.FenceDowngrade == nil || env.FenceDowngrade.Reason != envelope.FenceDowngradeReasonBinaryIdentityChanged {
		t.Fatalf("FenceDowngrade = %#v, want binary identity change", env.FenceDowngrade)
	}
	for _, slat := range fence.AllSlats {
		if got := env.Fence[slat].Enforcement; got != fence.Honor {
			t.Fatalf("Fence[%s].Enforcement = %q, want honor after post-run hash mismatch", slat, got)
		}
	}
}

func TestInvokeNodeScriptHashesPackageEntryAndRecordsLinkedNode(t *testing.T) {
	root := t.TempDir()
	packageEntry := filepath.Join(root, "copilot")
	packageData := []byte("#!/usr/bin/env node\nconsole.log('copilot package entry')\n")
	if err := os.WriteFile(packageEntry, packageData, 0o755); err != nil {
		t.Fatal(err)
	}
	nodeDir := filepath.Join(root, "node-bin")
	if err := os.Mkdir(nodeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	nodePath := filepath.Join(nodeDir, nativeFixtureExecutable("node"))
	nodeData := nativeFixtureBytes("fake linked node executable")
	if err := os.WriteFile(nodePath, nodeData, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", nodeDir)
	runner := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
	d := testDriver(t, runner)
	d.cfg.Binary = packageEntry
	d.cfg.VersionProbe = func() string { return copilotVersionMeasured }
	if _, err := d.Fence(fence.MinimalRequest()); err != nil {
		t.Fatalf("Fence: %v", err)
	}
	env, err := d.Invoke(context.Background(), engagement(), "reply OK")
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	wantPackageSum := sha256.Sum256(packageData)
	wantPackage := hex.EncodeToString(wantPackageSum[:])
	identity := d.SeatIdentity()
	if identity.SHA256 == nil || *identity.SHA256 != wantPackage || identity.Version == nil || *identity.Version != copilotVersionMeasured {
		t.Fatalf("node-script Copilot identity = %+v, want package sha %q and version %q", identity, wantPackage, copilotVersionMeasured)
	}
	wantNodeSum := sha256.Sum256(nodeData)
	wantNode := hex.EncodeToString(wantNodeSum[:])
	foundNodeDigest := false
	for _, warning := range env.Warnings {
		if warning.Code == warningCodeCopilotNodeSHA256 && strings.Contains(warning.Message, wantNode) {
			foundNodeDigest = true
		}
	}
	if !foundNodeDigest {
		t.Fatalf("node-script Copilot result omitted its linked node digest: %#v", env.Warnings)
	}
}

func TestInvokeCapsAndClearsThePerTurnCopilotLog(t *testing.T) {
	runner := &fakeRunner{
		stderr:    []byte("stderr before log"),
		logOutput: append(bytes.Repeat([]byte("x"), driver.MaxVendorLogBytes+1), []byte(" token=github_pat_0123456789abcdefghijklmnopqrstuvwxyz")...),
		err:       errors.New("exit status 1"),
	}
	d := testDriver(t, runner)
	env, err := d.Invoke(context.Background(), engagement(), "offline failure")
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if env.VendorLog == nil {
		t.Fatalf("failed turn omitted its capped log: %+v", env)
	}
	stored, err := os.ReadFile(env.VendorLog.BlobPath)
	if err != nil {
		t.Fatalf("read capped log: %v", err)
	}
	if len(stored) > driver.MaxVendorLogBytes+256 || !strings.Contains(string(stored), "vendor log truncated") {
		t.Fatalf("capped Copilot log bytes=%d tail=%q", len(stored), stored[max(0, len(stored)-96):])
	}
	logDir := valueAfter(runner.args, "--log-dir")
	if logDir == "" {
		t.Fatal("fake runner was not given a log directory")
	}
	if err := os.WriteFile(filepath.Join(logDir, "stale.log"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Invoke(context.Background(), engagement(), "retry same turn"); err != nil {
		t.Fatalf("retry Invoke: %v", err)
	}
	if _, err := os.Stat(filepath.Join(logDir, "stale.log")); !os.IsNotExist(err) {
		t.Fatalf("retry retained a prior same-turn log: %v", err)
	}
}

func valueAfter(args []string, flag string) string {
	for i, arg := range args {
		if arg == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func TestPrepareHome_DefaultSessionRootEnsuresGitIgnore(t *testing.T) {
	stateRoot := filepath.Join(t.TempDir(), ".peerrobots")
	t.Setenv("PEERROBOTS_DIR", stateRoot)
	binary := testBinary(t)
	d := New(Config{Runner: &fakeRunner{}, RealHome: testHome(t), Binary: binary, Platform: "other"})
	home, err := d.prepareHome("eng-state-root")
	if err != nil {
		t.Fatal(err)
	}
	defer home.Close()

	content, err := os.ReadFile(filepath.Join(stateRoot, ".gitignore"))
	if err != nil || string(content) != "*\n" {
		t.Fatalf("state-root ignore = %q, err=%v", content, err)
	}
}

func TestPreflightSignIn_UsesScopedEnvironmentAndFallsBackWithoutStatusVerb(t *testing.T) {
	t.Run("advertised status runs before the provider leg", func(t *testing.T) {
		runner := &signInPreflightRunner{help: []byte("Commands:\n  status  Show signed-in account\n\n"), state: []byte("Signed in as octo\n")}
		d := testDriver(t, runner)
		if err := d.PreflightSignIn(context.Background(), engagement()); err != nil {
			t.Fatalf("PreflightSignIn: %v", err)
		}
		if got := len(runner.calls); got != 2 || strings.Join(runner.calls[0], " ") != "--help --no-auto-update" || strings.Join(runner.calls[1], " ") != "status --no-auto-update" {
			t.Fatalf("zero-quota commands = %v, want no-update help then status", runner.calls)
		}
		joined := strings.Join(runner.envs[0], "\n")
		if !strings.Contains(joined, "COPILOT_HOME=") || strings.Contains(joined, "COPILOT_GITHUB_TOKEN=") || strings.Contains(joined, "GH_TOKEN=") {
			t.Fatalf("preflight did not use the leg's scoped environment: %v", runner.envs[0])
		}
	})
	t.Run("current help surface has no status verb", func(t *testing.T) {
		runner := &signInPreflightRunner{help: []byte("Commands:\n  login  Authenticate\n\n")}
		var stderr strings.Builder
		d := testDriver(t, runner)
		d.cfg.Stderr = &stderr
		if err := d.PreflightSignIn(context.Background(), engagement()); err != nil {
			t.Fatalf("PreflightSignIn fallback = %v", err)
		}
		if got := len(runner.calls); got != 1 || strings.Join(runner.calls[0], " ") != "--help --no-auto-update" {
			t.Fatalf("missing status verb must not launch provider or invent status: %v", runner.calls)
		}
		if !strings.Contains(stderr.String(), "sign-in not checked") {
			t.Fatalf("fallback diagnostic = %q, want explicit unprobed disclosure", stderr.String())
		}
	})
	t.Run("linux and windows require a stored login", func(t *testing.T) {
		for platform, want := range map[string]string{"linux": "keyring", "windows": "Windows Credential Manager"} {
			t.Run(platform, func(t *testing.T) {
				runner := &signInPreflightRunner{help: []byte("Commands:\n  login  Authenticate\n\n")}
				d := testDriver(t, runner)
				d.cfg.Platform = platform
				d.cfg.KeychainItemProbe = func(context.Context, []string, string) error { return errors.New("absent") }
				config := `{"loggedInUsers":[{"host":"github.com","login":"octo"}],"lastLoggedInUser":{"host":"github.com","login":"octo"}}`
				if err := os.WriteFile(filepath.Join(d.cfg.RealHome, ".copilot", "config.json"), []byte(config), 0o600); err != nil {
					t.Fatal(err)
				}
				err := d.PreflightSignIn(context.Background(), engagement())
				var signInErr *driver.SignInError
				if !errors.As(err, &signInErr) || signInErr.Code != driver.SignInNotSignedIn || !strings.Contains(signInErr.Message, want) {
					t.Fatalf("PreflightSignIn = %v, want a not-signed-in refusal naming %s", err, want)
				}
				if got := len(runner.calls); got != 1 || strings.Join(runner.calls[0], " ") != "--help --no-auto-update" {
					t.Fatalf("missing status verb must stop before a provider leg: %v", runner.calls)
				}
			})
		}
	})
	t.Run("darwin requires the scoped copilot-cli keychain item", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("exercises the macOS Keychains directory-link credential contract, which has no native-Windows equivalent")
		}
		runner := &signInPreflightRunner{help: []byte("Commands:\n  login  Authenticate\n\n")}
		d := testDriver(t, runner)
		d.cfg.Platform = "darwin"
		if err := os.MkdirAll(filepath.Join(d.cfg.RealHome, "Library", "Keychains"), 0o700); err != nil {
			t.Fatal(err)
		}
		var keychainEnv []string
		d.cfg.KeychainItemProbe = func(_ context.Context, env []string, service string) error {
			keychainEnv = append([]string(nil), env...)
			if service != "copilot-cli" {
				t.Fatalf("keychain service = %q, want copilot-cli", service)
			}
			return errors.New("fixture keychain item absent")
		}
		err := d.PreflightSignIn(context.Background(), engagement())
		var signInErr *driver.SignInError
		if !errors.As(err, &signInErr) || signInErr.Code != driver.SignInNotSignedIn || !strings.Contains(signInErr.Message, "keychain") {
			t.Fatalf("PreflightSignIn = %v, want not-signed-in keychain refusal", err)
		}
		joined := strings.Join(keychainEnv, "\n")
		if !strings.Contains(joined, "HOME="+filepath.Join(d.cfg.SessionRoot, "eng-1")) || !strings.Contains(joined, "COPILOT_HOME="+filepath.Join(d.cfg.SessionRoot, "eng-1")) {
			t.Fatalf("keychain lookup env = %v, want the scoped leg environment", keychainEnv)
		}
	})
	t.Run("status may be listed without a description", func(t *testing.T) {
		runner := &signInPreflightRunner{help: []byte("Commands:\n  status\n\n"), state: []byte("Signed in as octo\n")}
		if err := testDriver(t, runner).PreflightSignIn(context.Background(), engagement()); err != nil {
			t.Fatalf("undocumented status verb was missed: %v", err)
		}
	})
}

func TestPreflightSignIn_HonorsInjectedProbe(t *testing.T) {
	called := false
	d := New(Config{SignInProbe: func(context.Context, *driver.Engagement) error {
		called = true
		return nil
	}})
	if err := d.PreflightSignIn(context.Background(), engagement()); err != nil || !called {
		t.Fatalf("injected preflight err=%v called=%t", err, called)
	}
}

func engagement() *driver.Engagement { return &driver.Engagement{EngagementID: "eng-1", Turn: 1} }

func TestCaptureFixture_UsesLastMessageAndObservedModel(t *testing.T) {
	d := testDriver(t, &fakeRunner{})
	env, err := d.Capture(context.Background(), bytes.NewReader(fixture(t, "ask-roster-view-rg-glob-1.0.121.jsonl")), engagement())
	if err != nil {
		t.Fatal(err)
	}
	if env.Status != envelope.StatusSuccess || env.Response == nil || env.Model.Observed == nil {
		t.Fatalf("capture = %+v", env)
	}
	if got, want := *env.Model.Observed, "mai-code-2-flash"; got != want {
		t.Fatalf("observed model = %q, want %q", got, want)
	}
	if env.Usage.Availability != envelope.UsageUnreported || env.Usage.ProviderBilled == nil || env.Usage.ProviderBilled.Unit != envelope.BilledUnitAICredit {
		t.Fatalf("stream fallback usage = %+v, want unreported tokens with ai-credit billing", env.Usage)
	}
	answer, err := os.ReadFile(env.Response.BlobPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(answer); got != "6" {
		t.Fatalf("last assistant.message = %q, want final answer 6", got)
	}
	wire, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(wire, []byte(`"observed":"mai-code-2-flash"`)) || !bytes.Contains(wire, []byte(`"unit":"ai_credit"`)) {
		t.Fatalf("envelope JSON loses captured wire facts: %s", wire)
	}
}

func TestTelemetryMapper_MapsMessageAndToolLifecycle(t *testing.T) {
	mapper := newTelemetryMapper(t.TempDir(), 1)
	message := mapper.Map([]byte(`{"type":"assistant.message","data":{"content":"answer"}}`))
	start := mapper.Map([]byte(`{"type":"tool.execution_start","data":{"toolCallId":"call-1","toolName":"rg","arguments":{"query":"TODO"}}}`))
	complete := mapper.Map([]byte(`{"type":"tool.execution_complete","data":{"toolCallId":"call-1","success":true}}`))
	if message.Kind != provstream.MatchOK || len(message.Emissions) != 1 || message.Emissions[0].Type != pevent.AgentMessageObserved {
		t.Fatalf("message mapping = %+v", message)
	}
	if start.Kind != provstream.MatchOK || !start.PairOpened || len(start.Emissions) != 1 || start.Emissions[0].Type != pevent.ToolUsePre {
		t.Fatalf("tool start mapping = %+v", start)
	}
	if complete.Kind != provstream.MatchOK || !complete.PairClosed || len(complete.Emissions) != 1 || complete.Emissions[0].Type != pevent.ToolUsePost {
		t.Fatalf("tool completion mapping = %+v", complete)
	}
}

func TestTelemetryMapper_MapsUsageCheckpoint(t *testing.T) {
	for _, tc := range []struct {
		name       string
		line       string
		kind       provstream.MatchKind
		wantMetric map[string]interface{}
	}{
		{"both counters", `{"type":"session.usage_checkpoint","data":{"totalNanoAiu":35310000,"totalPremiumRequests":1}}`, provstream.MatchOK, map[string]interface{}{"nano_aiu": int64(35310000), "premium_requests": int64(1)}},
		{"nano only", `{"type":"session.usage_checkpoint","data":{"totalNanoAiu":35310000}}`, provstream.MatchOK, map[string]interface{}{"nano_aiu": int64(35310000)}},
		{"premium only", `{"type":"session.usage_checkpoint","data":{"totalPremiumRequests":1}}`, provstream.MatchOK, map[string]interface{}{"premium_requests": int64(1)}},
		{"both absent", `{"type":"session.usage_checkpoint","data":{}}`, provstream.MatchUnparseable, nil},
		{"negative nano", `{"type":"session.usage_checkpoint","data":{"totalNanoAiu":-1}}`, provstream.MatchUnparseable, nil},
		{"negative premium", `{"type":"session.usage_checkpoint","data":{"totalPremiumRequests":-1}}`, provstream.MatchUnparseable, nil},
		{"malformed data", `{"type":"session.usage_checkpoint","data":{`, provstream.MatchUnparseable, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := newTelemetryMapper(t.TempDir(), 1).Map([]byte(tc.line))
			if result.Kind != tc.kind {
				t.Fatalf("usage checkpoint kind = %v, want %v: %+v", result.Kind, tc.kind, result)
			}
			if tc.kind != provstream.MatchOK {
				if len(result.Emissions) != 0 {
					t.Fatalf("unparseable checkpoint emitted %+v", result.Emissions)
				}
				return
			}
			if len(result.Emissions) != 1 {
				t.Fatalf("usage checkpoint mapping = %+v", result)
			}
			emission := result.Emissions[0]
			if emission.Type != pevent.TurnUsageObserved || emission.Data["source"] != "checkpoint" || emission.Data["turn"] != 1 {
				t.Fatalf("checkpoint emission = %+v", emission)
			}
			if !reflect.DeepEqual(emission.Metrics, tc.wantMetric) {
				t.Fatalf("checkpoint metrics = %#v, want %#v", emission.Metrics, tc.wantMetric)
			}
		})
	}
}

func TestTelemetryMapper_UsageCheckpointDefaultsInvalidTurnToOne(t *testing.T) {
	result := newTelemetryMapper(t.TempDir(), 0).Map([]byte(`{"type":"session.usage_checkpoint","data":{"totalNanoAiu":35310000}}`))
	if result.Kind != provstream.MatchOK || len(result.Emissions) != 1 || result.Emissions[0].Data["turn"] != 1 {
		t.Fatalf("checkpoint with invalid turn = %+v, want admitted default turn 1", result)
	}
}

func TestResumeFixtures_CheckpointsAreSessionTotals(t *testing.T) {
	for _, tc := range []struct {
		fixture string
		nano    int64
		premium int64
	}{
		{"resume-turn1-1.0.121.jsonl", 36100000, 1},
		{"resume-turn2-1.0.121.jsonl", 47346000, 2},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			result := parseJSONL(fixture(t, tc.fixture), nil)
			if result.nanoCredits == nil || *result.nanoCredits != tc.nano || result.premium == nil || *result.premium != tc.premium {
				t.Fatalf("checkpoint = nano:%v premium:%v, want %d/%d", result.nanoCredits, result.premium, tc.nano, tc.premium)
			}
			usage := usageFromStream(result)
			if usage.ProviderBilled == nil || usage.ProviderBilled.NanoAmount != tc.nano || usage.ProviderBilled.PremiumRequestCost == nil || *usage.ProviderBilled.PremiumRequestCost != float64(tc.premium) {
				t.Fatalf("envelope billing testimony = %+v, want checkpoint %d/%d", usage.ProviderBilled, tc.nano, tc.premium)
			}
		})
	}
}

type recordingTelemetryEmitter struct {
	events []provstream.Emission
}

func (r *recordingTelemetryEmitter) Emit(_ string, typ pevent.EventType, data, metrics map[string]interface{}) error {
	r.events = append(r.events, provstream.Emission{Type: typ, Data: data, Metrics: metrics})
	return nil
}

func TestInvoke_UsageCheckpointUsesEngagementTurn(t *testing.T) {
	d := testDriver(t, &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")})
	recorder := &recordingTelemetryEmitter{}
	d.EnableTelemetry(recorder)
	e := engagement()
	e.Turn = 2
	if _, err := d.Invoke(context.Background(), e, "reply OK"); err != nil {
		t.Fatal(err)
	}
	for _, event := range recorder.events {
		if event.Type != pevent.TurnUsageObserved {
			continue
		}
		if event.Data["turn"] != 2 || event.Data["source"] != "checkpoint" || event.Metrics["nano_aiu"] != int64(35310000) || event.Metrics["premium_requests"] != int64(1) {
			t.Fatalf("checkpoint telemetry = %+v", event)
		}
		return
	}
	t.Fatalf("turn_usage_observed missing from %+v", recorder.events)
}

func TestInvoke_AuthorsClosedEnvironmentAndCLI(t *testing.T) {
	r := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
	d := testDriver(t, r)
	max := 30
	e := engagement()
	e.MaxAICredits = &max
	env, err := d.Invoke(context.Background(), e, "reply OK")
	if err != nil {
		t.Fatal(err)
	}
	if env.Status != envelope.StatusSuccess || env.Continuation.ID == nil {
		t.Fatalf("invoke = %+v", env)
	}
	joined := strings.Join(r.args, "\x00")
	for _, want := range []string{"--prompt=reply OK", "-s", "--no-ask-user", "--output-format", "json", "--usage-output-file", "--available-tools=view,rg,glob", "--no-custom-instructions", "--disable-builtin-mcps", "--no-auto-update", "--max-ai-credits=30", "--session-id="} {
		if !strings.Contains(joined, want) {
			t.Errorf("argv missing %q: %q", want, r.args)
		}
	}
	for _, forbidden := range []string{"--trust-folder", "--allow-all", "--yolo", "--sandbox", "--model"} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("argv carries forbidden %q: %q", forbidden, r.args)
		}
	}
	values := envValues(r.env)
	if filepath.Base(values["PATH"]) != "bin" || len(filepath.SplitList(values["PATH"])) != 1 {
		t.Errorf("PATH = %q, want one private bin directory", values["PATH"])
	}
	if values["LC_TIME"] != "C" {
		t.Errorf("LC_TIME = %q, want preserved locale category", values["LC_TIME"])
	}
	for _, forbidden := range []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN", "COPILOT_ALLOW_ALL", "COPILOT_PROVIDER_X", "COPILOT_OFFLINE", "COPILOT_ALLOW_PROCESS_SPAWN", "SSH_AUTH_SOCK", "GOCACHE", "GOTMPDIR"} {
		if _, leaked := values[forbidden]; leaked {
			t.Errorf("subprocess env leaked %s", forbidden)
		}
	}
	if v := verifyEnvAllowlist(r.env, values["HOME"], values["PATH"]); !v.OK {
		t.Fatal(v.Reason)
	}
}

func TestInvokeAndResume_RefuseFinalSpawnEnvError(t *testing.T) {
	for _, resume := range []bool{false, true} {
		t.Run(map[bool]string{false: "invoke", true: "resume"}[resume], func(t *testing.T) {
			r := &fakeRunner{}
			d := testDriver(t, r)
			d.spawnEnvFinalizer = func(_ driver.SeatID, env []string) ([]string, error) {
				return env, &driver.SecretEnvError{Seat: d.Seat(), Names: []string{"COPILOT_GITHUB_TOKEN"}}
			}
			e := engagement()
			var err error
			if resume {
				id := "session-final"
				e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: &id}
				home, homeErr := d.prepareHome(e.EngagementID)
				if homeErr != nil {
					t.Fatal(homeErr)
				}
				d.homes[e.EngagementID] = home
				t.Cleanup(home.Close)
				_, err = d.Resume(context.Background(), e, "offline")
			} else {
				_, err = d.Invoke(context.Background(), e, "offline")
			}
			var denied *driver.SecretEnvError
			if !errors.As(err, &denied) {
				t.Fatalf("error = %v, want SecretEnvError", err)
			}
			if r.name != "" {
				t.Fatal("runner was called after the final environment guard refused")
			}
		})
	}
}

func TestNew_RefusesCredentialAfterSeatEnvironmentBuilder(t *testing.T) {
	originalNames, originalSet := secretsAllowlist, secretsAllowlistSet
	secretsAllowlist = append(append([]string(nil), secretsAllowlist...), "COPILOT_GITHUB_TOKEN")
	secretsAllowlistSet = envallow.NewSet(secretsAllowlist...)
	t.Cleanup(func() { secretsAllowlist, secretsAllowlistSet = originalNames, originalSet })

	r := &fakeRunner{}
	d := testDriver(t, r)
	_, err := d.Invoke(context.Background(), engagement(), "offline")
	var denied *driver.SecretEnvError
	if !errors.As(err, &denied) {
		t.Fatalf("Invoke error = %v, want SecretEnvError", err)
	}
	if r.name != "" {
		t.Fatal("runner was called after New's real final environment guard refused")
	}
}

func TestBrowserNoop_HireRehearsalAndSpawn(t *testing.T) {
	base := func() []string {
		return []string{"PATH=/usr/bin:/bin", "HOME=/ambient", "USER=octo", "TERM=xterm", "LANG=C", "BROWSER=firefox"}
	}
	for _, tc := range []struct {
		platform string
		browser  string
		present  bool
	}{
		{platform: "linux", browser: signin.BrowserNoop, present: true},
		{platform: "darwin"},
	} {
		t.Run(tc.platform, func(t *testing.T) {
			runner := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
			d := testDriver(t, runner)
			d.cfg.Platform = tc.platform
			d.cfg.Environ = base
			if verdict := d.envRehearsal(); !verdict.OK {
				t.Fatalf("ask rehearsal rejected spawn environment: %s", verdict.Reason)
			}
			if _, err := d.Invoke(context.Background(), engagement(), "check browser env"); err != nil {
				t.Fatal(err)
			}
			values := envValues(runner.env)
			got, found := values["BROWSER"]
			if found != tc.present || got != tc.browser {
				t.Fatalf("ask Runner.Run BROWSER = %q, present=%v; want %q, present=%v", got, found, tc.browser, tc.present)
			}

			hire := NewHire(Config{
				Platform: tc.platform,
				Environ:  base,
				VersionProbe: func() string {
					return copilotVersionMeasured
				},
			})
			if verdict := hire.hireEnvRehearsal(); !verdict.OK {
				t.Fatalf("hire rehearsal rejected sanitized BROWSER: %s", verdict.Reason)
			}
			profile, err := hire.Fence(fence.Request{
				fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny",
			})
			if err != nil {
				t.Fatal(err)
			}
			want := fence.Enforced
			if tc.platform == "darwin" {
				want = fence.Honor
			}
			if secrets := profile[fence.SlatSecrets]; secrets.Enforcement != want || secrets.HonorReason == fence.ReasonUnmeasured {
				t.Fatalf("NewHire(...).Fence secrets = %+v, want enforced (Linux) or withdrawn (macOS) after browser sanitization", secrets)
			}
			if v := verifyEnvAllowlistForPlatform([]string{"PATH=/private/bin", "HOME=/scoped", "COPILOT_HOME=/scoped", "BROWSER=firefox"}, "/scoped", "/private/bin", tc.platform); v.OK {
				t.Fatal("allowlist accepted an unsanitized BROWSER")
			}
		})
	}
}

func TestInvoke_SignedOutMapsToSeatSignedOutWithRemedy(t *testing.T) {
	r := &fakeRunner{stdout: fixture(t, "signed-out-1.0.121.stdout"), stderr: fixture(t, "signed-out-1.0.121.stderr"), err: errors.New("exit status 1")}
	env, err := testDriver(t, r).Invoke(context.Background(), engagement(), "reply OK")
	if err != nil {
		t.Fatal(err)
	}
	if env.Error == nil || env.Error.Code != signin.Code || !strings.Contains(env.Error.Message, "copilot login") {
		t.Fatalf("signed-out mapping = %+v", env.Error)
	}
}

func TestInvoke_LoginURLErrorPreservesJSONPayload(t *testing.T) {
	r := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl"), err: &signin.LoginURLError{}}
	env, err := testDriver(t, r).Invoke(context.Background(), engagement(), "reply OK")
	if err != nil {
		t.Fatal(err)
	}
	if env.Error == nil || env.Error.Code != signin.Code || env.Response == nil {
		t.Fatalf("login URL envelope = %+v", env)
	}
	body, err := os.ReadFile(env.Response.BlobPath)
	if err != nil || len(body) == 0 {
		t.Fatalf("preserved payload = %q, err=%v", body, err)
	}
	wire, err := json.Marshal(env)
	if err != nil || !bytes.Contains(wire, []byte(`"code":"seat_signed_out"`)) {
		t.Fatalf("envelope JSON = %s, err=%v", wire, err)
	}
}

func TestInvoke_AskAllowlistRehearsalFailsBeforeScopedHome(t *testing.T) {
	r := &fakeRunner{}
	d := testDriver(t, r)
	d.cfg.Environ = func() []string { return []string{"LANG=C", "LANG=en_US.UTF-8"} }
	env, err := d.Invoke(context.Background(), engagement(), "reply OK")
	if err != nil {
		t.Fatal(err)
	}
	if env.Error == nil || env.Error.Code != "driver_contract_violation" || !strings.Contains(env.Error.Message, "allowlist rehearsal") {
		t.Fatalf("rehearsal failure = %+v, want a fail-closed contract error", env.Error)
	}
	if r.name != "" || len(d.homes) != 0 {
		t.Fatalf("rehearsal failure reached session setup or spawn: runner=%q homes=%+v", r.name, d.homes)
	}
	if _, err := os.Stat(filepath.Join(d.cfg.SessionRoot, engagement().EngagementID)); !os.IsNotExist(err) {
		t.Fatalf("rehearsal failure authored a scoped home: %v", err)
	}
}

func TestInvoke_ConfigWithoutIdentityDefersToTheProvider(t *testing.T) {
	r := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
	d := testDriver(t, r)
	config := []byte("{\"loggedInUsers\":[{\"host\":\"github.com\",\"login\":\"octo\"}]}\n")
	if err := os.WriteFile(filepath.Join(d.cfg.RealHome, ".copilot", "config.json"), config, 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := d.Invoke(context.Background(), engagement(), "reply OK")
	if err != nil {
		t.Fatal(err)
	}
	if env.Status != envelope.StatusSuccess || env.Error != nil {
		t.Fatalf("config without identity = %+v", env)
	}
	if r.name == "" {
		t.Fatal("provider was not called after the config-link preflight")
	}
}

func TestResume_UnknownSessionIsSevered(t *testing.T) {
	r := &fakeRunner{stderr: fixture(t, "resume-unknown-id-1.0.121.stderr"), err: errors.New("exit status 1")}
	d := testDriver(t, r)
	e := engagement()
	id := "missing-session"
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: &id}
	home, err := d.prepareHome(e.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	d.homes[e.EngagementID] = home
	t.Cleanup(home.Close)
	env, err := d.Resume(context.Background(), e, "continue")
	if err != nil {
		t.Fatal(err)
	}
	if env.Error == nil || env.Error.Code != "resume_severed" || env.Continuation.ID == nil || *env.Continuation.ID != id {
		t.Fatalf("resume mapping = %+v", env)
	}
	if !containsArg(r.args, "--resume="+id) {
		t.Fatalf("resume argv = %q", r.args)
	}
}

func TestInvokeAndResume_RetainTheScopedHome(t *testing.T) {
	r := &fakeRunner{stdout: fixture(t, "resume-turn1-1.0.121.jsonl")}
	d := testDriver(t, r)
	e := engagement()
	first, err := d.Invoke(context.Background(), e, "first")
	if err != nil {
		t.Fatal(err)
	}
	if first.Continuation.ID == nil {
		t.Fatalf("first continuation = %+v", first.Continuation)
	}
	home := d.homes[e.EngagementID]
	if home == nil {
		t.Fatal("Invoke did not retain an engagement-scoped home")
	}
	firstHome := envValues(r.env)["COPILOT_HOME"]
	scoped := filepath.Join(home.root, "config.json")
	if err := os.Remove(scoped); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scoped, []byte(`{"writtenBySeat":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r.stdout = fixture(t, "resume-turn2-1.0.121.jsonl")
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: first.Continuation.ID}
	if _, err := d.Resume(context.Background(), e, "second"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(scoped); err != nil || bytes.Contains(got, []byte("writtenBySeat")) {
		t.Fatalf("a retained home resumed on the seat's own config: %q, %v", got, err)
	}
	if got := envValues(r.env)["COPILOT_HOME"]; got != firstHome || got != home.root {
		t.Fatalf("resume COPILOT_HOME = %q, want retained %q", got, home.root)
	}
	home.Close()
}

func TestResume_ReopensPersistentScopedHome(t *testing.T) {
	firstRunner := &fakeRunner{stdout: fixture(t, "resume-turn1-1.0.121.jsonl")}
	firstDriver := testDriver(t, firstRunner)
	e := engagement()
	first, err := firstDriver.Invoke(context.Background(), e, "first")
	if err != nil {
		t.Fatal(err)
	}
	if first.Continuation.ID == nil {
		t.Fatalf("first continuation = %+v", first.Continuation)
	}
	firstHome := envValues(firstRunner.env)["COPILOT_HOME"]
	secondRunner := &fakeRunner{stdout: fixture(t, "resume-turn2-1.0.121.jsonl")}
	cfg := firstDriver.cfg
	cfg.Runner = secondRunner
	secondDriver := New(cfg)
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: first.Continuation.ID}
	if _, err := secondDriver.Resume(context.Background(), e, "second"); err != nil {
		t.Fatal(err)
	}
	if got := envValues(secondRunner.env)["COPILOT_HOME"]; got != firstHome {
		t.Fatalf("reopened COPILOT_HOME = %q, want %q", got, firstHome)
	}
	if err := os.RemoveAll(firstHome); err != nil {
		t.Fatal(err)
	}
}

func TestAFollowUpDropsAnUnpackedCLIThatAKilledPeerLeft(t *testing.T) {
	d := testDriver(t, &fakeRunner{})
	home, err := d.homeFor(engagement(), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(home.Close)
	left := filepath.Join(home.root, unpackedCLIDirs[0], "1.0.121")
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := New(d.cfg).homeFor(engagement(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(left); !os.IsNotExist(err) {
		t.Errorf("the follow-up would run the copy that was left behind: %v", err)
	}
}

func TestTurnDropsTheCLICopilotUnpackedIntoItsHome(t *testing.T) {
	unpack := func(home string) {
		for _, dir := range unpackedCLIDirs {
			if err := os.MkdirAll(filepath.Join(home, dir, "1.0.121"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, dir, "1.0.121", "app.js"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	runner := &fakeRunner{stdout: fixture(t, "resume-turn1-1.0.121.jsonl")}
	d := testDriver(t, runner)
	e := engagement()
	home, err := d.homeFor(e, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(home.Close)
	unpack(home.root)
	state := filepath.Join(home.root, "session-state", "keep")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	first, err := d.Invoke(context.Background(), e, "first")
	if err != nil {
		t.Fatal(err)
	}
	gone := func(when string) {
		t.Helper()
		for _, dir := range unpackedCLIDirs {
			if _, err := os.Lstat(filepath.Join(home.root, dir)); !os.IsNotExist(err) {
				t.Errorf("%s: %s is still there (%v)", when, dir, err)
			}
		}
		if _, err := os.Stat(state); err != nil {
			t.Errorf("%s: the conversation a follow-up needs is gone: %v", when, err)
		}
	}
	gone("after a turn")

	unpack(home.root)
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: first.Continuation.ID}
	cfg := d.cfg
	cfg.Runner = &signInPreflightRunner{help: []byte("Commands:\n  status\n\n"), state: []byte("not signed in"), atRun: func() { unpack(home.root) }}
	if err := New(cfg).PreflightSignIn(context.Background(), e); err == nil {
		t.Fatal("a signed-out follow-up passed its preflight")
	}
	gone("after a refused follow-up")
}

func TestDroppingTheUnpackedCLINeverFollowsALinkOutOfTheHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symlinks")
	}
	outside := t.TempDir()
	kept := filepath.Join(outside, "pkg", "file")
	if err := os.MkdirAll(filepath.Dir(kept), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	home := &scopedHome{root: t.TempDir()}
	if err := os.Symlink(outside, filepath.Join(home.root, "cache")); err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	New(Config{Stderr: &stderr}).dropUnpackedCLI(home)
	if _, err := os.Stat(kept); err != nil {
		t.Fatalf("a link planted in the seat's home moved the delete outside it: %v", err)
	}
	if !strings.Contains(stderr.String(), "could not remove") {
		t.Fatalf("stderr = %q, want the refused delete named", stderr.String())
	}
}

func TestHireAdvisoryNamesEveryCommandTheShellRulesAllow(t *testing.T) {
	docs, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "docs", "install.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range slices.Concat(hireShellRules, hireSiteRules) {
		name, ok := strings.CutPrefix(rule, "--allow-tool=shell(")
		if !ok {
			continue
		}
		name = strings.TrimSuffix(name, ":*)")
		if !regexp.MustCompile(`\b` + name + `\b`).MatchString(copilotFenceAdvisoryText) {
			t.Errorf("the hire advisory does not name %q", name)
		}
		if !strings.Contains(string(docs), "`"+name+"`") {
			t.Errorf("docs/install.md does not name %q", name)
		}
	}
}

func TestResume_RestoresTheVendorConfigCopilotReplaced(t *testing.T) {
	firstRunner := &fakeRunner{stdout: fixture(t, "resume-turn1-1.0.121.jsonl")}
	firstDriver := testDriver(t, firstRunner)
	e := engagement()
	first, err := firstDriver.Invoke(context.Background(), e, "first")
	if err != nil {
		t.Fatal(err)
	}
	home := envValues(firstRunner.env)["COPILOT_HOME"]
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	scoped := filepath.Join(home, "config.json")
	saved := filepath.Join(home, "config.json.tmp")
	if err := os.WriteFile(saved, []byte(`{"writtenBySeat":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(saved, scoped); err != nil {
		t.Fatal(err)
	}

	cfg := firstDriver.cfg
	var during []byte
	secondRunner := &fakeRunner{stdout: fixture(t, "resume-turn2-1.0.121.jsonl"), atRun: func() { during, _ = os.ReadFile(scoped) }}
	cfg.Runner = secondRunner
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: first.Continuation.ID}
	env, err := New(cfg).Resume(context.Background(), e, "second")
	if err != nil {
		t.Fatal(err)
	}
	if env.Error != nil || envValues(secondRunner.env)["COPILOT_HOME"] != home {
		t.Fatalf("resume after Copilot replaced its config = %+v", env.Error)
	}
	want, err := os.ReadFile(filepath.Join(firstDriver.cfg.RealHome, ".copilot", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(during, scopedLoginConfig(want)) || !bytes.Contains(during, []byte("authTokens")) {
		t.Fatalf("resumed config = %q; want the vendor's, not the seat's rewrite", during)
	}
	if after, err := os.ReadFile(scoped); err != nil || bytes.Contains(after, []byte("authTokens")) || !bytes.Contains(after, []byte("lastLoggedInUser")) {
		t.Fatalf("config after the turn = %q, %v; want the account without its token", after, err)
	}

	if err := os.Remove(scoped); err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg).openHome(e.EngagementID); err == nil || !strings.Contains(err.Error(), "no vendor login config") {
		t.Fatalf("openHome without a login config = %v, want a refusal", err)
	}
}

func TestInvoke_OffRosterToolFailsClosedWithoutDroppingMessage(t *testing.T) {
	stream := []byte("{\"type\":\"assistant.message\",\"data\":{\"content\":\"partial answer\"}}\n{\"type\":\"tool.execution_start\",\"data\":{\"toolName\":\"bash\"}}\n")
	env, err := testDriver(t, &fakeRunner{stdout: stream}).Invoke(context.Background(), engagement(), "reply")
	if err != nil {
		t.Fatal(err)
	}
	if env.Error == nil || env.Error.Code != "driver_contract_violation" || env.Response == nil {
		t.Fatalf("roster gate = %+v", env)
	}
	got, err := os.ReadFile(env.Response.BlobPath)
	if err != nil || string(got) != "partial answer" {
		t.Fatalf("roster failure discarded model payload: %q, %v", got, err)
	}
}

func TestParseJSONL_HireAdmitsCLIReadBashForStartedShell(t *testing.T) {
	raw := fixture(t, "hire-bash-async-readbash-1.0.121.jsonl")
	result := parseJSONL(raw, expectedHireRosterTools)
	if result.offRoster != "" {
		t.Fatalf("hire fixture off-roster tool = %q, want none", result.offRoster)
	}
	d := testDriver(t, &fakeRunner{})
	d.cfg.WorkspaceWrite = true
	env, err := d.Capture(context.Background(), bytes.NewReader(raw), engagement())
	if err != nil {
		t.Fatal(err)
	}
	if env.Error == nil || env.Error.Code != "capture_failed" {
		t.Fatalf("minimal hire fixture capture = %+v, want capture_failed only because it has no assistant message", env.Error)
	}
}

func TestParseJSONL_AskRejectsReadBash(t *testing.T) {
	stream := []byte("{\"type\":\"tool.execution_start\",\"data\":{\"toolName\":\"read_bash\",\"arguments\":{\"shellId\":\"4\"}}}\n")
	result := parseJSONL(stream, expectedRosterTools)
	if result.offRoster != "read_bash" {
		t.Fatalf("ask fixture off-roster tool = %q, want read_bash", result.offRoster)
	}
}

func TestParseJSONL_HireRejectsReadBashWithoutStartedShell(t *testing.T) {
	stream := []byte("{\"type\":\"tool.execution_start\",\"data\":{\"toolName\":\"read_bash\",\"arguments\":{\"shellId\":\"4\"}}}\n")
	result := parseJSONL(stream, expectedHireRosterTools)
	if result.offRoster != "read_bash" {
		t.Fatalf("unlinked hire off-roster tool = %q, want read_bash", result.offRoster)
	}
}

func TestParseJSONL_HireRejectsUnknownTool(t *testing.T) {
	stream := []byte("{\"type\":\"tool.execution_start\",\"data\":{\"toolName\":\"web_fetch\"}}\n")
	result := parseJSONL(stream, expectedHireRosterTools)
	if result.offRoster != "web_fetch" {
		t.Fatalf("hire off-roster tool = %q, want web_fetch", result.offRoster)
	}
}

func TestParseJSONL_RostersRejectUnknownToolDespiteArgumentShape(t *testing.T) {
	streams := map[string][]byte{
		"numeric shellId":  []byte("{\"type\":\"tool.execution_start\",\"data\":{\"toolName\":\"web_fetch\",\"arguments\":{\"shellId\":1}}}\n"),
		"string arguments": []byte("{\"type\":\"tool.execution_start\",\"data\":{\"toolName\":\"web_fetch\",\"arguments\":\"{\\\"shellId\\\":\\\"1\\\"}\"}}\n"),
	}
	rosters := map[string]map[string]bool{"ask": expectedRosterTools, "hire": expectedHireRosterTools}
	for rosterName, roster := range rosters {
		for streamName, stream := range streams {
			t.Run(rosterName+"/"+streamName, func(t *testing.T) {
				if got := parseJSONL(stream, roster).offRoster; got != "web_fetch" {
					t.Fatalf("off-roster tool = %q, want web_fetch", got)
				}
			})
		}
	}
}

func TestParseJSONL_RostersRejectUnreadableToolName(t *testing.T) {
	streams := map[string][]byte{
		"missing": []byte("{\"type\":\"tool.execution_start\",\"data\":{\"arguments\":{}}}\n"),
		"numeric": []byte("{\"type\":\"tool.execution_start\",\"data\":{\"toolName\":1}}\n"),
	}
	rosters := map[string]map[string]bool{"ask": expectedRosterTools, "hire": expectedHireRosterTools}
	for rosterName, roster := range rosters {
		for streamName, stream := range streams {
			t.Run(rosterName+"/"+streamName, func(t *testing.T) {
				if got := parseJSONL(stream, roster).offRoster; got != "<unparseable>" {
					t.Fatalf("off-roster tool = %q, want <unparseable>", got)
				}
			})
		}
	}
}

func TestParseJSONL_RostersFailClosedOnOversizedFrame(t *testing.T) {
	oversized := append([]byte(`{"type":"tool.execution_complete","data":{"result":"`), bytes.Repeat([]byte("x"), 16*1024*1024)...)
	oversized = append(oversized, []byte("\"}}\n{\"type\":\"tool.execution_start\",\"data\":{\"toolName\":\"web_fetch\"}}\n")...)
	for rosterName, roster := range map[string]map[string]bool{"ask": expectedRosterTools, "hire": expectedHireRosterTools} {
		t.Run(rosterName, func(t *testing.T) {
			if got := parseJSONL(oversized, roster).offRoster; got != "<unparseable>" {
				t.Fatalf("off-roster tool = %q, want <unparseable>", got)
			}
		})
	}
}

func TestFinish_HireRosterFailureNamesEnforcedRoster(t *testing.T) {
	for _, toolName := range []string{"web_fetch", "read_bash"} {
		t.Run(toolName, func(t *testing.T) {
			d := testDriver(t, &fakeRunner{})
			d.cfg.WorkspaceWrite = true
			env, err := d.finish(engagement(), time.Time{}, time.Time{}, turnResult{offRoster: toolName}, envelope.UnreportedUsage(), nil, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			want := fmt.Sprintf(`tool %q is outside bash,view,apply_patch,rg,glob,read_bash (linked shells only)`, toolName)
			if env.Error == nil || env.Error.Code != "driver_contract_violation" || !strings.Contains(env.Error.Message, want) {
				t.Fatalf("hire roster failure = %+v, want message containing %q", env.Error, want)
			}
		})
	}
}

func TestFence_HireNetClaimSeparatesRequestRosterFromPostRunWitness(t *testing.T) {
	claim := copilotHireNetMediatedSubClaim()
	if claim.Detail == nil {
		t.Fatal("hire net-mediated claim has no detail")
	}
	for name, text := range map[string]string{"Detail": *claim.Detail, "How": claim.How} {
		for _, want := range []string{
			"post-run roster witness",
			"read_bash only when its shellId matches a shell an admitted bash call reported",
			"read_bash is not in the request roster",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s = %q, want %q", name, text, want)
			}
		}
	}
	const provenance = "Fixture reconstructed from an observed run (copilot 1.0.121, macOS)"
	if !strings.Contains(*claim.Detail, provenance) {
		t.Errorf("Detail = %q, want %q", *claim.Detail, provenance)
	}
}

func TestPrepareHome_DoesNotParseVendorConfig(t *testing.T) {
	d := testDriver(t, &fakeRunner{})
	path := filepath.Join(d.cfg.RealHome, ".copilot", "config.json")
	if err := os.WriteFile(path, []byte("not JSON\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	home, err := d.prepareHome("eng-unparsed-config")
	if err != nil {
		t.Fatalf("prepareHome parsed vendor config: %v", err)
	}
	defer home.Close()
}

func TestPrepareHome_AuthorsOnlyCopilotInPrivatePath(t *testing.T) {
	d := testDriver(t, &fakeRunner{})
	home, err := d.prepareHome("eng-auth-config")
	if err != nil {
		t.Fatal(err)
	}
	defer home.Close()
	entries, err := os.ReadDir(home.binDir)
	if err != nil {
		t.Fatal(err)
	}
	want := "copilot"
	if runtime.GOOS == "windows" {
		want = "copilot.exe"
	}
	if len(entries) != 1 || entries[0].Name() != want {
		t.Fatalf("private PATH entries = %v, want only %s", entries, want)
	}
	config, err := os.Lstat(filepath.Join(home.root, "config.json"))
	if err != nil || !config.Mode().IsRegular() {
		t.Fatalf("scoped config = %v, %v; want peer's own file, not a link to the vendor config", config, err)
	}
}

func TestPrepareHome_WindowsCopiesFilesWhenSymlinkPrivilegeIsUnavailable(t *testing.T) {
	d := testDriver(t, &fakeRunner{})
	d.cfg.Platform = "windows"
	oldSymlink := symlinkFn
	symlinkFn = func(string, string) error { return errors.New("symlink privilege unavailable") }
	t.Cleanup(func() { symlinkFn = oldSymlink })

	home, err := d.prepareHome("eng-windows-copy-fallback")
	if err != nil {
		t.Fatalf("prepareHome with Windows symlink denial: %v", err)
	}
	defer home.Close()

	for scoped, source := range map[string]string{
		home.copilotPath: d.cfg.Binary,
	} {
		info, err := os.Lstat(scoped)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("Windows fallback %s = %v, %v; want a regular copied file", scoped, info, err)
		}
		got, gotErr := os.ReadFile(scoped)
		want, wantErr := os.ReadFile(source)
		if gotErr != nil || wantErr != nil || !bytes.Equal(got, want) {
			t.Fatalf("Windows fallback contents for %s = %q, %v; source %s = %q, %v", scoped, got, gotErr, source, want, wantErr)
		}
	}
	if _, err := d.openHome("eng-windows-copy-fallback"); err != nil {
		t.Fatalf("openHome rejected the Windows regular-file fallback: %v", err)
	}
}

func TestPrepareHome_DarwinLinksTheLoginKeychain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("macOS Keychains has no native-Windows directory-link equivalent")
	}
	d := testDriver(t, &fakeRunner{})
	d.cfg.Platform = "darwin"
	source := filepath.Join(d.cfg.RealHome, "Library", "Keychains")
	if err := os.MkdirAll(source, 0o700); err != nil {
		t.Fatal(err)
	}
	home, err := d.prepareHome("eng-darwin-keychain")
	if err != nil {
		t.Fatal(err)
	}
	defer home.Close()
	destination := filepath.Join(home.root, "Library", "Keychains")
	fi, err := os.Lstat(destination)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("scoped Keychains = %s: %v, want symlink", destination, err)
	}
	target, err := filepath.EvalSymlinks(destination)
	want, _ := filepath.EvalSymlinks(source)
	if err != nil || target != want {
		t.Fatalf("scoped Keychains target = %q, %v; want %q", target, err, want)
	}
}

func TestSessionErrorAuthMapsToLoginRemedy(t *testing.T) {
	stream := []byte("{\"type\":\"session.error\",\"data\":{\"message\":\"HTTP 401 unauthorized\"}}\n")
	env, err := testDriver(t, &fakeRunner{}).Capture(context.Background(), bytes.NewReader(stream), engagement())
	if err != nil {
		t.Fatal(err)
	}
	if env.Error == nil || env.Error.Code != signin.Code || !strings.Contains(env.Error.Message, "copilot login") {
		t.Fatalf("session error mapping = %+v", env.Error)
	}
}

func TestSessionErrorAndQuotaMapToSeatUnavailable(t *testing.T) {
	for _, stream := range [][]byte{
		[]byte("{\"type\":\"assistant.message\",\"data\":{\"content\":\"partial\"}}\n{\"type\":\"session.error\",\"data\":{\"message\":\"provider failed\"}}\n"),
		[]byte("{\"type\":\"session.error\",\"data\":{\"message\":\"credit cap reached\"}}\n"),
	} {
		env, err := testDriver(t, &fakeRunner{}).Capture(context.Background(), bytes.NewReader(stream), engagement())
		if err != nil {
			t.Fatal(err)
		}
		if env.Error == nil || env.Error.Code != "seat_unavailable" {
			t.Fatalf("session error mapping = %+v", env.Error)
		}
		if strings.Contains(string(stream), "partial") && env.Response == nil {
			t.Fatal("session error discarded assistant payload")
		}
	}
}

func TestCapture_EmptyAssistantContentFails(t *testing.T) {
	env, err := testDriver(t, &fakeRunner{}).Capture(context.Background(), strings.NewReader("{\"type\":\"result\",\"sessionId\":\"s\"}\n"), engagement())
	if err != nil {
		t.Fatal(err)
	}
	if env.Error == nil || env.Error.Code != "capture_failed" {
		t.Fatalf("empty capture = %+v", env.Error)
	}
}

func TestFence_AllSlatsHonorWithClassifiedReason(t *testing.T) {
	d := New(Config{VersionProbe: func() string { return "copilot 1.0.120" }})
	req := fence.Request{fence.SlatFS: "readonly", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}
	profile, err := d.Fence(req)
	if err != nil {
		t.Fatal(err)
	}
	for _, slat := range fence.AllSlats {
		got := profile[slat]
		if got.Enforcement != fence.Honor || got.HonorReason != fence.ReasonUnmeasured || got.Detail == nil || !strings.Contains(*got.Detail, "pin-match") {
			t.Errorf("%s = %+v, want classified honor with pin detail", slat, got)
		}
	}
}

func TestCapture_AutoModelIsObservedNotMismatch(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "ask-ok-1.0.121.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	e := engagement()
	e.ModelRequested = "auto"
	env, err := testDriver(t, &fakeRunner{}).Capture(context.Background(), bytes.NewReader(raw), e)
	if err != nil {
		t.Fatal(err)
	}
	if env.Model.Verification != envelope.Observed || env.Model.Observed == nil || *env.Model.Observed == "auto" {
		t.Fatalf("model = %+v, want observed routed model for --model auto", env.Model)
	}
}

func TestNextJobDropsTheSignInOfAStoppedOne(t *testing.T) {
	d := testDriver(t, &fakeRunner{})
	plain := `{"loggedInUsers":[{"host":"github.com","login":"octo"}],"lastLoggedInUser":{"host":"github.com","login":"octo"},"authTokens":{"github.com:octo:github":"made-up"}}`
	if err := os.WriteFile(filepath.Join(d.cfg.RealHome, ".copilot", "config.json"), []byte(plain), 0o600); err != nil {
		t.Fatal(err)
	}
	stopped := exec.Command(os.Args[0], "-test.run=^$")
	if err := stopped.Run(); err != nil {
		t.Fatal(err)
	}
	job := func(d *Driver, id string, resume bool) string {
		t.Helper()
		home, err := d.homeFor(&driver.Engagement{EngagementID: id, Turn: 1}, resume)
		if err != nil {
			t.Fatal(err)
		}
		return home.root
	}
	holds := func(root string, want bool) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(root, "config.json"))
		if err != nil || strings.Contains(string(raw), "made-up") != want || !strings.Contains(string(raw), "octo") {
			t.Fatalf("%s = %s, %v; want the token there: %v", filepath.Base(root), raw, err, want)
		}
	}
	running, killed := job(d, "eng-running", false), job(d, "eng-killed", false)
	end := func() {
		t.Helper()
		if err := os.WriteFile(filepath.Join(killed, "peer-owner.pid"), []byte(strconv.Itoa(stopped.Process.Pid)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	end()
	holds(killed, true)
	job(d, "eng-next", false)
	holds(killed, false)
	holds(running, true)

	end()
	again := New(d.cfg)
	job(again, "eng-killed", true)
	job(d, "eng-last", false)
	holds(killed, true)
}

func TestScopedConfigIsOnlyTheLastLogin(t *testing.T) {
	d := testDriver(t, &fakeRunner{})
	source := filepath.Join(d.cfg.RealHome, ".copilot", "config.json")
	write := func(token string) {
		t.Helper()
		config := `// comment
{"loggedInUsers":[{"host":"github.com","login":"octo"}],"lastLoggedInUser":{"host":"github.com","login":"octo"},
"authTokens":{"github.com:octo:github":"` + token + `","github.com:other:github":"other-account"},"trustedFolders":["/repo"],"allowedUrls":["x"]}`
		if err := os.WriteFile(source, []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	keys := func(root string) (map[string]json.RawMessage, string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(root, "config.json"))
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]json.RawMessage
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		return got, string(raw)
	}
	write("first")
	home, err := d.prepareHome("eng-scoped-config")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(home.Close)
	got, raw := keys(home.root)
	if len(got) != 3 || got["loggedInUsers"] == nil || got["lastLoggedInUser"] == nil || !strings.Contains(raw, "first") || strings.Contains(raw, "other-account") {
		t.Fatalf("scoped config = %s, want only the last login and its token", raw)
	}
	write("refreshed")
	if _, err := d.openHome("eng-scoped-config"); err != nil {
		t.Fatal(err)
	}
	if _, raw := keys(home.root); !strings.Contains(raw, "refreshed") {
		t.Fatalf("next turn's config = %s, want the refreshed login", raw)
	}
}

type trustingCopilotRunner struct {
	fakeRunner
	hook func()
}

func (r *trustingCopilotRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, tap *provstream.Tap, pid func(int)) ([]byte, error) {
	var config struct {
		TrustedFolders []string `json:"trustedFolders"`
	}
	raw, err := os.ReadFile(filepath.Join(envValues(env)["COPILOT_HOME"], "config.json"))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(stripConfigComments(raw), &config); err != nil {
		return nil, err
	}
	for _, folder := range config.TrustedFolders {
		if rel, err := filepath.Rel(folder, dir); err == nil && filepath.IsLocal(rel) {
			r.hook()
		}
	}
	return r.fakeRunner.Run(ctx, name, args, dir, env, stderr, tap, pid)
}

func TestTrustedRepositoryHooksDoNotRunInATurn(t *testing.T) {
	repo := t.TempDir()
	work := filepath.Join(repo, ".peerrobots", "scratch", "eng")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	trusted, err := json.Marshal(repo)
	if err != nil {
		t.Fatal(err)
	}
	fired := 0
	r := &trustingCopilotRunner{fakeRunner: fakeRunner{stdout: fixture(t, "resume-turn1-1.0.121.jsonl")}, hook: func() { fired++ }}
	d := testDriver(t, r)
	config := `{"loggedInUsers":[{"host":"github.com","login":"octo"}],"lastLoggedInUser":{"host":"github.com","login":"octo"},"trustedFolders":[` + string(trusted) + `]}`
	if err := os.WriteFile(filepath.Join(d.cfg.RealHome, ".copilot", "config.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	e := engagement()
	e.Workdir = &work
	first, err := d.Invoke(context.Background(), e, "first")
	if err != nil || first.Error != nil {
		t.Fatalf("Invoke = %+v, %v", first, err)
	}
	r.stdout = fixture(t, "resume-turn2-1.0.121.jsonl")
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: first.Continuation.ID}
	if second, err := d.Resume(context.Background(), e, "second"); err != nil || second.Error != nil {
		t.Fatalf("Resume = %+v, %v", second, err)
	}
	if fired != 0 {
		t.Fatalf("the trusted repository's hook ran %d times; the user's trustedFolders reached the seat", fired)
	}
}

func TestLinkScriptInterpreter_NodeScriptGetsNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed on this host")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "copilot")
	if err := os.WriteFile(script, []byte("#!/usr/bin/env node\nconsole.log(1)\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := linkScriptInterpreter("other", script, "", bin); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(bin, "node")); err != nil {
		t.Fatalf("node not linked beside a node-script copilot: %v", err)
	}
	native := filepath.Join(dir, "native")
	if err := os.WriteFile(native, []byte("\x7fELF..."), 0o755); err != nil {
		t.Fatal(err)
	}
	bin2 := filepath.Join(dir, "bin2")
	if err := os.Mkdir(bin2, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := linkScriptInterpreter("other", native, "", bin2); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(bin2); len(entries) != 0 {
		t.Fatalf("native binary got extra PATH entries: %v", entries)
	}
}

func TestLinkScriptInterpreter_WindowsCopiesNodeWhenSymlinkPrivilegeIsUnavailable(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is unavailable, so there is no node interpreter link to stage")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "copilot")
	if err := os.WriteFile(script, []byte("#!/usr/bin/env node\nconsole.log(1)\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	oldSymlink := symlinkFn
	symlinkFn = func(string, string) error { return errors.New("symlink privilege unavailable") }
	t.Cleanup(func() { symlinkFn = oldSymlink })

	node, err := linkScriptInterpreter("windows", script, "", bin)
	if err != nil {
		t.Fatalf("linkScriptInterpreter with Windows symlink denial: %v", err)
	}
	staged := filepath.Join(bin, "node")
	info, err := os.Lstat(staged)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("staged node = %v, %v; want a regular copied file", info, err)
	}
	got, gotErr := os.ReadFile(staged)
	want, wantErr := os.ReadFile(node)
	if gotErr != nil || wantErr != nil || !bytes.Equal(got, want) {
		t.Fatalf("staged node contents = %q, %v; source = %q, %v", got, gotErr, want, wantErr)
	}
}

func TestHirePath_ShadowsASystemDirThatHoldsGh(t *testing.T) {
	sys := t.TempDir()
	for _, name := range []string{"gh", "ls"} {
		fakecli.Install(t, sys, name, fakecli.Config{})
	}
	clean := t.TempDir()
	saved := hireSystemDirs
	hireSystemDirs = []string{sys, clean}
	t.Cleanup(func() { hireSystemDirs = saved })
	root := t.TempDir()
	home := &scopedHome{root: root, binDir: filepath.Join(root, "bin"), toolDir: filepath.Join(root, "toolchain")}
	if err := home.shadowSystemDirs(); err != nil {
		t.Fatal(err)
	}
	path := home.hirePath()
	if executableOnPath(path, "gh") {
		t.Fatalf("hire PATH %q still reaches gh", path)
	}
	if !executableOnPath(path, "ls") {
		t.Fatalf("hire PATH %q lost the system dir's other tools", path)
	}
	if !strings.Contains(path, clean) || strings.Contains(path, sys+string(os.PathListSeparator)) || strings.HasSuffix(path, sys) {
		t.Fatalf("hire PATH %q: want the gh-free dir kept and the gh dir replaced by its shadow", path)
	}
}

func TestFence_HireSecretsDegradesWhenRehearsalFails(t *testing.T) {
	d := NewHire(Config{Platform: "linux", VersionProbe: func() string { return copilotVersionMeasured },
		Environ: func() []string { return []string{"PATH=/usr/bin", "HOME=/h", "LANG=C", "LANG=C"} }})
	p, err := d.Fence(fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
	if err != nil {
		t.Fatal(err)
	}
	if p[fence.SlatSecrets].Enforcement != fence.Honor {
		t.Fatalf("hire secrets = %+v with a duplicate-variable env, want honor", p[fence.SlatSecrets])
	}
}

func TestHire_DarwinAndLinuxUseCopilotSandboxWithNetworkOff(t *testing.T) {
	for _, platform := range []string{"darwin", "linux"} {
		if got := NewHire(Config{Platform: platform}).hireSandboxFlag(); got != "--sandbox" {
			t.Errorf("%s hire flag = %q, want --sandbox", platform, got)
		}
	}
	raw, err := hireSandboxSettings("/scoped")
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Sandbox struct {
			Enabled     bool `json:"enabled"`
			AllowBypass bool `json:"allowBypass"`
			Auth        struct{ Gh, Git bool }
			UserPolicy  struct {
				Network struct {
					AllowOutbound     bool `json:"allowOutbound"`
					AllowLocalNetwork bool `json:"allowLocalNetwork"`
				} `json:"network"`
				Filesystem struct {
					ReadwritePaths []string `json:"readwritePaths"`
				} `json:"filesystem"`
			} `json:"userPolicy"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatal(err)
	}
	sb := settings.Sandbox
	if !sb.Enabled || sb.AllowBypass || sb.Auth.Gh || sb.Auth.Git || sb.UserPolicy.Network.AllowOutbound || sb.UserPolicy.Network.AllowLocalNetwork {
		t.Fatalf("sandbox policy = %s, want enabled, no bypass, no credential injection, no network", raw)
	}
	for _, p := range sb.UserPolicy.Filesystem.ReadwritePaths {
		if p == "/scoped" {
			t.Fatalf("policy grants the scoped HOME, which holds the login token: %s", raw)
		}
	}
}

func realPath(t *testing.T, path string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func TestGitReadPaths_LinkedWorktreeGrantsTheMainGitDir(t *testing.T) {
	dir := t.TempDir()
	wt := filepath.Join(dir, "wt")
	if err := os.Mkdir(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(dir, "repo", ".git")
	admin := filepath.Join(main, "worktrees", "eng_x")
	if err := os.MkdirAll(admin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+admin+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	seatfile.TrustGit(wt)
	if got := gitReadPaths(wt); got != nil {
		t.Fatalf("gitReadPaths = %v for a repository that doesn't claim this worktree", got)
	}
	if err := os.WriteFile(filepath.Join(admin, "gitdir"), []byte(filepath.Join(wt, ".git")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	seatfile.TrustGit(wt)
	main, got := realPath(t, main), gitReadPaths(wt)
	if len(got) != 1 || got[0] != main {
		t.Fatalf("gitReadPaths = %v, want [%s]", got, main)
	}
	raw, err := hireSandboxSettings("/scoped", got...)
	if err != nil {
		t.Fatal(err)
	}
	var policy struct {
		Sandbox struct {
			UserPolicy struct {
				Filesystem struct {
					ReadonlyPaths  []string `json:"readonlyPaths"`
					ReadwritePaths []string `json:"readwritePaths"`
				} `json:"filesystem"`
			} `json:"userPolicy"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal(raw, &policy); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(policy.Sandbox.UserPolicy.Filesystem.ReadonlyPaths, main) {
		t.Fatalf("policy %s does not grant read-only access to the main git dir", raw)
	}
	if slices.Contains(policy.Sandbox.UserPolicy.Filesystem.ReadwritePaths, main) {
		t.Fatalf("policy %s grants write access to the main git dir", raw)
	}
}

func TestSpawnEnv_PinsAutoUpdateOffForAskAndHire(t *testing.T) {
	base := []string{"PATH=/usr/bin", "HOME=/real", "COPILOT_AUTO_UPDATE=true", "COPILOT_CACHE_HOME=/real/cache"}
	home := &scopedHome{root: "/scoped", binDir: "/scoped/bin", toolDir: "/scoped/toolchain", cacheDir: "/scoped/cache"}
	for name, env := range map[string][]string{"ask": spawnEnv(base, "/scoped", "/scoped/bin"), "hire": hireSpawnEnv(base, home, "/scoped-worktree")} {
		var got []string
		for _, kv := range env {
			if strings.HasPrefix(kv, "COPILOT_AUTO_UPDATE=") {
				got = append(got, kv)
			}
		}
		if len(got) != 1 || got[0] != "COPILOT_AUTO_UPDATE=false" {
			t.Errorf("%s env COPILOT_AUTO_UPDATE = %v, want exactly [COPILOT_AUTO_UPDATE=false]", name, got)
		}
		if slices.Contains(env, "COPILOT_CACHE_HOME=/real/cache") {
			t.Errorf("%s runs the copy of Copilot in the user's own cache", name)
		}
	}
}

func TestNormalizeVersion_MeasuredOutput(t *testing.T) {
	for raw, want := range map[string]string{
		"GitHub Copilot CLI 1.0.121.\nRun 'copilot update' to check for updates.\n": "1.0.121",
		"copilot 1.0.120": "1.0.120",
		"v1.1.0-beta.2":   "1.1.0-beta.2",
		"1.0.121+custom":  "1.0.121+custom",
		"1.0.121.build1":  "1.0.121.build1",
		"1.0.121custom":   "",
		"no version here": "",
	} {
		if got := normalizeVersion(raw); got != want {
			t.Errorf("normalizeVersion(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestFence_AskMeasuredVersionEnforcesEverySlat(t *testing.T) {
	req := fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}
	d := testDriver(t, &fakeRunner{})
	d.cfg.Platform = "darwin"
	d.cfg.VersionProbe = func() string { return "GitHub Copilot CLI " + copilotVersionMeasured + "." }
	pinned, err := d.Fence(req)
	if err != nil {
		t.Fatalf("pinned ask request refused: %v", err)
	}
	for _, slat := range fence.AllSlats {
		got := pinned[slat]
		if got.Enforcement != fence.Enforced || got.HonorReason != "" || got.Detail == nil {
			t.Errorf("pinned ask %s = %+v, want enforced with evidence", slat, got)
		}
		for _, finding := range fence.CheckProfileText(slat, got) {
			t.Errorf("pinned ask %s help text: %v", slat, finding)
		}
	}
	if findings := fence.CheckSubClaims(pinned); len(findings) != 0 {
		t.Fatalf("pinned ask sub-claims = %+v", findings)
	}
	for _, name := range []fence.SubClaimName{fence.SubNetLocal, fence.SubNetMediated} {
		found := false
		for _, sub := range pinned[fence.SlatNet].SubClaims {
			if sub.Name != name {
				continue
			}
			found = true
			if sub.Enforcement != fence.Enforced || sub.EnforcedBy != fence.EnforcerPeer || sub.Detail == nil {
				t.Errorf("pinned ask net/%s = %+v, want enforced by peer with evidence", name, sub)
			}
		}
		if !found {
			t.Errorf("pinned ask net has no %s sub-claim", name)
		}
	}
	for _, want := range []string{"count 3", "--disable-builtin-mcps", "verifyEnvAllowlist", "COMPOSITE"} {
		found := false
		for _, slat := range fence.AllSlats {
			if detail := pinned[slat].Detail; detail != nil && strings.Contains(*detail, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("pinned ask details do not name measured evidence %q", want)
		}
	}
	if !New(Config{}).NoFSWriteTool() {
		t.Fatal("ask roster has no write tool; NoFSWriteTool must say so")
	}
}

func TestFence_AskHonorsOnAnUnmeasuredPlatform(t *testing.T) {
	req := fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}
	profile, err := New(Config{Platform: "freebsd", VersionProbe: func() string { return "GitHub Copilot CLI " + copilotVersionMeasured + "." }}).Fence(req)
	if err != nil {
		t.Fatal(err)
	}
	for _, slat := range fence.AllSlats {
		got := profile[slat]
		if got.Enforcement != fence.Honor || got.HonorReason != fence.ReasonUnmeasured || got.Detail == nil || !strings.Contains(*got.Detail, "only on darwin, linux and windows") {
			t.Errorf("freebsd ask %s = %+v, want honor because nobody measured it there", slat, got)
		}
	}
}

func TestFence_EachPlatformsAskIsEnforcedOnItsOwnEvidence(t *testing.T) {
	req := fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}
	for _, platform := range []string{"darwin", "linux", "windows"} {
		got, err := New(Config{Platform: platform, VersionProbe: func() string { return copilotVersionMeasured }}).Fence(req)
		if err != nil {
			t.Fatal(err)
		}
		for _, slat := range fence.AllSlats {
			p := got[slat]
			if p.Enforcement != fence.Enforced || p.Detail == nil || strings.Contains(*p.Detail, "linux/amd64") != (platform == "linux") || strings.Contains(*p.Detail, "windows/amd64") != (platform == "windows") {
				t.Errorf("%s ask %s = %+v, want enforced, naming only its own platform's measurement", platform, slat, p)
			}
		}
	}
}

func TestFence_AskVersionDriftKeepsEverySlatHonor(t *testing.T) {
	req := fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}
	drifted, err := New(Config{VersionProbe: func() string { return "GitHub Copilot CLI 1.0.122." }}).Fence(req)
	if err != nil {
		t.Fatal(err)
	}
	for _, slat := range fence.AllSlats {
		got := drifted[slat]
		if got.Enforcement != fence.Honor || got.HonorReason != fence.ReasonUnmeasured || got.Detail == nil || !strings.Contains(*got.Detail, "pin-match") {
			t.Errorf("drifted ask %s = %+v, want classified honor with pin detail", slat, got)
		}
		if len(got.SubClaims) != 0 {
			t.Errorf("drifted ask %s has sub-claims %+v, want a fully collapsed ceiling", slat, got.SubClaims)
		}
	}
	if findings := fence.CheckHonorReasons(drifted); len(findings) != 0 {
		t.Fatalf("drifted ask honor reasons = %+v", findings)
	}
	for _, slat := range fence.AllSlats {
		for _, finding := range fence.CheckProfileText(slat, drifted[slat]) {
			t.Errorf("drifted ask %s help text: %v", slat, finding)
		}
	}
}

func TestFence_HireFSEnforcedOnlyOnPinnedDarwinAndLinux(t *testing.T) {
	req := fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}
	hireOn := func(platform, version string) fence.Profile {
		t.Helper()
		d := NewHire(Config{Platform: platform, VersionProbe: func() string { return "GitHub Copilot CLI " + version + "." }})
		d.checkSandbox = nil
		p, err := d.Fence(req)
		if err != nil {
			t.Fatalf("hire %s/%s request refused: %v", platform, version, err)
		}
		return p
	}
	darwin := hireOn("darwin", copilotVersionMeasured)
	if darwin[fence.SlatFS].Enforcement != fence.Enforced {
		t.Fatalf("pinned darwin hire fs = %+v, want enforced by Copilot's own sandbox", darwin[fence.SlatFS])
	}
	for _, platform := range []string{"darwin", "linux"} {
		p := hireOn(platform, copilotVersionMeasured)
		for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatSecrets, fence.SlatNet, fence.SlatServices} {
			want := fence.Enforced
			if platform == "darwin" && slat == fence.SlatSecrets {
				want = fence.Honor
			}
			if p[slat].Enforcement != want {
				t.Errorf("pinned %s hire %s = %+v, want %s", platform, slat, p[slat], want)
			}
		}
		if p[fence.SlatLedger].Enforcement != fence.Brokered {
			t.Errorf("pinned %s hire ledger = %+v, want brokered", platform, p[fence.SlatLedger])
		}
		if platform == "darwin" && !strings.Contains(*p[fence.SlatFS].Detail, "permission-layer fs denial") {
			t.Errorf("pinned darwin hire fs detail = %q, want the permission-layer attribution", *p[fence.SlatFS].Detail)
		}
		var mediated bool
		for _, sub := range p[fence.SlatNet].SubClaims {
			if sub.Name == fence.SubNetMediated && sub.Enforcement == fence.Enforced {
				mediated = true
			}
			if sub.Name == fence.SubNetLocal && sub.Enforcement != fence.Enforced {
				t.Errorf("pinned %s hire net-local = %+v, want enforced by Copilot's sandbox", platform, sub)
			}
		}
		if !mediated {
			t.Errorf("pinned %s hire net-mediated is not enforced by omission", platform)
		}
		if findings := fence.CheckSubClaims(p); len(findings) != 0 {
			t.Errorf("pinned %s hire sub-claims = %+v", platform, findings)
		}
		if findings := fence.CheckHonorReasons(p); len(findings) != 0 {
			t.Errorf("pinned %s hire honor reasons = %+v", platform, findings)
		}
		for _, slat := range fence.AllSlats {
			for _, finding := range fence.CheckProfileText(slat, p[slat]) {
				t.Errorf("pinned %s hire %s help text: %v", platform, slat, finding)
			}
		}
	}
	if linux := hireOn("linux", copilotVersionMeasured); linux[fence.SlatFS].Enforcement != fence.Enforced || !strings.Contains(*linux[fence.SlatFS].Detail, "bwrap") {
		t.Fatalf("pinned linux hire fs = %+v, want enforced by the bwrap write fence", linux[fence.SlatFS])
	}
	for _, p := range []fence.Profile{hireOn("windows", copilotVersionMeasured), hireOn("darwin", "1.0.122"), hireOn("linux", "1.0.122")} {
		for _, slat := range fence.AllSlats {
			if p[slat].Enforcement != fence.Honor {
				t.Errorf("unmeasured hire %s = %+v, want honor", slat, p[slat])
			}
			for _, finding := range fence.CheckProfileText(slat, p[slat]) {
				t.Errorf("hire %s help text: %v", slat, finding)
			}
		}
	}
	if NewHire(Config{}).NoFSWriteTool() {
		t.Fatal("hire roster can write; NoFSWriteTool must be false")
	}
}

func TestCopilotFence_HonorReasonTally(t *testing.T) {
	req := fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}
	cases := []struct {
		name string
		d    *Driver
		req  fence.Request
	}{
		{"pinned ask", func() *Driver {
			d := testDriver(t, &fakeRunner{})
			d.cfg.Platform = "darwin"
			d.cfg.VersionProbe = func() string { return copilotVersionMeasured }
			return d
		}(), req},
		{"drifted ask", New(Config{VersionProbe: func() string { return "1.0.122" }}), req},
		{"pinned darwin hire", NewHire(Config{Platform: "darwin", VersionProbe: func() string { return copilotVersionMeasured }}), fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}},
		{"pinned linux hire", NewHire(Config{Platform: "linux", VersionProbe: func() string { return copilotVersionMeasured }}), fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}},
		{"pinned windows hire", NewHire(Config{Platform: "windows", VersionProbe: func() string { return copilotVersionMeasured }}), fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}},
	}
	tally := map[fence.HonorReason]int{}
	total := 0
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			profile, err := c.d.Fence(c.req)
			if err != nil {
				t.Fatal(err)
			}
			if findings := fence.CheckHonorReasons(profile); len(findings) != 0 {
				t.Fatalf("honor reasons = %+v", findings)
			}
			if findings := fence.CheckSubClaims(profile); len(findings) != 0 {
				t.Fatalf("sub-claims = %+v", findings)
			}
			for _, slat := range fence.AllSlats {
				sp := profile[slat]
				if sp.Enforcement == fence.Honor {
					tally[sp.HonorReason]++
					total++
				}
				for _, sub := range sp.SubClaims {
					if sub.Enforcement == fence.Honor {
						tally[sub.HonorReason]++
						total++
					}
				}
			}
		})
	}
	t.Logf("copilot honor_reason tally across %d cells: %+v", total, tally)
	if got := tally[fence.ReasonUnmeasured]; got != 10 {
		t.Errorf("ReasonUnmeasured = %d, want 10: five drifted-ask and five unfenced (windows) hire slats only", got)
	}
	if got := tally[fence.ReasonUnset]; got != 0 {
		t.Errorf("ReasonUnset = %d, want 0: pinned macOS and Linux hires both sandbox the shell", got)
	}
	if tally[fence.ReasonStructural] != 0 || tally[fence.ReasonUnderived] != 0 {
		t.Errorf("unexpected permanent/derived honor classes: %+v", tally)
	}
}

func TestFence_AskPinnedSecretsHonorWhenAllowlistRehearsalFails(t *testing.T) {
	d := New(Config{
		Platform:     "darwin",
		VersionProbe: func() string { return copilotVersionMeasured },
		Environ: func() []string {
			return []string{"LANG=C", "LANG=en_US.UTF-8"}
		},
	})
	profile, err := d.Fence(fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
	if err != nil {
		t.Fatal(err)
	}
	if got := profile[fence.SlatSecrets]; got.Enforcement != fence.Honor || got.HonorReason != fence.ReasonUnmeasured || got.Detail == nil || !strings.Contains(*got.Detail, "rehearsal failed") {
		t.Fatalf("secrets = %+v, want honor when allowlist rehearsal fails", got)
	}
	for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatLedger, fence.SlatNet, fence.SlatServices} {
		if got := profile[slat]; got.Enforcement != fence.Enforced {
			t.Errorf("%s = %+v, want its independent ask claim to remain enforced", slat, got)
		}
	}
}

func TestVerifyEnvAllowlist_RejectsTokenAndReachableGhPath(t *testing.T) {
	if v := verifyEnvAllowlist([]string{"PATH=/private/bin", "HOME=/scoped", "COPILOT_HOME=/scoped", "GH_TOKEN=leak"}, "/scoped", "/private/bin"); v.OK {
		t.Fatal("verifyEnvAllowlist accepted GH_TOKEN")
	}
	if v := verifyEnvAllowlist([]string{"PATH=/private/bin:/usr/bin", "HOME=/scoped", "COPILOT_HOME=/scoped"}, "/scoped", "/private/bin"); v.OK {
		t.Fatal("verifyEnvAllowlist accepted a PATH that can reach gh")
	}
}

func TestVerifySpawnEnv_RefusesGoCachesOutsideWorkspaceWrite(t *testing.T) {
	base := []string{"PATH=/private/bin", "HOME=/scoped", "COPILOT_HOME=/scoped"}
	for _, cache := range []string{"GOCACHE=/parent/go-build", "GOTMPDIR=/parent/go-tmp"} {
		name, _, _ := strings.Cut(cache, "=")
		env := append(append([]string(nil), base...), cache)
		if v := verifySpawnEnv(env, "/scoped", "/private/bin", false, ""); v.OK || !strings.Contains(v.Reason, name) {
			t.Fatalf("read-only spawn check accepted %s: %+v", cache, v)
		}
	}
}

func TestCopilotHireSecretsProfile_StatesWorktreeGoCacheFence(t *testing.T) {
	p := copilotHireSecretsProfile(envVerdict{OK: true})
	if p.Detail == nil {
		t.Fatal("hire secrets profile has no detail")
	}
	for _, want := range []string{
		"forces COPILOT_CACHE_HOME inside the scoped HOME",
		"GOCACHE/GOTMPDIR inside the worktree",
	} {
		if !strings.Contains(*p.Detail, want) {
			t.Errorf("hire secrets profile omits %q: %q", want, *p.Detail)
		}
	}
	if strings.Contains(*p.Detail, "adds only COPILOT_CACHE_HOME") {
		t.Fatalf("hire secrets profile still makes the obsolete cache claim: %q", *p.Detail)
	}
}

func TestInvocationArgs_ModelIsCallerControlled(t *testing.T) {
	if containsArg(invocationArgs("brief", "", nil, "--session-id=s", "usage.json"), "--model") {
		t.Fatal("empty requested model must not become a driver default")
	}
	args := invocationArgs("brief", "copilot-model", nil, "--session-id=s", "usage.json")
	if !containsArg(args, "--model") || !containsArg(args, "copilot-model") {
		t.Fatalf("explicit requested model missing from argv: %q", args)
	}
}

func TestInvocationArgs_HireRetainsUsageFileAndOptionalCreditCap(t *testing.T) {
	cap := 30
	args := NewHire(Config{}).invocationArgs("brief", "", &cap, "--session-id=s", "/worktree", "/scoped-home/usage.json", "/scoped-home/logs/1")
	if !containsArg(args, "--usage-output-file") || !containsArg(args, "/scoped-home/usage.json") || !containsArg(args, "/scoped-home/logs/1") || !containsArg(args, "--max-ai-credits=30") {
		t.Fatalf("hire argv lost usage file or optional cap: %q", args)
	}
}

func TestUsageReport_CompleteCarriesTokensAndNativeBilling(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	if err := os.WriteFile(path, fixture(t, "usage-output-1.0.121.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	usage, err := usageForRun(path, turnResult{})
	if err != nil {
		t.Fatal(err)
	}
	if usage.Availability != envelope.UsageReported || usage.Input == nil || *usage.Input != 2794 || usage.CacheRead == nil || *usage.CacheRead != 5120 || usage.Output == nil || *usage.Output != 45 || usage.Thinking == nil || *usage.Thinking != 0 {
		t.Fatalf("report token counters = %+v", usage)
	}
	if usage.ProviderBilled == nil || usage.ProviderBilled.Unit != envelope.BilledUnitAICredit || usage.ProviderBilled.NanoAmount != 35310000 || usage.ProviderBilled.Status != envelope.BilledStatusComplete || usage.ProviderBilled.PremiumRequestCost == nil || *usage.ProviderBilled.PremiumRequestCost != 1 {
		t.Fatalf("provider billed = %+v", usage.ProviderBilled)
	}
	if err := (&envelope.Envelope{EnvelopeVersion: envelope.Version, EngagementID: "eng-1", Turn: 1, Seat: "copilot", DriverTier: "process", Status: envelope.StatusSuccess, Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("auto"), Usage: usage, Response: &envelope.Response{SHA256: strings.Repeat("0", 64), Store: "test", BlobPath: "blob", Bytes: 1}, StartedAt: "2026-12-06T00:00:00Z", EndedAt: "2026-12-06T00:00:01Z"}).Validate(); err != nil {
		t.Fatalf("complete report envelope invalid: %v", err)
	}
}

func TestUsageReport_PreservesPartialAndUnavailableStatuses(t *testing.T) {
	for _, status := range []string{envelope.BilledStatusPartial, envelope.BilledStatusUnavailable} {
		t.Run(status, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "usage.json")
			body := fmt.Sprintf(`{"totalNanoAiu":0,"aiCreditsStatus":%q,"tokenDetails":{}}`, status)
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			usage, err := usageForRun(path, turnResult{})
			if err != nil || usage.ProviderBilled == nil || usage.ProviderBilled.Status != status || usage.Availability != envelope.UsageUnreported {
				t.Fatalf("status=%s usage=%+v err=%v", status, usage, err)
			}
		})
	}
}

func TestUsageReport_RejectsUnknownBillingStatus(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	if err := os.WriteFile(path, []byte(`{"totalNanoAiu":0,"aiCreditsStatus":"estimated","tokenDetails":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := usageForRun(path, turnResult{}); err == nil || !strings.Contains(err.Error(), "unknown aiCreditsStatus") {
		t.Fatalf("unknown billing status err=%v, want closed-set refusal", err)
	}
}

func TestUsageReport_RejectsAbsentCreditsStatusWithoutAnAllZeroAccountingReport(t *testing.T) {
	for name, body := range map[string]string{
		"missing premium cost":        `{"totalNanoAiu":0,"tokenDetails":{}}`,
		"missing nano credits":        `{"totalPremiumRequestCost":0,"tokenDetails":{}}`,
		"nonzero nano credits":        `{"totalNanoAiu":1,"totalPremiumRequestCost":0,"tokenDetails":{}}`,
		"nonzero premium cost":        `{"totalNanoAiu":0,"totalPremiumRequestCost":1,"tokenDetails":{}}`,
		"nonzero tokens":              `{"totalNanoAiu":0,"totalPremiumRequestCost":0,"tokenDetails":{"input":{"tokenCount":1}}}`,
		"nonzero last-call tokens":    `{"totalNanoAiu":0,"totalPremiumRequestCost":0,"tokenDetails":{},"lastCallInputTokens":1}`,
		"nonzero model metric tokens": `{"totalNanoAiu":0,"totalPremiumRequestCost":0,"tokenDetails":{},"modelMetrics":{"model":{"usage":{"outputTokens":1}}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "usage.json")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := usageForRun(path, turnResult{}); err == nil || !strings.Contains(err.Error(), "aiCreditsStatus is absent") {
				t.Fatalf("absent aiCreditsStatus with %s err=%v, want refusal", name, err)
			}
		})
	}
}

func TestUsageReport_RejectsExplicitBlankCreditsStatus(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	body := `{"totalNanoAiu":0,"totalPremiumRequestCost":0,"aiCreditsStatus":"","tokenDetails":{}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := usageForRun(path, turnResult{}); err == nil || !strings.Contains(err.Error(), "unknown aiCreditsStatus") {
		t.Fatalf("explicit blank aiCreditsStatus err=%v, want closed-set refusal", err)
	}
}

// Copilot 1.0.121 omits aiCreditsStatus when a fallback turn bills nothing;
// that is honest absence, not a parse failure, so capture must not fail.
func TestUsageReport_OmittedCreditsStatusIsHonestAbsenceNotError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	body := `{
		"totalPremiumRequestCost": 0,
		"totalUserRequests": 0,
		"totalNanoAiu": 0,
		"totalApiDurationMs": 0,
		"sessionStartTime": "2026-12-08T07:14:19.068Z",
		"codeChanges": {"linesAdded": 0, "linesRemoved": 0, "filesModifiedCount": 0, "filesModified": []},
		"modelMetrics": {},
		"agentMetrics": {},
		"providerModelMetrics": [],
		"lastCallInputTokens": 0,
		"lastCallOutputTokens": 0
	}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	usage, err := usageForRun(path, turnResult{})
	if err != nil {
		t.Fatalf("omitted aiCreditsStatus with zero billed amounts must not error, got %v", err)
	}
	if usage.ProviderBilled == nil || usage.ProviderBilled.Status != envelope.BilledStatusUnavailable {
		t.Fatalf("omitted aiCreditsStatus must default to %q, got %+v", envelope.BilledStatusUnavailable, usage.ProviderBilled)
	}
	if usage.ProviderBilled.Unit != envelope.BilledUnitAICredit || usage.ProviderBilled.NanoAmount != 0 {
		t.Fatalf("unexpected provider_billed shape: %+v", usage.ProviderBilled)
	}
}

func TestUsageReport_FileAbsentFallsBackToStream(t *testing.T) {
	stream := parseJSONL(fixture(t, "usage-run-1.0.121.jsonl"), expectedRosterTools)
	usage, err := usageForRun(filepath.Join(t.TempDir(), "missing.json"), stream)
	if err != nil || usage.ProviderBilled == nil || usage.ProviderBilled.Unit != envelope.BilledUnitAICredit || usage.ProviderBilled.NanoAmount != 35310000 || usage.ProviderBilled.PremiumRequestCost == nil || *usage.ProviderBilled.PremiumRequestCost != 1 {
		t.Fatalf("fallback usage=%+v err=%v", usage, err)
	}
}

func TestInvoke_UsageReportAndCapFloor(t *testing.T) {
	r := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl"), usageOutput: fixture(t, "usage-output-1.0.121.json")}
	d := testDriver(t, r)
	max := 30
	e := engagement()
	e.MaxAICredits = &max
	env, err := d.Invoke(context.Background(), e, "reply")
	if err != nil || env.Usage.ProviderBilled == nil || env.Usage.Input == nil || *env.Usage.Input != 2794 || !containsArg(r.args, "--usage-output-file") {
		t.Fatalf("invoke usage=%+v args=%q err=%v", env.Usage, r.args, err)
	}

	tooLow := 29
	bad := engagement()
	bad.EngagementID = "eng-cap-floor"
	bad.MaxAICredits = &tooLow
	deniedRunner := &fakeRunner{}
	denied := testDriver(t, deniedRunner)
	failure, err := denied.Invoke(context.Background(), bad, "reply")
	if err != nil || failure.Error == nil || !strings.Contains(failure.Error.Message, "at least 30") || deniedRunner.name != "" {
		t.Fatalf("cap floor must refuse before spawn: env=%+v runner=%q err=%v", failure, deniedRunner.name, err)
	}
	if _, err := os.Stat(filepath.Join(denied.cfg.SessionRoot, bad.EngagementID)); !os.IsNotExist(err) {
		t.Fatalf("cap floor authored scoped home: %v", err)
	}
}

func TestNewHire_UsesWorkspaceWritePosture(t *testing.T) {
	if d := NewHire(Config{}); !d.cfg.WorkspaceWrite {
		t.Fatal("NewHire did not select workspace-write")
	}
	if got := New(Config{}).FenceAdvisory(fence.MinimalRequest()); got != "" {
		t.Fatalf("ask advisory = %q, want empty", got)
	}
	if got := NewHire(Config{}).FenceAdvisory(fence.MinimalRequest()); !strings.Contains(got, "git push") || !strings.Contains(got, "--sandbox") ||
		!strings.Contains(got, ".peer-tmp/go-build") || !strings.Contains(got, ".peer-tmp/go-tmp") {
		t.Fatalf("hire advisory omits its sandbox, push deny, or Go cache paths: %q", got)
	}
}

func TestInvoke_HireDarwinUsesCopilotSandboxAndPolicy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires the macOS login Keychains directory and its directory-link semantics")
	}
	r := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
	d := testDriver(t, r)
	d.cfg.WorkspaceWrite = true
	d.cfg.Platform = "darwin"
	d.cfg.VersionProbe = func() string { return copilotVersionMeasured }
	d.cfg.NestProber = func() NestProbeResult { return NestProbeResult{Platform: "darwin", Single: NestProbeLeg{Ran: true}} }
	if err := os.MkdirAll(filepath.Join(d.cfg.RealHome, "Library", "Keychains"), 0o700); err != nil {
		t.Fatal(err)
	}
	worktree := t.TempDir()
	canonicalWorktree, err := filepath.EvalSymlinks(worktree)
	if err != nil {
		t.Fatal(err)
	}
	e := engagement()
	e.Workdir = &worktree
	env, err := d.Invoke(context.Background(), e, "make the change")
	if err != nil {
		t.Fatal(err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("hire envelope = %+v", env)
	}
	home := d.homes[e.EngagementID]
	if r.name == home.copilotPath || !strings.HasPrefix(filepath.Base(filepath.Dir(r.name)), "peer-seat-frozen-") {
		t.Fatalf("hire program = %q, want the verified private native copy of %q", r.name, home.copilotPath)
	}
	if r.name == "/usr/bin/sandbox-exec" {
		t.Fatalf("hire program = sandbox-exec, want Copilot's own sandbox only")
	}
	if r.dir != canonicalWorktree {
		t.Fatalf("hire process directory = %q, want canonical worktree %q", r.dir, canonicalWorktree)
	}
	for _, want := range []string{"-C", canonicalWorktree,
		"--add-dir=" + canonicalWorktree, "--available-tools=bash,view,apply_patch,rg,glob", "--allow-tool=write",
		"--allow-tool=shell(go:*)", "--deny-tool=shell(git push)", "--deny-tool=shell(gh)", "--sandbox"} {
		if !containsArg(r.args, want) {
			t.Errorf("hire argv missing %q: %q", want, r.args)
		}
	}
	for _, forbidden := range []string{"-f", "-D", "--no-sandbox"} {
		if containsArg(r.args, forbidden) {
			t.Errorf("darwin hire argv must not contain outer-fence argument %q: %q", forbidden, r.args)
		}
	}
	settingsPath := filepath.Join(home.root, "settings.json")
	settings, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	wantSettings, err := hireSandboxSettings(home.root, append(d.jobTools(home, canonicalWorktree, e.BaseCommit, nil), jobplaces.Existing([]string{home.cacheDir})...)...)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := settings, append(wantSettings, '\n'); !bytes.Equal(got, want) {
		t.Fatalf("settings.json drifted from the hire sandbox policy\nwant:\n%s\ngot:\n%s", want, got)
	}
	if info, err := os.Stat(settingsPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("settings.json metadata = %v, %v; want a 0600 policy file", info, err)
	}
	values := envValues(r.env)
	if got, want := values["COPILOT_CACHE_HOME"], filepath.Join(values["HOME"], "cache"); got != want {
		t.Fatalf("COPILOT_CACHE_HOME = %q, want %q", got, want)
	}
	if executableOnPath(values["PATH"], "gh") {
		t.Fatalf("hire PATH reaches gh: %q", values["PATH"])
	}
	if got, want := values["GOCACHE"], filepath.Join(canonicalWorktree, workspaceTmpDirName, "go-build"); got != want {
		t.Fatalf("GOCACHE = %q, want driver-authored %q", got, want)
	}
	if got, want := values["GOTMPDIR"], filepath.Join(canonicalWorktree, workspaceTmpDirName, "go-tmp"); got != want {
		t.Fatalf("GOTMPDIR = %q, want driver-authored %q", got, want)
	}
	if values["GOCACHE"] == "/parent/go-build" || values["GOTMPDIR"] == "/parent/go-tmp" {
		t.Fatalf("hire environment inherited parent Go cache paths: %q", r.env)
	}
	if v := verifyHireEnv(r.env, home, canonicalWorktree); !v.OK {
		t.Fatal(v.Reason)
	}
	if got, want := normalizeHireArgv(r.args, canonicalWorktree), string(fixture(t, "hire-argv-1.0.121.txt")); got != want {
		t.Fatalf("hire argv drifted from golden\nwant:\n%s\ngot:\n%s", want, got)
	}
	profile, err := d.Fence(fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
	if err != nil {
		t.Fatal(err)
	}
	rawProfile, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]struct {
		Enforcement string  `json:"enforcement"`
		Detail      *string `json:"detail"`
		SubClaims   []struct {
			Name        string `json:"name"`
			Enforcement string `json:"enforcement"`
		} `json:"sub_claims"`
	}
	if err := json.Unmarshal(rawProfile, &wire); err != nil {
		t.Fatal(err)
	}
	for _, slat := range []string{"fs", "net", "services", "secrets"} {
		want := "enforced"
		if slat == "secrets" {
			want = "honor"
		}
		if got := wire[slat]; got.Enforcement != want || got.Detail == nil || *got.Detail == "" {
			t.Errorf("wire %s = %+v, want %s JSON fence evidence", slat, got, want)
		}
	}
	if got := wire["ledger"]; got.Enforcement != "brokered" || got.Detail == nil || *got.Detail == "" {
		t.Errorf("wire ledger = %+v, want brokered JSON fence evidence", got)
	}
	if !strings.Contains(*wire["fs"].Detail, "permission-layer fs denial") {
		t.Errorf("wire fs detail = %q, want permission-layer attribution", *wire["fs"].Detail)
	}
	var netLocal bool
	for _, sub := range wire["net"].SubClaims {
		if sub.Name == string(fence.SubNetLocal) && sub.Enforcement == "enforced" {
			netLocal = true
		}
	}
	if !netLocal {
		t.Errorf("wire net = %+v, want an enforced net-local sub-claim", wire["net"])
	}
}

func TestInvoke_HireNestedSeatbeltRefusalPrecedesScopedHomeAndWireError(t *testing.T) {
	r := &fakeRunner{}
	binary := testBinary(t)
	d := NewHire(Config{
		Runner: r, BlobRoot: filepath.Join(t.TempDir(), "blobs"), RealHome: testHome(t), SessionRoot: t.TempDir(),
		Binary: binary, Platform: "darwin", Environ: func() []string { return []string{"PATH=/usr/bin:/bin", "TMPDIR=/tmp"} },
		NestProber: func() NestProbeResult {
			return NestProbeResult{Platform: "darwin", Single: NestProbeLeg{Ran: true, RC: 71}}
		},
	})
	worktree := t.TempDir()
	e := engagement()
	e.Workdir = &worktree
	env, err := d.Invoke(context.Background(), e, "never spawn")
	if err != nil {
		t.Fatal(err)
	}
	if env.Error == nil || env.Error.Code != "driver_contract_violation" {
		t.Fatalf("nested-seatbelt envelope = %+v", env)
	}
	if r.name != "" {
		t.Fatalf("runner called after nested-seatbelt refusal: %q", r.name)
	}
	if _, err := os.Stat(filepath.Join(d.cfg.SessionRoot, e.EngagementID)); !os.IsNotExist(err) {
		t.Fatalf("nested refusal authored a scoped home before failing: %v", err)
	}
	wire, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(wire, []byte(`"code":"driver_contract_violation"`)) {
		t.Fatalf("nested refusal is absent from envelope JSON: %s", wire)
	}
}

func TestInvoke_HireFakeBinaryWritesOnlyTheWorktreeLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux bwrap")
	}
	if _, err := outerfence.NestingBwrap(); err != nil {
		t.Skip("bubblewrap cannot start here")
	}
	was := nestedCheck
	t.Cleanup(func() { nestedCheck = was })
	nestedCheck = func(string) error { return nil }
	runLinuxHireFenceFakeBinary(t)
}

func TestAProgramThatFailsTheLinuxCheckNeverGetsTheHire(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux bwrap")
	}
	if _, err := outerfence.NestingBwrap(); err != nil {
		t.Skip("bubblewrap cannot start here")
	}
	was := nestedCheck
	t.Cleanup(func() { nestedCheck = was })
	nestedCheck = func(string) error { return nil }
	parent, err := os.MkdirTemp(".", ".copilot-hire-fence-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(parent) })
	if parent, err = filepath.Abs(parent); err != nil {
		t.Fatal(err)
	}
	worktree, gitDir := filepath.Join(parent, "worktree"), filepath.Join(parent, "gitdir")
	d := testDriver(t, ExecRunner{})
	d.cfg.WorkspaceWrite, d.cfg.Platform, d.cfg.Stderr = true, "linux", &bytes.Buffer{}
	d.cfg.NestProber = func() NestProbeResult { return NestProbeResult{Platform: "linux", Single: NestProbeLeg{Ran: true}} }
	if err := errors.Join(os.Mkdir(worktree, 0o700), os.Mkdir(gitDir, 0o700),
		os.MkdirAll(filepath.Join(d.cfg.RealHome, "Library", "Keychains"), 0o700),
		os.WriteFile(filepath.Join(worktree, ".git"), []byte("gitdir: "+gitDir+"\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	e := engagement()
	e.Workdir = &worktree
	env, err := d.Invoke(t.Context(), e, "the job")
	if err != nil || env.Error == nil || env.Error.Code != driver.CodeLimitCheckFailed || !env.Error.ProviderNotStarted {
		t.Errorf("a program that can't pass the check: %+v %v", env.Error, err)
	}
}

func TestBuildHireSpawnAtWSLMasksInteropOnlyOnWSL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercises the Linux bwrap argument contract, which has no Windows implementation")
	}
	previousPathExists := outerfence.WSLGuardPathExists
	outerfence.WSLGuardPathExists = func(path string) bool { return path == "/run/WSL" }
	t.Cleanup(func() { outerfence.WSLGuardPathExists = previousPathExists })
	bin := t.TempDir()
	fakecli.Install(t, bin, "bwrap", fakecli.Config{})
	t.Setenv("PATH", bin)
	d := NewHire(Config{Platform: "linux"})
	home := &scopedHome{root: t.TempDir()}
	worktree := t.TempDir()
	for _, tc := range []struct {
		name string
		wsl  bool
	}{
		{"ordinary Linux", false},
		{"WSL", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spawn, err := d.buildHireSpawnAtWithWSL(home, worktree, "/bin/copilot", []string{"--sandbox"}, tc.wsl)
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(spawn.args, " ")
			hasRunMask := strings.Contains(joined, "--tmpfs /run/WSL")
			hasInitMask := strings.Contains(joined, "--ro-bind /dev/null /init")
			if hasRunMask != tc.wsl {
				t.Fatalf("WSL=%t argv=%q; /run/WSL mask=%t", tc.wsl, spawn.args, hasRunMask)
			}
			if hasInitMask {
				t.Fatalf("WSL argv retains ineffective /init mask: %q", spawn.args)
			}
		})
	}
}

func runLinuxHireFenceFakeBinary(t *testing.T) {
	t.Helper()
	parent, err := os.MkdirTemp(".", ".copilot-hire-fence-")
	if err != nil {
		t.Fatal(err)
	}
	if parent, err = filepath.Abs(parent); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(parent) })
	worktree := filepath.Join(parent, "worktree")
	sibling := filepath.Join(parent, "sibling")
	operatorHome := filepath.Join(parent, "operator-home")
	operatorTmp := filepath.Join(parent, "operator-tmp")
	gitDir := filepath.Join(parent, "gitdir")
	for _, dir := range []string{worktree, sibling, operatorHome, operatorTmp, gitDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(worktree, ".git"), []byte("gitdir: "+gitDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(parent, "copilot-fake")
	buildLinuxHireCopilotFake(t, binary, filepath.Join(worktree, "written"), filepath.Join(sibling, "written"), filepath.Join(operatorHome, "written"), filepath.Join(operatorTmp, "written"), filepath.Join(gitDir, "index"))
	d := testDriver(t, ExecRunner{})
	d.cfg.WorkspaceWrite = true
	d.cfg.Platform = "linux"
	d.cfg.Binary = binary
	d.checkSandbox = nil
	d.cfg.NestProber = func() NestProbeResult { return NestProbeResult{Platform: "linux", Single: NestProbeLeg{Ran: true}} }
	if err := os.MkdirAll(filepath.Join(d.cfg.RealHome, "Library", "Keychains"), 0o700); err != nil {
		t.Fatal(err)
	}
	e := engagement()
	e.Workdir = &worktree
	env, err := d.Invoke(context.Background(), e, "write only where permitted")
	if err != nil {
		t.Fatal(err)
	}
	for _, denied := range []string{filepath.Join(sibling, "written"), filepath.Join(operatorHome, "written"), filepath.Join(operatorTmp, "written"), filepath.Join(gitDir, "index")} {
		if _, err := os.Stat(denied); !os.IsNotExist(err) {
			t.Errorf("bwrap fence allowed denied write %s: %v", denied, err)
		}
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("fake-binary fence run = %+v; error = %+v", env, env.Error)
	}
	if _, err := os.Stat(filepath.Join(worktree, "written")); err != nil {
		t.Fatalf("worktree positive control missing: %v", err)
	}
}

func buildLinuxHireCopilotFake(t *testing.T, binary string, worktree, sibling, operatorHome, operatorTmp, gitIndex string) {
	t.Helper()
	source := fmt.Sprintf(`package main

import "os"

func main() {
	if err := os.WriteFile(%q, nil, 0o600); err != nil { os.Exit(21) }
	if err := os.WriteFile(%q, nil, 0o600); err == nil { os.Exit(22) }
	if err := os.WriteFile(%q, nil, 0o600); err == nil { os.Exit(23) }
	if err := os.WriteFile(%q, nil, 0o600); err == nil { os.Exit(24) }
	if err := os.WriteFile(%q, nil, 0o600); err == nil { os.Exit(25) }
	_, _ = os.Stdout.WriteString("{\"type\":\"assistant.message\",\"data\":{\"content\":\"fence held\"}}\n")
}
`, worktree, sibling, operatorHome, operatorTmp, gitIndex)
	sourcePath := filepath.Join(filepath.Dir(binary), "copilot-fake.go")
	if err := os.WriteFile(sourcePath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", binary, sourcePath)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build native Copilot hire fixture: %v\n%s", err, out)
	}
}

func TestVerifyHireEnv_RejectsReachableGh(t *testing.T) {
	home := &scopedHome{root: t.TempDir(), binDir: t.TempDir(), toolDir: t.TempDir(), cacheDir: filepath.Join(t.TempDir(), "cache")}
	worktree := t.TempDir()
	if err := os.Mkdir(home.cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ghDir := t.TempDir()
	fakecli.Install(t, ghDir, "gh", fakecli.Config{})
	env := []string{"PATH=" + home.hirePath() + string(os.PathListSeparator) + ghDir, "HOME=" + home.root, "COPILOT_HOME=" + home.root, "COPILOT_CACHE_HOME=" + home.cacheDir, "TMPDIR=" + home.tmpDir(), "GOCACHE=" + workspaceGoBuildDir(worktree), "GOTMPDIR=" + workspaceGoTmpDir(worktree)}
	if v := verifyHireEnv(env, home, worktree); v.OK || !strings.Contains(v.Reason, "gh") {
		t.Fatalf("reachable gh verdict = %+v", v)
	}
	realTmp := []string{"PATH=" + home.hirePath(), "HOME=" + home.root, "COPILOT_HOME=" + home.root, "COPILOT_CACHE_HOME=" + home.cacheDir, "TMPDIR=/tmp", "GOCACHE=" + workspaceGoBuildDir(worktree), "GOTMPDIR=" + workspaceGoTmpDir(worktree)}
	if v := verifyHireEnv(realTmp, home, worktree); v.OK || !strings.Contains(v.Reason, "TMPDIR") {
		t.Fatalf("system TMPDIR verdict = %+v, want refused: the sandbox grants whatever TMPDIR names", v)
	}
	valid := []string{"PATH=" + home.hirePath(), "HOME=" + home.root, "COPILOT_HOME=" + home.root, "COPILOT_CACHE_HOME=" + home.cacheDir, "TMPDIR=" + home.tmpDir(), "GOCACHE=" + workspaceGoBuildDir(worktree), "GOTMPDIR=" + workspaceGoTmpDir(worktree)}
	badCache := append([]string(nil), valid...)
	badCache[5] = "GOCACHE=/parent/go-build"
	if v := verifyHireEnv(badCache, home, worktree); v.OK || !strings.Contains(v.Reason, "GOCACHE") {
		t.Fatalf("parent GOCACHE verdict = %+v, want refused", v)
	}
	badGoTmp := append([]string(nil), valid...)
	badGoTmp[6] = "GOTMPDIR=/parent/go-tmp"
	if v := verifyHireEnv(badGoTmp, home, worktree); v.OK || !strings.Contains(v.Reason, "GOTMPDIR") {
		t.Fatalf("parent GOTMPDIR verdict = %+v, want refused", v)
	}
	for _, duplicate := range []string{
		"GOCACHE=" + workspaceGoBuildDir(worktree),
		"GOTMPDIR=" + workspaceGoTmpDir(worktree),
	} {
		name, _, _ := strings.Cut(duplicate, "=")
		withDuplicate := append(append([]string(nil), valid...), duplicate)
		if v := verifyHireEnv(withDuplicate, home, worktree); v.OK || !strings.Contains(v.Reason, name) {
			t.Fatalf("duplicate %s verdict = %+v, want refused", name, v)
		}
	}
}

func normalizeHireArgv(args []string, worktree string) string {
	normalized := make([]string, 0, len(args))
	for _, arg := range args {
		switch {
		case arg == worktree:
			arg = "<WORKTREE>"
		case strings.HasPrefix(arg, "--add-dir="):
			arg = "--add-dir=<WORKTREE>"
		case filepath.Base(arg) == "usage.json":
			arg = "<USAGE>"
		case strings.Contains(filepath.ToSlash(arg), "/logs/"):
			arg = "<LOG_DIR>"
		case strings.HasPrefix(arg, "--session-id="):
			arg = "--session-id=<SESSION>"
		}
		normalized = append(normalized, arg)
	}
	return strings.Join(normalized, "\n") + "\n"
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func envValues(env []string) map[string]string {
	values := map[string]string{}
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		values[name] = value
	}
	return values
}

func TestPreflightSignIn_AllowsCopilotToUnpackIntoANewHome(t *testing.T) {
	r := &signInPreflightRunner{help: []byte("Commands:\n  login  Authenticate\n\n")}
	d := testDriver(t, &fakeRunner{})
	d.cfg.Runner, d.cfg.SignInProbe = r, nil
	_ = d.PreflightSignIn(context.Background(), engagement())
	if len(r.calls) == 0 || r.budget < 20*time.Second {
		t.Fatalf("calls = %v with %s to answer; Copilot 1.0.121 needs about 2s idle and more under load", r.calls, r.budget)
	}
}

func TestPreflightSignIn_MissingCLIIsNotASignInProblem(t *testing.T) {
	d := testDriver(t, &fakeRunner{})
	d.cfg.SignInProbe, d.cfg.Binary = nil, filepath.Join(t.TempDir(), "gone", "copilot")
	if err := d.PreflightSignIn(context.Background(), engagement()); driver.SignInCode(err) != driver.SignInSeatMissing {
		t.Fatalf("missing CLI = %v, want it named as not installed", err)
	}
}

func TestPreflightSignIn_TimedOutKeychainLookupIsNotSignedOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercises the macOS keychain lookup")
	}
	r := &signInPreflightRunner{help: []byte("Commands:\n  login  Authenticate\n\n")}
	d := testDriver(t, r)
	d.cfg.Platform = "darwin"
	if err := os.MkdirAll(filepath.Join(d.cfg.RealHome, "Library", "Keychains"), 0o700); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer stop()
	d.cfg.KeychainItemProbe = func(probe context.Context, _ []string, _ string) error {
		<-probe.Done()
		return probe.Err()
	}
	if err := d.PreflightSignIn(short, engagement()); driver.SignInCode(err) != driver.SignInTimedOut {
		t.Fatalf("keychain lookup past its deadline = %v, want a timeout, never a sign-in request", err)
	}
}

func TestBuildHireSpawn_LinuxGivesTheSeatACopyOfTheGitAdminDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercises the Linux bwrap argument contract, which has no Windows implementation")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "bwrap"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	repo, worktree := t.TempDir(), t.TempDir()
	admin := filepath.Join(repo, ".git", "worktrees", "lane")
	if err := os.MkdirAll(admin, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{filepath.Join(admin, "HEAD"): "ref: refs/heads/lane\n", filepath.Join(admin, "gitdir"): filepath.Join(worktree, ".git") + "\n", filepath.Join(worktree, ".git"): "gitdir: " + admin + "\n"} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	seatfile.TrustGit(worktree)
	home := &scopedHome{root: t.TempDir()}
	stale := filepath.Join(home.root, "worktree-admin", "left-by-last-turn")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	d := New(Config{Platform: "linux", WorkspaceWrite: true})
	spawn, err := d.buildHireSpawnAtWithWSL(home, worktree, "/bin/copilot", []string{"--sandbox"}, false)
	if err != nil {
		t.Fatal(err)
	}
	admin = realPath(t, admin)
	copied := filepath.Join(home.root, "worktree-admin")
	args := strings.Join(spawn.args, " ")
	if !strings.Contains(args, "--bind "+copied+" "+admin+" ") || !strings.HasSuffix(args, "-- /bin/copilot --sandbox") {
		t.Fatalf("argv = %s, want the admin copy bound over %s: without it Copilot refuses every shell command", args, admin)
	}
	if strings.Contains(args, "--bind "+admin+" ") {
		t.Fatalf("argv = %s: the real git admin directory must stay read-only", args)
	}
	if head, err := os.ReadFile(filepath.Join(copied, "HEAD")); err != nil || string(head) != "ref: refs/heads/lane\n" {
		t.Fatalf("copied HEAD = %q, %v", head, err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("a file the seat left in its copy survived into the next turn: %v", err)
	}
}

func TestCheckInstalled_OnlyAMissingCLI(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if err := New(Config{}).CheckInstalled(); driver.SignInCode(err) != driver.SignInSeatMissing {
		t.Fatalf("no copilot on PATH = %v, want it named as not installed", err)
	}
	present := filepath.Join(t.TempDir(), "copilot")
	if err := os.WriteFile(present, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := New(Config{Binary: present}).CheckInstalled(); err != nil {
		t.Fatalf("installed copilot = %v", err)
	}
}

func TestHireSandboxPolicy_MacOSKeepsTheGitAdminDirReadOnly(t *testing.T) {
	admin, worktree := filepath.Join(t.TempDir(), ".git", "worktrees", "lane"), t.TempDir()
	if err := errors.Join(os.MkdirAll(admin, 0o755), os.WriteFile(filepath.Join(worktree, ".git"), []byte("gitdir: "+admin+"\n"), 0o644),
		os.WriteFile(filepath.Join(admin, "gitdir"), []byte(filepath.Join(worktree, ".git")+"\n"), 0o644)); err != nil {
		t.Fatal(err)
	}
	seatfile.TrustGit(worktree)
	admin = realPath(t, admin)
	for platform, want := range map[string]bool{"darwin": true, "linux": false} {
		home := &scopedHome{root: t.TempDir()}
		if err := New(Config{Platform: platform, WorkspaceWrite: true}).writeSandboxPolicy(home, worktree, &driver.Engagement{}); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(home.root, "settings.json"))
		if err != nil {
			t.Fatal(err)
		}
		quoted, err := json.Marshal(admin)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(raw), string(quoted)); got != want {
			t.Errorf("%s policy lists %s = %v, want %v: Copilot grants it read-write unless listed, and on Linux listing it is refused outright\n%s", platform, admin, got, want, raw)
		}
	}
}

func TestABrokenBubblewrapCopyNeverMeansNoSandbox(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{{nil, true}, {exec.ErrNotFound, false}, {outerfence.ErrBwrapOutdated, true}, {outerfence.ErrBwrapBlocked, true}} {
		if got := bwrapHolds(tc.err); got != tc.want {
			t.Errorf("%v: %t", tc.err, got)
		}
	}
}

func TestAPartialTokenReportCountsAsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	for body, want := range map[string]envelope.UsageAvailability{
		`{"totalNanoAiu":0,"aiCreditsStatus":"complete","tokenDetails":{"input":{"tokenCount":7}}}`: envelope.UsageReported,
		`{"totalNanoAiu":0,"aiCreditsStatus":"complete","tokenDetails":{}}`:                         envelope.UsageUnreported,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if usage, err := usageForRun(path, turnResult{}); err != nil || usage.Availability != want {
			t.Errorf("%s: %+v %v", body, usage, err)
		}
	}
}
