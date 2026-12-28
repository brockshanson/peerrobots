package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

type fakeRunner struct {
	stdout       []byte
	stderr       string
	err          error
	mutatePinned func(string) error
	seatResolver func(string) string

	gotArgs []string
	gotName string
	gotDir  string
	gotEnv  []string

	simulatedPid   int
	gotPidCBCalled bool
}

func (f *fakeRunner) SeatExecutable(command string) string {
	if f.seatResolver != nil {
		return f.seatResolver(command)
	}
	return os.Args[0]
}

func (f *fakeRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, pidCB func(int)) ([]byte, error) {
	f.gotName = name
	f.gotArgs = args
	f.gotDir = dir
	f.gotEnv = env
	if f.mutatePinned != nil {
		if err := f.mutatePinned(name); err != nil {
			return nil, err
		}
	}
	if f.stderr != "" && stderrW != nil {
		_, _ = stderrW.WriteString(f.stderr)
	}
	if pidCB != nil {
		f.gotPidCBCalled = true
		pidCB(f.simulatedPid)
	}
	return f.stdout, f.err
}

func TestInvokeRunsPinnedNativeSeatAfterSecretFinalizer(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	runner := &fakeRunner{stdout: []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus", "sess-1", "claude-opus", "sess-1"))}
	d := New(Config{Runner: runner, BlobRoot: t.TempDir(), Environ: func() []string { return []string{"PATH=/usr/bin", "HOME=/fixture"} }})
	if _, err := d.Invoke(context.Background(), testEngagement(), "offline"); err != nil {
		t.Fatal(err)
	}
	if runner.gotName == "claude" || !strings.HasPrefix(filepath.Base(filepath.Dir(runner.gotName)), "peer-seat-frozen-") {
		t.Fatalf("runner received %q, want the shared verified native copy", runner.gotName)
	}
}

func argValue(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func testEngagement() *driver.Engagement {
	return &driver.Engagement{EngagementID: "eng_test", Seat: "claude", ModelRequested: "opus", Turn: 1}
}

const okEnvelopeFmt = `[
  {"type":"system","subtype":"init","session_id":%q,"model":%q},
  {"type":"assistant","session_id":%q,"message":{"model":%q,"content":[{"type":"text","text":"a real review body"}]}},
  {"type":"result","subtype":"success","is_error":false,"result":"a real review body","session_id":%q}
]`

func TestInvoke_HappyPath_ModelVerified(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1"))
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("expected success, got %s (%+v)", env.Status, env.Error)
	}
	if env.Model.Verification != envelope.Observed {
		t.Fatalf("expected observed verification, got %s", env.Model.Verification)
	}
	if env.Continuation.Kind != "session" || env.Continuation.ID == nil || *env.Continuation.ID != "sess-1" {
		t.Fatalf("expected session continuation sess-1, got %+v", env.Continuation)
	}
	if env.Response == nil {
		t.Fatal("expected a response blob reference")
	}
}

func TestFinishInvoke_LoginURLPreservesCapturedWirePayload(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1"))
	d := New(Config{BlobRoot: filepath.Join(root, "blobs")})
	now := time.Now().UTC()
	env := d.finishInvoke(testEngagement(), "opus", now, now, stdout, &signin.LoginURLError{}, &bytes.Buffer{}, nil)
	if env.Error == nil || env.Error.Code != signin.Code || env.Response == nil {
		t.Fatalf("login URL envelope = %+v", env)
	}
	body, err := os.ReadFile(env.Response.BlobPath)
	if err != nil || string(body) != "a real review body" {
		t.Fatalf("preserved payload = %q, err=%v", body, err)
	}
	wire, err := json.Marshal(env)
	if err != nil || !bytes.Contains(wire, []byte(`"code":"seat_signed_out"`)) {
		t.Fatalf("envelope JSON = %s, err=%v", wire, err)
	}
}

func TestSecretsEnv_BrowserNoopRehearsalAndSpawn(t *testing.T) {
	for _, tc := range []struct {
		platform string
		browser  string
		present  bool
	}{
		{platform: "linux", browser: signin.BrowserNoop, present: true},
		{platform: "darwin"},
	} {
		t.Run(tc.platform, func(t *testing.T) {
			d := New(Config{
				Platform: tc.platform,
				Environ: func() []string {
					return []string{"PATH=/usr/bin", "HOME=/home/user", "BROWSER=firefox"}
				},
			})
			env := d.spawnEnv()
			values := map[string]string{}
			for _, kv := range env {
				name, value, _ := strings.Cut(kv, "=")
				values[name] = value
			}
			got, found := values["BROWSER"]
			if found != tc.present || got != tc.browser {
				t.Fatalf("spawnEnv BROWSER = %q, present=%v; want %q, present=%v", got, found, tc.browser, tc.present)
			}
			if verdict := d.secretsVerdict(); !verdict.Verified {
				t.Fatalf("Fence rehearsal rejected spawn environment: %s", verdict.Reason)
			}
			if err := verifyEnvAllowlistForPlatform(append(env, "BROWSER=firefox"), tc.platform); err == nil {
				t.Fatal("allowlist accepted an unsanitized BROWSER")
			}
		})
	}
}

func TestInvokeRecordsSpawnIdentityInsteadOfFenceIdentity(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "claude-fence")
	second := filepath.Join(root, "claude-spawn")
	for path, data := range map[string][]byte{
		first:  []byte("\x7fELFclaude fence binary"),
		second: []byte("\x7fELFclaude spawn binary"),
	} {
		if err := os.WriteFile(path, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	configRoot := filepath.Join(root, "config")
	writeClaudeSeatPath(t, configRoot, first)
	runner := &fakeRunner{stdout: []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1")), seatResolver: func(command string) string { return command }}
	d := New(Config{
		Runner: runner, BlobRoot: filepath.Join(root, "blobs"), VersionProbe: func() string { return "2.1.223" },
		Getenv: func(key string) string {
			if key == "XDG_CONFIG_HOME" {
				return configRoot
			}
			return ""
		},
		Environ: func() []string {
			return []string{"PATH=/usr/bin", "HOME=" + root, "USER=tester", "ANTHROPIC_API_KEY=only-in-config-environ"}
		},
	})
	if _, err := d.Fence(fence.MinimalRequest()); err != nil {
		t.Fatalf("Fence: %v", err)
	}
	fenceIdentity := d.SeatIdentity()
	if fenceIdentity.SHA256 == nil {
		t.Fatalf("Fence did not record its selected executable: %+v", fenceIdentity)
	}
	writeClaudeSeatPath(t, configRoot, second)
	if _, err := d.Invoke(context.Background(), testEngagement(), "review this"); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	spawnIdentity := d.SeatIdentity()
	if spawnIdentity.SHA256 == nil || *spawnIdentity.SHA256 == *fenceIdentity.SHA256 {
		t.Fatalf("spawn identity = %+v, want a digest for the post-fence selected binary rather than %+v", spawnIdentity, fenceIdentity)
	}
	if spawnIdentity.Version != nil {
		t.Fatalf("spawn identity paired the fence binary's version with a changed spawn executable: %+v", spawnIdentity)
	}
	if got := spawnIdentity.AuthSource; got != "claude_config_login" {
		t.Fatalf("Claude auth source = %q, want claude_config_login after the seat drops the caller API key", got)
	}
	if containsEnv(runner.gotEnv, "ANTHROPIC_API_KEY=only-in-config-environ") {
		t.Fatalf("runner environment forwarded the caller API key: %v", runner.gotEnv)
	}
}

func TestInvokeAndResumeRefuseSamePathChangedFenceBinaryBeforeRunner(t *testing.T) {
	root := t.TempDir()
	seat := filepath.Join(root, "claude-seat")
	original := []byte("\x7fELFclaude fence binary")
	changed := []byte("\x7fELFclaude changed binary")
	if err := os.WriteFile(seat, original, 0o755); err != nil {
		t.Fatal(err)
	}
	configRoot := filepath.Join(root, "config")
	writeClaudeSeatPath(t, configRoot, seat)
	runner := &fakeRunner{stdout: []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1")), seatResolver: func(command string) string { return command }}
	d := New(Config{
		Runner: runner, BlobRoot: filepath.Join(root, "blobs"), VersionProbe: func() string { return "2.1.223" },
		Getenv: func(key string) string {
			if key == "XDG_CONFIG_HOME" {
				return configRoot
			}
			return ""
		},
		Environ: func() []string { return []string{"PATH=/usr/bin", "HOME=" + root, "USER=tester"} },
	})

	assertRefused := func(t *testing.T, call func() (*envelope.Envelope, error)) {
		t.Helper()
		env, err := call()
		if err != nil {
			t.Fatalf("seat call returned Go error: %v", err)
		}
		if env.Error == nil || !strings.Contains(env.Error.Message, "changed since Fence") {
			t.Fatalf("changed same-path binary envelope = %#v", env)
		}
		if runner.gotName != "" {
			t.Fatal("provider runner started after the Fence-time source hash changed")
		}
	}

	if _, err := d.Fence(fence.MinimalRequest()); err != nil {
		t.Fatalf("Fence: %v", err)
	}
	if err := os.WriteFile(seat, changed, 0o755); err != nil {
		t.Fatal(err)
	}
	assertRefused(t, func() (*envelope.Envelope, error) {
		return d.Invoke(context.Background(), &driver.Engagement{EngagementID: "changed-invoke", Seat: "claude", ModelRequested: "opus", Turn: 1}, "offline")
	})

	if err := os.WriteFile(seat, original, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Fence(fence.MinimalRequest()); err != nil {
		t.Fatalf("resume Fence: %v", err)
	}
	if err := os.WriteFile(seat, changed, 0o755); err != nil {
		t.Fatal(err)
	}
	threadID := "session-changed-binary"
	assertRefused(t, func() (*envelope.Envelope, error) {
		return d.Resume(context.Background(), &driver.Engagement{
			EngagementID: "changed-resume", Seat: "claude", ModelRequested: "opus", Turn: 2,
			Continuation: &driver.EngagementContinuation{Kind: "session", ID: &threadID},
		}, "offline")
	})
}

func TestInvokeAndResumeDowngradeFenceAfterPinnedCopyChanges(t *testing.T) {
	root := t.TempDir()
	seat := filepath.Join(root, "claude-seat")
	if err := os.WriteFile(seat, []byte("\x7fELFclaude fence binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	configRoot := filepath.Join(root, "config")
	writeClaudeSeatPath(t, configRoot, seat)
	runner := &fakeRunner{
		stdout:       []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1")),
		mutatePinned: replacePinnedSeatCopy,
		seatResolver: func(command string) string { return command },
	}
	d := New(Config{
		Runner: runner, BlobRoot: filepath.Join(root, "blobs"), VersionProbe: func() string { return "2.1.223" },
		Getenv: func(key string) string {
			if key == "XDG_CONFIG_HOME" {
				return configRoot
			}
			return ""
		},
		Environ: func() []string { return []string{"PATH=/usr/bin", "HOME=" + root, "USER=tester"} },
	})
	grant, err := d.Fence(fence.MinimalRequest())
	if err != nil {
		t.Fatalf("Fence: %v", err)
	}

	env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "post-run-invoke", Seat: "claude", ModelRequested: "opus", Turn: 1, Fence: grant}, "offline")
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	assertBinaryIdentityDowngrade(t, env)

	threadID := "session-post-run"
	env, err = d.Resume(context.Background(), &driver.Engagement{
		EngagementID: "post-run-resume", Seat: "claude", ModelRequested: "opus", Turn: 2, Fence: grant,
		Continuation: &driver.EngagementContinuation{Kind: "session", ID: &threadID},
	}, "offline")
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	assertBinaryIdentityDowngrade(t, env)
}

func replacePinnedSeatCopy(path string) error {
	if err := agyfreeze.Unfreeze(path); err != nil {
		return err
	}
	return os.WriteFile(path, []byte("\x7fELFchanged pinned seat"), 0o755)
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

func TestInvokeDropsEachOAuthConfigCredentialAndRetainsConfigLogin(t *testing.T) {
	for _, tc := range []struct {
		name, credential string
	}{
		{name: "Claude setup token", credential: "CLAUDE_CODE_OAUTH_TOKEN=only-in-config-environ"},
		{name: "Anthropic auth token", credential: "ANTHROPIC_AUTH_TOKEN=only-in-config-environ"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{stdout: []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1"))}
			d := New(Config{
				Runner: runner, BlobRoot: t.TempDir(),
				Environ: func() []string { return []string{"PATH=/usr/bin", "HOME=" + t.TempDir(), "USER=tester", tc.credential} },
			})
			if _, err := d.Invoke(context.Background(), testEngagement(), "review this"); err != nil {
				t.Fatalf("Invoke: %v", err)
			}
			if got := d.SeatIdentity().AuthSource; got != "claude_config_login" {
				t.Fatalf("auth source = %q, want claude_config_login after the seat drops %q", got, tc.credential)
			}
			if containsEnv(runner.gotEnv, tc.credential) {
				t.Fatalf("runner environment forwarded %q: %v", tc.credential, runner.gotEnv)
			}
		})
	}
}

func containsEnv(env []string, want string) bool {
	for _, entry := range env {
		if entry == want {
			return true
		}
	}
	return false
}

func writeClaudeSeatPath(t *testing.T, configRoot, path string) {
	t.Helper()
	dir := filepath.Join(configRoot, "peerrobots")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "seat-paths.json"), []byte(fmt.Sprintf(`{"claude":%q}`, path)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPreflightSignIn_UsesTheLegEnvironmentAndRejectsSignedOut(t *testing.T) {
	var gotEnv []string
	d := New(Config{
		Runner:   &fakeRunner{},
		BlobRoot: t.TempDir(),
		Environ: func() []string {
			return []string{"PATH=/bin", "HOME=/scoped-home", "USER=alice", "ANTHROPIC_API_KEY=must-not-reach-status"}
		},
		StatusProbe: func(_ context.Context, _ string, args []string, _ string, env []string) ([]byte, error) {
			if got := strings.Join(args, " "); got != "auth status" {
				t.Fatalf("status argv = %q", got)
			}
			gotEnv = append([]string(nil), env...)
			return []byte(`{"loggedIn":false,"authMethod":"none"}`), nil
		},
	})
	err := d.PreflightSignIn(context.Background(), testEngagement())
	if err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Fatalf("PreflightSignIn error = %v, want signed-out refusal", err)
	}
	joined := strings.Join(gotEnv, "\n")
	if !strings.Contains(joined, "HOME=/scoped-home") || strings.Contains(joined, "ANTHROPIC_API_KEY=") {
		t.Fatalf("status env is not the leg's allowlisted env: %v", gotEnv)
	}
}

func TestInvoke_AliasResolvesToFamily_IsObserved(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1"))
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	e := testEngagement()
	e.ModelRequested = "opus"
	env, err := d.Invoke(context.Background(), e, "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Model.Verification != envelope.Observed {
		t.Fatalf("expected an alias to resolve to observed, got %s", env.Model.Verification)
	}
}

func TestInvoke_CrossFamilyDowngrade_IsMismatch(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-sonnet-4-6", "sess-1", "claude-sonnet-4-6", "sess-1"))
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	e := testEngagement()
	e.ModelRequested = "haiku"
	env, err := d.Invoke(context.Background(), e, "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("a model mismatch is not itself a turn failure, got %s", env.Status)
	}
	if env.Model.Verification != envelope.Mismatch {
		t.Fatalf("expected mismatch verification, got %s", env.Model.Verification)
	}
	if env.Model.Observed == nil || *env.Model.Observed != "claude-sonnet-4-6" {
		t.Fatalf("expected observed to carry the real model that ran, got %+v", env.Model.Observed)
	}
}

func TestInvoke_ExitZeroTurnError_IsHardFailure(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(`[
	  {"type":"system","subtype":"init","model":"claude-opus-5"},
	  {"type":"assistant","message":{"model":"<synthetic>","content":[{"type":"text","text":"Not logged in · Please run /login"}]},"error":"authentication_failed","is_api_error_message":true},
	  {"type":"result","subtype":"success","is_error":true,"result":"Not logged in · Please run /login"}
	]`)
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusError {
		t.Fatalf("expected error status on a turn-level failure, got %s", env.Status)
	}
	if env.Error == nil || env.Error.Code != "seat_unavailable" {
		t.Fatalf("expected seat_unavailable, got %+v", env.Error)
	}
	if env.Response != nil {
		t.Fatal("the auth-failure text must never be archived as a captured response")
	}
}

func TestInvoke_UnparseableOutput_IsCaptureFailed(t *testing.T) {
	root := t.TempDir()
	d := New(Config{Runner: &fakeRunner{stdout: []byte("not json at all, not even close")}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "capture_failed" {
		t.Fatalf("expected capture_failed, got %+v", env.Error)
	}
}

func TestInvoke_RunnerError_IsProviderInvocationFailed(t *testing.T) {
	root := t.TempDir()
	d := New(Config{Runner: &fakeRunner{err: fmt.Errorf("exit status 1")}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "provider_invocation_failed" {
		t.Fatalf("expected provider_invocation_failed, got %+v", env.Error)
	}
}

func TestInvokeFailureArchivesRedactedVendorLog(t *testing.T) {
	const token = "github_pat_0123456789abcdefghijklmnopqrstuvwxyz"
	d := New(Config{Runner: &fakeRunner{stderr: "authorization: Bearer " + token, err: errors.New("exit status 1")}, BlobRoot: t.TempDir()})
	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned Go error: %v", err)
	}
	if env.VendorLog == nil {
		t.Fatalf("failed Claude turn omitted vendor log: %+v", env)
	}
	stored, err := os.ReadFile(env.VendorLog.BlobPath)
	if err != nil {
		t.Fatalf("read vendor log: %v", err)
	}
	if strings.Contains(string(stored), token) || !strings.Contains(string(stored), "[REDACTED]") {
		t.Fatalf("vendor log redaction = %q", stored)
	}
}

func TestInvoke_RunnerError_RecordsMintedSessionID(t *testing.T) {
	root := t.TempDir()
	runner := &fakeRunner{err: fmt.Errorf("exit status 1")}
	d := New(Config{Runner: runner, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	wantHandle := argValue(runner.gotArgs, "--session-id")
	if wantHandle == "" {
		t.Fatal("expected the runner to have seen --session-id")
	}
	if env.Error == nil || env.Error.ProviderHandle == nil || *env.Error.ProviderHandle != wantHandle {
		t.Fatalf("expected provider_handle %q, got %+v", wantHandle, env.Error)
	}
	if env.Continuation.Kind != "none" {
		t.Fatalf("the speculative handle must not become a promote handle, got %+v", env.Continuation)
	}
}

func TestInvoke_ExitZeroTurnError_RecordsMintedSessionID(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(`[
	  {"type":"system","subtype":"init","model":"claude-opus-5"},
	  {"type":"assistant","message":{"model":"<synthetic>","content":[{"type":"text","text":"Not logged in · Please run /login"}]},"error":"authentication_failed","is_api_error_message":true},
	  {"type":"result","subtype":"success","is_error":true,"result":"Not logged in · Please run /login"}
	]`)
	runner := &fakeRunner{stdout: stdout}
	d := New(Config{Runner: runner, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	wantHandle := argValue(runner.gotArgs, "--session-id")
	if wantHandle == "" {
		t.Fatal("expected the runner to have seen --session-id")
	}
	if env.Error == nil || env.Error.ProviderHandle == nil || *env.Error.ProviderHandle != wantHandle {
		t.Fatalf("expected provider_handle %q, got %+v", wantHandle, env.Error)
	}
	if env.Continuation.Kind != "none" {
		t.Fatalf("the speculative handle must not become a promote handle, got %+v", env.Continuation)
	}
}

func TestInvoke_Success_HasNoProviderHandle(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1"))
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error != nil {
		t.Fatalf("expected no error on a success envelope, got %+v", env.Error)
	}
}

func TestInvoke_ProviderHandleIsNotInTheMessage(t *testing.T) {
	root := t.TempDir()
	d := New(Config{Runner: &fakeRunner{err: fmt.Errorf("exit status 1")}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(env.Error.Message, "session_id=") {
		t.Fatalf("the dead session_id= suffix encoding must not ship, got %q", env.Error.Message)
	}
}

func TestInvoke_EmptyBody_IsCaptureFailed(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(`[{"type":"result","subtype":"success","is_error":false,"result":""}]`)
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "capture_failed" {
		t.Fatalf("expected capture_failed on an empty body, got %+v", env.Error)
	}
}

func TestInvoke_APIKeySourceObservesMeteredBilling(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(`[
	  {"type":"system","subtype":"init","session_id":"sess-1","model":"claude-opus-4-5-20260101","apiKeySource":"anthropic"},
	  {"type":"assistant","session_id":"sess-1","message":{"model":"claude-opus-4-5-20260101","content":[{"type":"text","text":"body"}]}},
	  {"type":"result","subtype":"success","is_error":false,"result":"body","session_id":"sess-1","total_cost_usd":0.01,
	   "usage":{"input_tokens":3,"output_tokens":6}}
	]`)
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Usage.Billing.Mode != envelope.BillingMetered || env.Usage.Billing.Observed != "apiKeySource=anthropic" {
		t.Fatalf("expected an api key source to observe metered billing, got %+v", env.Usage.Billing)
	}
	if env.Usage.ChargedMicros != nil {
		t.Fatalf("metered billing has a list-price figure but no known actual charge, so charged_micros must stay null, got %+v", env.Usage.ChargedMicros)
	}
	if env.Usage.ListEquivalentMicros == nil || *env.Usage.ListEquivalentMicros != 10000 {
		t.Fatalf("expected list_equivalent_micros=10000, got %+v", env.Usage.ListEquivalentMicros)
	}
}

func TestInvoke_SubscriptionObservesZeroCharge(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(`[
	  {"type":"system","subtype":"init","session_id":"sess-1","model":"claude-opus-4-5-20260101","apiKeySource":"none"},
	  {"type":"assistant","session_id":"sess-1","message":{"model":"claude-opus-4-5-20260101","content":[{"type":"text","text":"body"}]}},
	  {"type":"result","subtype":"success","is_error":false,"result":"body","session_id":"sess-1","total_cost_usd":0.02,
	   "usage":{"input_tokens":3,"output_tokens":6}}
	]`)
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Usage.Billing.Mode != envelope.BillingSubscription {
		t.Fatalf("expected apiKeySource=none to observe a subscription, got %+v", env.Usage.Billing)
	}
	if env.Usage.ChargedMicros == nil || *env.Usage.ChargedMicros != 0 {
		t.Fatalf("expected charged_micros=0 on an observed subscription, got %+v", env.Usage.ChargedMicros)
	}
	if env.Usage.ListEquivalentMicros == nil || *env.Usage.ListEquivalentMicros != 20000 {
		t.Fatalf("subscription usage must still record the list-price figure (the H3 confusion this bead fixes), got %+v", env.Usage.ListEquivalentMicros)
	}
	if err := env.Validate(); err != nil {
		t.Fatalf("driver-produced envelope must validate: %v", err)
	}
}

func TestInvoke_UsageCapturedFromResultRecord(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(`[
	  {"type":"system","subtype":"init","session_id":"sess-1","model":"claude-opus-4-5-20260101"},
	  {"type":"assistant","session_id":"sess-1","message":{"model":"claude-opus-4-5-20260101","content":[{"type":"text","text":"body"}]}},
	  {"type":"result","subtype":"success","is_error":false,"result":"body","session_id":"sess-1","total_cost_usd":0.0133659,
	   "usage":{"input_tokens":3,"output_tokens":6,"cache_read_input_tokens":44223,"cache_creation_input_tokens":0}}
	]`)
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Usage.Availability != envelope.UsageReported {
		t.Fatalf("expected reported usage, got %s", env.Usage.Availability)
	}
	if env.Usage.Input == nil || *env.Usage.Input != 3 {
		t.Fatalf("expected input=3, got %+v", env.Usage.Input)
	}
	if env.Usage.Output == nil || *env.Usage.Output != 6 {
		t.Fatalf("expected output=6, got %+v", env.Usage.Output)
	}
	if env.Usage.CacheRead == nil || *env.Usage.CacheRead != 44223 {
		t.Fatalf("expected cache_read=44223, got %+v", env.Usage.CacheRead)
	}
	if env.Usage.ListEquivalentMicros == nil || *env.Usage.ListEquivalentMicros != 13365 {
		t.Fatalf("expected list_equivalent_micros=13365 (0.0133659 USD), got %+v", env.Usage.ListEquivalentMicros)
	}
	if env.Usage.ListBasis == nil || *env.Usage.ListBasis != envelope.BasisProviderReported {
		t.Fatalf("expected list_basis=%q, got %+v", envelope.BasisProviderReported, env.Usage.ListBasis)
	}
	if env.Usage.ChargedMicros != nil {
		t.Fatalf("this fixture's system/init carries no apiKeySource, so billing is unknown and charged_micros must stay null, got %+v", env.Usage.ChargedMicros)
	}
	if env.Usage.Billing.Mode != envelope.BillingUnknown {
		t.Fatalf("expected billing.mode unknown absent an apiKeySource signal, got %+v", env.Usage.Billing)
	}
}

func TestInvoke_NoUsageInResult_IsUnreported(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1"))
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Usage.Availability != envelope.UsageUnreported {
		t.Fatalf("expected unreported usage absent a usage object, got %s", env.Usage.Availability)
	}
}

func TestClosureArgs_LiteralValueIsPinned(t *testing.T) {
	// Deliberately duplicate the production literals. Deriving the expected
	// value from a production constant would make this test pass if a future
	// edit widened the roster or dropped the MCP/hooks closure flags.
	gotClosure := toolClosureArgs()
	wantClosure := []string{"--tools=Read,Glob,Grep", "--strict-mcp-config", "--restricted"}
	if len(gotClosure) != len(wantClosure) {
		t.Fatalf("toolClosureArgs = %q, want exactly %q", gotClosure, wantClosure)
	}
	for i := range wantClosure {
		if gotClosure[i] != wantClosure[i] {
			t.Fatalf("toolClosureArgs = %q, want exactly %q", gotClosure, wantClosure)
		}
	}
	if got, want := expectedRosterTools, []string{"Glob", "Grep", "Read"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("expectedRosterTools = %q, want %q", got, want)
	}
}

func TestInvokeAndResume_KeepClosureFlagsBeforeTrailingBrief(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1"))

	invokeRunner := &fakeRunner{stdout: stdout}
	d := New(Config{Runner: invokeRunner, BlobRoot: filepath.Join(root, "invoke-blobs")})
	if _, err := d.Invoke(context.Background(), testEngagement(), "fresh brief"); err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	assertClosureArgs(t, invokeRunner.gotArgs, "--session-id", "fresh brief")

	resumeRunner := &fakeRunner{stdout: stdout}
	d = New(Config{Runner: resumeRunner, BlobRoot: filepath.Join(root, "resume-blobs")})
	e := testEngagement()
	sessionID := "sess-1"
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: &sessionID}
	if _, err := d.Resume(context.Background(), e, "resumed brief"); err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	assertClosureArgs(t, resumeRunner.gotArgs, "--resume", "resumed brief")
}

func TestInvokeAndResume_DeriveRunnerDirFromWorkdir(t *testing.T) {
	root := t.TempDir()
	workdir := filepath.Join(root, "persisted-worktree")
	stdout := []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1"))

	invokeRunner := &fakeRunner{stdout: stdout}
	d := New(Config{Runner: invokeRunner, BlobRoot: filepath.Join(root, "invoke-blobs")})
	invokeEngagement := testEngagement()
	invokeEngagement.Workdir = &workdir
	if _, err := d.Invoke(context.Background(), invokeEngagement, "fresh brief"); err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if invokeRunner.gotDir != workdir {
		t.Fatalf("Invoke runner dir = %q, want persisted workdir %q", invokeRunner.gotDir, workdir)
	}

	resumeRunner := &fakeRunner{stdout: stdout}
	d = New(Config{Runner: resumeRunner, BlobRoot: filepath.Join(root, "resume-blobs")})
	resumeEngagement := testEngagement()
	resumeEngagement.Workdir = &workdir
	sessionID := "sess-1"
	resumeEngagement.Continuation = &driver.EngagementContinuation{Kind: "session", ID: &sessionID}
	if _, err := d.Resume(context.Background(), resumeEngagement, "resumed brief"); err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if resumeRunner.gotDir != workdir {
		t.Fatalf("Resume runner dir = %q, want persisted workdir %q", resumeRunner.gotDir, workdir)
	}
}

func assertClosureArgs(t *testing.T, args []string, sessionFlag, brief string) {
	t.Helper()
	if len(args) == 0 || args[len(args)-1] != brief {
		t.Fatalf("brief must remain the trailing positional %q, got args %q", brief, args)
	}
	outputFormatIndex, streamJSONIndex, verboseIndex := -1, -1, -1
	wantToolsToken := "--tools=" + toolsFlagValue
	toolsIndex, closureIndex, restrictedIndex, sessionIndex := -1, -1, -1, -1
	for i, arg := range args {
		switch arg {
		case "--output-format":
			outputFormatIndex = i
			if i+1 < len(args) {
				if args[i+1] != "stream-json" {
					t.Fatalf("--output-format value = %q, want %q (batch json cannot feed the roster gate), got args %q", args[i+1], "stream-json", args)
				}
				streamJSONIndex = i + 1
			}
		case "--verbose":
			verboseIndex = i
		case wantToolsToken:
			toolsIndex = i
		case "--strict-mcp-config":
			closureIndex = i
		case "--restricted":
			restrictedIndex = i
		case sessionFlag:
			sessionIndex = i
		case "--disallowedTools":
			t.Fatalf("--disallowedTools must not be passed at all under the closed --tools roster (wave10 lane B), got args %q", args)
		case "--permission-mode":
			t.Fatalf("--permission-mode must not be passed at all under the closed --tools roster (wave10 lane B, §2(1)), got args %q", args)
		}
	}
	if outputFormatIndex == -1 || streamJSONIndex == -1 || verboseIndex == -1 {
		t.Fatalf("missing --output-format stream-json --verbose (outputFormat=%d streamJSON=%d verbose=%d): %q", outputFormatIndex, streamJSONIndex, verboseIndex, args)
	}
	if toolsIndex == -1 || closureIndex == -1 || restrictedIndex == -1 || sessionIndex == -1 {
		t.Fatalf("missing required closure/session args (tools=%d closure=%d restricted=%d session=%d): %q", toolsIndex, closureIndex, restrictedIndex, sessionIndex, args)
	}
	if outputFormatIndex >= toolsIndex {
		t.Fatalf("--output-format must precede the closure flags, got %q", args)
	}
	if toolsIndex >= closureIndex || closureIndex >= restrictedIndex || restrictedIndex >= sessionIndex || sessionIndex >= len(args)-2 {
		t.Fatalf("closure flags and %s must precede the trailing brief, got %q", sessionFlag, args)
	}
}

func TestFence_SlatEnforcementAndReasonsAreLiteral(t *testing.T) {
	type slatCase struct {
		slat        fence.Slat
		mode        string
		enforcement fence.Enforcement
		details     []string
	}
	common := []slatCase{
		{fence.SlatFS, "readonly", fence.Enforced, []string{"NO WRITES AT ALL", "--tools=", "MEASURED live 2026-09-28", "NoFSWriteTool", "seatWriteCapable", "probe-verified: TestClaudeFence_FS_"}},
		{fence.SlatLedger, "none", fence.Enforced, []string{"TWO SEPARATE MECHANISMS", "SessionStart", "--restricted", "MODEL-DRIVEN", "HOOK-DRIVEN"}},
		{fence.SlatServices, "deny", fence.Enforced, []string{"no Bash", "--strict-mcp-config", "DEFENSE IN DEPTH"}},
		{fence.SlatSecrets, "deny", fence.Enforced, []string{"buildSecretsEnv", "HOME and CLAUDE_CONFIG_DIR are ALLOWLISTED", "TestClaudeFence_Secrets_EnvIsAllowlisted", "PROBE-VERIFIED"}},
	}

	for _, plat := range []struct {
		name     string
		net      slatCase
		localSub []string
		localEnf fence.Enforcement
		localBy  fence.Enforcer
		enfOK    bool
	}{
		{
			name:     measuredPlatform,
			net:      slatCase{fence.SlatNet, "deny", fence.Enforced, []string{"--strict-mcp-config", "the OS sandbox this driver's --settings turns on", "read the sub-claims"}},
			localSub: []string{"OS SANDBOX", "strictAllowlist", "MEASURED live", ".output file", "probe-verified: TestClaudeFence_Net_LocalHalfIsSandboxEnforced"},
			localEnf: fence.Enforced,
			localBy:  fence.EnforcerPeer,
			enfOK:    true,
		},
		{
			name:     "plan9",
			net:      slatCase{fence.SlatNet, "deny", fence.Honor, []string{"--strict-mcp-config", "backed by nothing this driver wires", "read the sub-claims"}},
			localSub: []string{"UNMEASURED ON THIS PLATFORM", "bubblewrap", "UNSET, NOT STRUCTURAL", "probe-verified: TestClaudeFence_Net_UnmeasuredPlatformWiresNoSandboxAndClaimsNothing"},
			localEnf: fence.Honor,
			localBy:  fence.EnforcerNone,
			enfOK:    false,
		},
		{
			name:     "windows",
			net:      slatCase{fence.SlatNet, "deny", fence.Enforced, []string{"--strict-mcp-config", "the closed tool list, which has no shell", "read the sub-claims"}},
			localSub: []string{"CLOSED TOOL LIST, not an OS sandbox", "MEASURED 2026-12-24 on Windows 11"},
			localEnf: fence.Enforced,
			localBy:  fence.EnforcerPeer,
			enfOK:    true,
		},
	} {
		t.Run(plat.name, func(t *testing.T) {
			d := New(Config{Platform: plat.name, VersionProbe: func() string { version, _, _ := MeasurementFor(plat.name); return version }})
			req := fence.MinimalRequest()
			granted, err := d.Fence(req)
			if err != nil {
				t.Fatalf("Fence returned error: %v", err)
			}

			cases := append(append([]slatCase{}, common...), plat.net)
			for _, tc := range cases {
				got := granted[tc.slat]
				if got.Mode != tc.mode || got.Enforcement != tc.enforcement {
					t.Fatalf("slat %q = %+v, want mode=%q enforcement=%q", tc.slat, got, tc.mode, tc.enforcement)
				}
				if got.Detail == nil {
					t.Fatalf("slat %q has no Detail", tc.slat)
				}
				for _, phrase := range tc.details {
					if !strings.Contains(*got.Detail, phrase) {
						t.Fatalf("slat %q Detail %q must name %q", tc.slat, *got.Detail, phrase)
					}
				}
			}
			if plat.enfOK {
				if fence.HasHonorSlat(granted) {
					t.Fatalf("expected the claude fence to be all-enforced on %s, got honor slats: %+v", plat.name, granted)
				}
			} else if !fence.HasHonorSlat(granted) {
				t.Fatal("expected the claude fence to expose honor-only slats")
			}

			var local *fence.SubClaim
			for i := range granted[fence.SlatNet].SubClaims {
				if sc := &granted[fence.SlatNet].SubClaims[i]; sc.Name == fence.SubNetLocal {
					local = sc
				}
			}
			if local == nil {
				t.Fatalf("net declares no net-local sub-claim on %s", plat.name)
			}
			if local.Enforcement != plat.localEnf || local.EnforcedBy != plat.localBy {
				t.Fatalf("net-local on %s = %q/%q, want %q/%q", plat.name, local.Enforcement, local.EnforcedBy, plat.localEnf, plat.localBy)
			}
			if local.Detail == nil {
				t.Fatalf("net-local on %s carries no Detail; an enforced or an unmeasured claim both owe evidence", plat.name)
			}
			for _, phrase := range plat.localSub {
				if !strings.Contains(*local.Detail, phrase) {
					t.Fatalf("net-local Detail on %s must name %q\ndetail=%s", plat.name, phrase, *local.Detail)
				}
			}

			if findings := fence.CheckSubClaims(granted); len(findings) != 0 {
				t.Fatalf("granted profile does not survive CheckSubClaims on %s: %+v", plat.name, findings)
			}

			for _, tc := range cases {
				got := granted[tc.slat]
				enforced := got.Enforcement == fence.Enforced || got.Enforcement == fence.Brokered
				allowedEnforced := tc.slat == fence.SlatSecrets || tc.slat == fence.SlatLedger || tc.slat == fence.SlatServices || tc.slat == fence.SlatFS || (plat.enfOK && tc.slat == fence.SlatNet)
				if enforced && !allowedEnforced {
					t.Fatalf("slat %q claims %q on %s. Only ledger/services/fs, net (on %s), and "+
						"secrets have a measured mechanism. "+
						"Every other slat here is honor, and a new structural claim needs a probe, not a literal.", tc.slat, got.Enforcement, plat.name, measuredPlatform)
				}
				if !enforced && plat.enfOK && tc.slat == fence.SlatNet {
					t.Fatalf("net reads %q on %s, but this driver wires a measured sandbox there. A seat that "+
						"does more than it says is still a seat whose fence cannot be trusted.", got.Enforcement, plat.name)
				}
				if !enforced && tc.slat == fence.SlatSecrets {
					t.Fatalf("secrets reads %q, but this driver wires a measured allowlist mechanism. "+
						"A seat that does more than it says is still a seat whose fence cannot be trusted.", got.Enforcement)
				}
			}
		})
	}
}

func TestResume_NoContinuation_IsDriverContractViolation(t *testing.T) {
	d := New(Config{})
	env, err := d.Resume(context.Background(), testEngagement(), "follow up")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "driver_contract_violation" {
		t.Fatalf("expected driver_contract_violation, got %+v", env.Error)
	}
	if env.Continuation.Kind != "none" || env.Continuation.ID != nil || env.Continuation.Scope != envelope.ScopeNone {
		t.Fatalf("expected kind/scope none, got %+v", env.Continuation)
	}
}

func TestResume_RunnerError_PreservesContinuation(t *testing.T) {
	d := New(Config{
		Runner: &fakeRunner{err: fmt.Errorf("exit status 1")},
	})
	sid := "sess-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: &sid}
	env, err := d.Resume(context.Background(), e, "follow up question")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "provider_invocation_failed" {
		t.Fatalf("expected provider_invocation_failed, got %+v", env.Error)
	}
	if env.Continuation.Kind != "session" || env.Continuation.ID == nil || *env.Continuation.ID != "sess-1" {
		t.Fatalf("expected preserved session continuation sess-1, got %+v", env.Continuation)
	}
	if env.Continuation.Scope != envelope.ScopeAnySession {
		t.Fatalf("expected scope any_session, got %q", env.Continuation.Scope)
	}
	if env.Error.ProviderHandle != nil {
		t.Fatalf("D4: claude Resume failures must not set provider_handle, got %q", *env.Error.ProviderHandle)
	}
}

func TestResume_SuccessWithoutSessionID_PreservesContinuation(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(`[{"type":"result","subtype":"success","is_error":false,"result":"a real review body"}]`)
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	sid := "sess-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: &sid}
	env, err := d.Resume(context.Background(), e, "follow up question")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("expected success, got %s (%+v)", env.Status, env.Error)
	}
	if env.Continuation.Kind != "session" || env.Continuation.ID == nil || *env.Continuation.ID != "sess-1" {
		t.Fatalf("expected preserved session continuation sess-1, got %+v", env.Continuation)
	}
	if env.Continuation.Scope != envelope.ScopeAnySession {
		t.Fatalf("expected scope any_session, got %q", env.Continuation.Scope)
	}
}

func TestResume_SuccessWithDifferentSessionID_ProviderWins(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(fmt.Sprintf(okEnvelopeFmt, "sess-2", "claude-opus-4-5-20260101", "sess-2", "claude-opus-4-5-20260101", "sess-2"))
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	sid := "sess-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: &sid}
	env, err := d.Resume(context.Background(), e, "follow up question")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Continuation.ID == nil || *env.Continuation.ID != "sess-2" {
		t.Fatalf("expected provider echo sess-2 to win, got %+v", env.Continuation)
	}
	if env.Continuation.ID != nil && *env.Continuation.ID == "sess-1" {
		t.Fatal("provider echo must win even when it disagrees with the requested handle")
	}
}

func TestResume_ExitZeroTurnError_PreservesContinuation(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(`[
	  {"type":"system","subtype":"init","model":"claude-opus-5"},
	  {"type":"assistant","message":{"model":"<synthetic>","content":[{"type":"text","text":"Not logged in · Please run /login"}]},"error":"authentication_failed","is_api_error_message":true},
	  {"type":"result","subtype":"success","is_error":true,"result":"Not logged in · Please run /login"}
	]`)
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	sid := "sess-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: &sid}
	env, err := d.Resume(context.Background(), e, "follow up question")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "seat_unavailable" {
		t.Fatalf("expected seat_unavailable, got %+v", env.Error)
	}
	if env.Continuation.Kind != "session" || env.Continuation.ID == nil || *env.Continuation.ID != "sess-1" {
		t.Fatalf("expected preserved session continuation sess-1, got %+v", env.Continuation)
	}
	if env.Continuation.Scope != envelope.ScopeAnySession {
		t.Fatalf("expected scope any_session, got %q", env.Continuation.Scope)
	}
}

func TestInvoke_FailurePathsKeepNoneContinuation(t *testing.T) {
	exitZeroErrorStdout := []byte(`[
	  {"type":"system","subtype":"init","model":"claude-opus-5"},
	  {"type":"assistant","message":{"model":"<synthetic>","content":[{"type":"text","text":"Not logged in · Please run /login"}]},"error":"authentication_failed","is_api_error_message":true},
	  {"type":"result","subtype":"success","is_error":true,"result":"Not logged in · Please run /login"}
	]`)
	cases := []struct {
		name    string
		runner  *fakeRunner
		wantErr string
	}{
		{"runner error", &fakeRunner{err: fmt.Errorf("exit status 1")}, "provider_invocation_failed"},
		{"unparseable stdout", &fakeRunner{stdout: []byte("not json at all, not even close")}, "capture_failed"},
		{"exit-0 turn error", &fakeRunner{stdout: exitZeroErrorStdout}, "seat_unavailable"},
		{"empty body", &fakeRunner{stdout: []byte(`[{"type":"result","subtype":"success","is_error":false,"result":"","session_id":"sess-1"}]`)}, "capture_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			d := New(Config{Runner: tc.runner, BlobRoot: filepath.Join(root, "blobs")})
			env, err := d.Invoke(context.Background(), testEngagement(), "review this")
			if err != nil {
				t.Fatalf("Invoke returned error: %v", err)
			}
			if env.Error == nil || env.Error.Code != tc.wantErr {
				t.Fatalf("expected %s, got %+v", tc.wantErr, env.Error)
			}
			if env.Continuation.Kind != "none" || env.Continuation.ID != nil || env.Continuation.Scope != envelope.ScopeNone {
				t.Fatalf("expected none continuation on an Invoke failure, got %+v", env.Continuation)
			}
			if env.Error.ProviderHandle == nil {
				t.Fatalf("expected the D0a-shipped speculative ProviderHandle to survive this refactor, got nil")
			}
		})
	}
}

func TestResume_AssertsOwnKind_IgnoringEngagementKind(t *testing.T) {
	d := New(Config{Runner: &fakeRunner{err: fmt.Errorf("exit status 1")}})
	sid := "sess-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "conversation", ID: &sid}
	env, err := d.Resume(context.Background(), e, "follow up question")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Continuation.Kind != "session" {
		t.Fatalf("expected the driver's own kind session, got %q", env.Continuation.Kind)
	}
}

func TestResume_EmptyKindOnEngagement_ProducesValidContinuation(t *testing.T) {
	d := New(Config{Runner: &fakeRunner{err: fmt.Errorf("exit status 1")}})
	sid := "sess-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "", ID: &sid}
	env, err := d.Resume(context.Background(), e, "follow up question")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Continuation.Kind != "session" {
		t.Fatalf("expected the driver's own kind session, got %q", env.Continuation.Kind)
	}
	if env.Continuation.Kind == "" {
		t.Fatal("an empty Kind must never reach the envelope")
	}
}

func TestResume_HappyPath(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1"))
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	sid := "sess-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: &sid}
	env, err := d.Resume(context.Background(), e, "follow up question")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("expected success, got %s (%+v)", env.Status, env.Error)
	}
}

func TestNewUUIDv4_LooksLikeAUUID(t *testing.T) {
	id, err := newUUIDv4()
	if err != nil {
		t.Fatalf("newUUIDv4 returned error: %v", err)
	}
	if len(id) != 36 {
		t.Fatalf("expected a 36-character UUID string, got %d: %q", len(id), id)
	}
	if id[14] != '4' {
		t.Fatalf("expected UUIDv4 version nibble, got %q at position 14", id)
	}
}

const fallbackEnvelope = `[
  {"type":"system","subtype":"init","model":"claude-opus-5-6[1m]","session_id":"sess-fb","apiKeySource":"none"},
  {"type":"system","subtype":"model_refusal_fallback","originalModel":"claude-opus-5-6[1m]","fallbackModel":"claude-opus-5","apiRefusalCategory":"bio","session_id":"sess-fb"},
  {"type":"assistant","message":{"model":"claude-opus-5","content":[{"type":"text","text":"a real review body"}]},"session_id":"sess-fb"},
  {"type":"result","subtype":"success","is_error":false,"result":"a real review body","session_id":"sess-fb"}
]`

func TestInvoke_MidSessionFallback_IsAMismatchAndWarns(t *testing.T) {
	root := t.TempDir()
	var stderr bytes.Buffer
	d := New(Config{Runner: &fakeRunner{stdout: []byte(fallbackEnvelope)}, BlobRoot: filepath.Join(root, "blobs"), Stderr: &stderr})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this diff")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("Status = %q, want success — the fallback model did answer", env.Status)
	}
	if env.Model.Verification != envelope.Mismatch {
		t.Fatalf("Verification = %q, want mismatch — the answer came from a model the session did not start on", env.Model.Verification)
	}
	if env.Model.Observed == nil || *env.Model.Observed != "claude-opus-5" {
		t.Fatalf("Observed = %v, want the model that actually answered", env.Model.Observed)
	}
	var found bool
	for _, w := range env.Warnings {
		if w.Code == warningCodeSessionModelSwitched {
			found = true
			if !strings.Contains(w.Message, "bio") {
				t.Errorf("warning does not name the policy area the seat reported: %q", w.Message)
			}
		}
	}
	if !found {
		t.Fatalf("no %s warning on the envelope: %+v", warningCodeSessionModelSwitched, env.Warnings)
	}
	if !strings.Contains(stderr.String(), "claude-opus-5") {
		t.Errorf("the switch was not reported on stderr: %q", stderr.String())
	}
}

func TestInvoke_SameModelThroughout_StaysObserved(t *testing.T) {
	root := t.TempDir()
	stdout := []byte(strings.ReplaceAll(fallbackEnvelope,
		`  {"type":"system","subtype":"model_refusal_fallback","originalModel":"claude-opus-5-6[1m]","fallbackModel":"claude-opus-5","apiRefusalCategory":"bio","session_id":"sess-fb"},
`, ""))
	stdout = []byte(strings.ReplaceAll(string(stdout), `"model":"claude-opus-5"`, `"model":"claude-opus-5-6-20261221"`))
	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "review this diff")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Model.Verification != envelope.Observed {
		t.Fatalf("Verification = %q, want observed — a dated snapshot of the session's own model is not a switch", env.Model.Verification)
	}
	if len(env.Warnings) != 0 {
		t.Fatalf("an unswitched turn must carry no switch warning: %+v", env.Warnings)
	}
}

func TestPreflightSignIn_MissingCLIAndBusyMachineAreNamed(t *testing.T) {
	var budget time.Duration
	d := New(Config{Runner: &fakeRunner{}, BlobRoot: t.TempDir(), StatusProbe: func(ctx context.Context, _ string, _ []string, _ string, _ []string) ([]byte, error) {
		deadline, _ := ctx.Deadline()
		budget = time.Until(deadline)
		return nil, &exec.Error{Name: "claude", Err: exec.ErrNotFound}
	}})
	err := d.PreflightSignIn(context.Background(), testEngagement())
	if driver.SignInCode(err) != driver.SignInSeatMissing || budget < 20*time.Second {
		t.Fatalf("missing CLI = %v with %s to answer", err, budget)
	}
}
