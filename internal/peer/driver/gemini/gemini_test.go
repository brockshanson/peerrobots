package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/authloc"
	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/driver/refusal"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

type fakeRunner struct {
	stdout  []byte
	stderr  string
	logLine string
	err     error

	gotArgs []string
	gotDir  string
	gotEnv  []string
	onRun   func()

	simulatedPid   int
	gotPidCBCalled bool
}

func TestFinalizeFenceEnvScrubsWSLInteropAtTheDriverBoundary(t *testing.T) {
	previousInfo, previousScrub := linuxWSLInfo, scrubWSLInteropEnvFn
	linuxWSLInfo = func() wsl.Info { return wsl.Info{Detected: true} }
	called := false
	scrubWSLInteropEnvFn = func(env []string) []string {
		called = true
		return scrubWSLInteropEnv(env)
	}
	t.Cleanup(func() { linuxWSLInfo, scrubWSLInteropEnvFn = previousInfo, previousScrub })
	if got := scrubWSLInteropEnv([]string{"PATH=/bin", "WSL_INTEROP=/run/WSL/socket", "WSL_DISTRO_NAME=Ubuntu", "WSLENV=FOO/u"}); !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Fatalf("Gemini WSL scrub helper = %q, want only non-interop entries", got)
	}
	d := New(Config{Environ: func() []string {
		return []string{"PATH=/bin", "WSL_INTEROP=/run/WSL/socket", "WSL_DISTRO_NAME=Ubuntu", "WSLENV=FOO/u"}
	}})
	got := d.finalizeFenceEnv(&scopedHome{Root: t.TempDir()}, "linux")
	if !called || slices.ContainsFunc(got, func(v string) bool { return strings.HasPrefix(v, "WSL_") }) {
		t.Fatalf("Gemini final fence env missed its WSL scrub boundary: called=%t env=%q", called, got)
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

func (f *fakeRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, tap *provstream.Tap, pidCB func(int)) ([]byte, error) {
	f.gotArgs = args
	f.gotDir = dir
	f.gotEnv = env
	if f.onRun != nil {
		f.onRun()
	}
	if pidCB != nil {
		f.gotPidCBCalled = true
		pidCB(f.simulatedPid)
	}
	if f.stderr != "" {
		_, _ = stderrW.WriteString(f.stderr)
	}
	if f.logLine != "" {
		if logPath := argValue(args, "--log-file"); logPath != "" {
			_ = os.WriteFile(logPath, []byte(f.logLine), 0o644)
		}
	}
	if tap != nil {
		captured, _ := provstream.CopyAndTap(bytes.NewReader(f.stdout), tap)
		return captured, f.err
	}
	return f.stdout, f.err
}

func testEngagement() *driver.Engagement {
	return &driver.Engagement{EngagementID: "eng_test", Seat: "gemini", ModelRequested: "gemini-3.6-flash-low", Turn: 1, OwnScratch: true}
}

func resumeEngagement() *driver.Engagement {
	e := testEngagement()
	conversationID := "conv-1"
	e.Continuation = &driver.EngagementContinuation{Kind: "conversation", ID: &conversationID}
	return e
}

func warningByCode(warnings []envelope.Warning, code string) (envelope.Warning, bool) {
	for _, warning := range warnings {
		if warning.Code == code {
			return warning, true
		}
	}
	return envelope.Warning{}, false
}

func envValues(env []string) map[string]string {
	values := map[string]string{}
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		values[name] = value
	}
	return values
}

func TestInvoke_HappyPath_ModelVerified(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"PONG","usage":{"input_tokens":10,"output_tokens":2}}`), logLine: `Propagating selected model override to backend: label="Gemini 3.6 Flash (Low)"` + "\n"},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("expected success, got %s (%+v)", env.Status, env.Error)
	}
	if env.Model.Verification != envelope.Observed {
		t.Fatalf("expected observed verification, got %s", env.Model.Verification)
	}
	if env.Continuation.Kind != "conversation" || env.Continuation.ID == nil || *env.Continuation.ID != "conv-1" {
		t.Fatalf("expected conversation continuation conv-1, got %+v", env.Continuation)
	}
	if env.Usage.Availability != envelope.UsageReported || env.Usage.Input == nil || *env.Usage.Input != 10 {
		t.Fatalf("expected reported usage with input=10, got %+v", env.Usage)
	}
	if env.Response == nil {
		t.Fatal("expected a response blob reference")
	}
}

func TestPreflightSignIn_RequiresCredentialVisibleInScopedHome(t *testing.T) {
	previousPlatform := tmpdirPlatform
	tmpdirPlatform = "linux"
	t.Cleanup(func() { tmpdirPlatform = previousPlatform })

	home := t.TempDir()
	credential := filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(credential), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(credential, []byte("fixture credential visibility only"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := newTestDriver(Config{RealHome: home, AddDir: t.TempDir()})
	if err := d.PreflightSignIn(context.Background(), testEngagement()); err != nil {
		t.Fatalf("preflight with staged descriptor: %v", err)
	}
	if err := os.Remove(credential); err != nil {
		t.Fatal(err)
	}
	if err := d.PreflightSignIn(context.Background(), testEngagement()); err == nil || !strings.Contains(err.Error(), "not visible") {
		t.Fatalf("preflight without descriptor = %v, want credential-visibility refusal", err)
	}
}

func TestCredentialDescriptorPresent_UnversionedLinuxUsesLegacyLayout(t *testing.T) {
	home := t.TempDir()
	credential := filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(credential), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(credential, []byte("fixture credential visibility only"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CredentialDescriptorPresent(context.Background(), home, "linux", ""); err != nil {
		t.Fatalf("unversioned Linux doctor descriptor: %v", err)
	}
}

func TestPreflightSignIn1532RequiresMarkerAndKeychain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercises macOS Keychain-backed 1.5.32 sign-in, which has no Windows descriptor")
	}
	withTmpdirPlatform(t, "darwin")
	home := t.TempDir()
	marker := filepath.Join(home, ".gemini", "antigravity-unified-session")
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	keychainPresent := true
	probedService := ""
	d := newTestDriver(Config{
		RealHome:     home,
		AddDir:       t.TempDir(),
		VersionProbe: func() string { return "agy 1.5.32" },
		KeychainItemProbe: func(_ context.Context, env []string, service string) error {
			probedService = service
			gotHome := ""
			for _, entry := range env {
				if strings.HasPrefix(entry, "HOME=") {
					gotHome = strings.TrimPrefix(entry, "HOME=")
				}
			}
			if gotHome == home || !strings.HasPrefix(filepath.Base(gotHome), scopedHomePrefix) {
				t.Fatalf("1.5.32 Keychain probe HOME = %q, want a scoped home distinct from %q", gotHome, home)
			}
			if !keychainPresent {
				return errors.New("fixture: keychain item is unavailable")
			}
			return nil
		},
	})
	if err := d.PreflightSignIn(context.Background(), testEngagement()); err != nil {
		t.Fatalf("preflight with an empty 1.5.32 marker and visible Keychain item: %v", err)
	}
	if probedService != "gemini/antigravity-unified" {
		t.Fatalf("1.5.32 Keychain service = %q, want gemini/antigravity-unified", probedService)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	err := d.PreflightSignIn(context.Background(), testEngagement())
	var signIn *driver.SignInError
	if !errors.As(err, &signIn) || signIn.Code != driver.SignInNotSignedIn || !strings.Contains(signIn.Message, "marker file") || !strings.Contains(signIn.Message, "Keychain item not checked") || strings.Contains(signIn.Message, " and (Keychain item not checked)") || !strings.Contains(signIn.Fix, "marker file") || strings.Contains(signIn.Fix, "Keychain item not checked") {
		t.Fatalf("1.5.32 preflight without marker = %#v, want marker-specific SignInNotSignedIn fix", err)
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	keychainPresent = false
	err = d.PreflightSignIn(context.Background(), testEngagement())
	if !errors.As(err, &signIn) || signIn.Code != driver.SignInNotSignedIn || !strings.Contains(signIn.Message, "Keychain item") || !strings.Contains(signIn.Fix, "Keychain item") {
		t.Fatalf("1.5.32 preflight without Keychain item = %#v, want Keychain-specific SignInNotSignedIn fix", err)
	}
}

func TestPreflightSignIn1532KeychainRequiresMarker(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercises macOS Keychain-backed 1.5.32 sign-in, which has no Windows descriptor")
	}
	withTmpdirPlatform(t, "darwin")
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, keychainsRelDir), 0o700); err != nil {
		t.Fatal(err)
	}

	err := newTestDriver(Config{
		RealHome:     home,
		AddDir:       t.TempDir(),
		VersionProbe: func() string { return "agy 1.5.32" },
		KeychainItemProbe: func(context.Context, []string, string) error {
			t.Fatal("1.5.32 preflight reached its Keychain probe without the required marker")
			return nil
		},
	}).PreflightSignIn(context.Background(), testEngagement())
	var signIn *driver.SignInError
	if !errors.As(err, &signIn) || signIn.Code != driver.SignInNotSignedIn {
		t.Fatalf("1.5.32 preflight without marker = %v, want SignInNotSignedIn", err)
	}
}

func TestCredentialLocationsInRowVisible_IgnoresState(t *testing.T) {
	home := t.TempDir()
	statePath := filepath.Join(home, ".gemini", "antigravity-cli", "installation_id")
	if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, []byte("fixture state"), 0o600); err != nil {
		t.Fatal(err)
	}
	row := authloc.Row{Locations: []authloc.Location{{
		Kind: authloc.File, Path: ".gemini/antigravity-cli/installation_id", Role: authloc.State,
	}}}
	if credentialLocationsInRowVisible(context.Background(), home, row, func() []string { return nil }, nil) {
		t.Fatal("state-only location was treated as sign-in evidence")
	}
}

func TestCredentialLocationsInRowVisible_RequiredStateIsNotCredential(t *testing.T) {
	home := t.TempDir()
	statePath := filepath.Join(home, ".gemini", "antigravity-cli", "installation_id")
	if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, []byte("fixture state"), 0o600); err != nil {
		t.Fatal(err)
	}
	row := authloc.Row{Locations: []authloc.Location{{
		Kind: authloc.File, Path: ".gemini/antigravity-cli/installation_id", Role: authloc.State, Required: true,
	}}}
	if credentialLocationsInRowVisible(context.Background(), home, row, func() []string { return nil }, nil) {
		t.Fatal("required state-only location was treated as sign-in evidence")
	}
	missing := missingCredentialLocations(context.Background(), t.TempDir(), row, func() []string { return nil }, nil)
	wantMissing := []string{"marker file .gemini/antigravity-cli/installation_id"}
	if !slices.Equal(missing, wantMissing) {
		t.Fatalf("required state marker missing = %q, want %q", missing, wantMissing)
	}
	err := missingSignInError(missing)
	var signIn *driver.SignInError
	if !errors.As(err, &signIn) || strings.Contains(signIn.Message, "Keychain item not checked") || strings.Contains(signIn.Fix, "Keychain item not checked") {
		t.Fatalf("required state marker error = %#v, want no Keychain note", err)
	}
}

func TestKeychainItemAttributes(t *testing.T) {
	service, account := keychainItemAttributes("gemini/antigravity-unified")
	if service != "gemini" || account != "antigravity-unified" {
		t.Fatalf("Keychain item attributes = %q/%q, want gemini/antigravity-unified", service, account)
	}
}

func TestWindowsCredentialListingHelper(t *testing.T) {
	if listing := os.Getenv("PEER_FAKE_CREDENTIAL_LISTING"); listing != "" {
		fmt.Println(listing)
		os.Exit(0)
	}
}

func TestWindowsSignInReadsTheCredentialListingOnly(t *testing.T) {
	withTmpdirPlatform(t, "windows")
	t.Setenv("SystemRoot", "WINROOT")
	previous := securityCommandContext
	t.Cleanup(func() { securityCommandContext = previous })
	const header = "Currently stored credentials for gemini:antigravity:\n\n"
	for _, tc := range []struct {
		name, listing string
		signedIn      bool
	}{
		{"stored", header + "    Target: gemini:antigravity\n    Type: Generic \n    User: antigravity", true},
		{"none, though the header names the target", header + "* NONE *", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotName := ""
			var gotArgs []string
			securityCommandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
				gotName, gotArgs = name, append([]string(nil), args...)
				return exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWindowsCredentialListingHelper$")
			}
			t.Setenv("PEER_FAKE_CREDENTIAL_LISTING", tc.listing)
			err := CredentialDescriptorPresent(context.Background(), t.TempDir(), "windows", agyVersionMeasuredWindows)
			if (err == nil) != tc.signedIn {
				t.Fatalf("sign-in check = %v, want signed in = %v", err, tc.signedIn)
			}
			if want := filepath.Join("WINROOT", "System32", "cmdkey.exe"); gotName != want || !slices.Equal(gotArgs, []string{"/list:gemini:antigravity"}) {
				t.Fatalf("lookup = %q %q, want %q listing one target by name", gotName, gotArgs, want)
			}
		})
	}
}

func TestFindGenericPasswordMetadataUsesDescriptorOnlyArguments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("reads the macOS keychain")
	}
	previous := securityCommandContext
	t.Cleanup(func() { securityCommandContext = previous })
	gotName := ""
	var gotArgs []string
	var gotCmd *exec.Cmd
	securityCommandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		gotName = name
		gotArgs = append([]string(nil), args...)
		gotCmd = exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
		return gotCmd
	}
	if err := findGenericPasswordMetadata(context.Background(), []string{"HOME=/fixture"}, "gemini/antigravity-unified"); err != nil {
		t.Fatalf("metadata lookup = %v", err)
	}
	want := []string{"find-generic-password", "-s", "gemini", "-a", "antigravity-unified"}
	if gotName != "/usr/bin/security" || !slices.Equal(gotArgs, want) {
		t.Fatalf("security argv = %q %q, want %q %q", gotName, gotArgs, "/usr/bin/security", want)
	}
	if gotCmd == nil {
		t.Fatal("security command was not constructed")
	}
	if !slices.Equal(gotCmd.Env, []string{"HOME=/fixture"}) {
		t.Fatalf("security environment = %q, want [HOME=/fixture]", gotCmd.Env)
	}
	for _, arg := range gotArgs {
		if arg == "-w" || arg == "-g" {
			t.Fatalf("metadata lookup requested secret output flag %q", arg)
		}
	}
}

func TestPreflightSignIn_UnversionedStagesNoDarwinAuth(t *testing.T) {
	withTmpdirPlatform(t, "darwin")
	home := t.TempDir()
	marker := filepath.Join(home, ".gemini", "antigravity-unified-session")
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	d := newTestDriver(Config{RealHome: home, AddDir: t.TempDir(), VersionProbe: func() string { return "" }})
	err := d.PreflightSignIn(context.Background(), testEngagement())
	var signIn *driver.SignInError
	if !errors.As(err, &signIn) || signIn.Code != driver.SignInUnmeasured || !strings.Contains(err.Error(), "could not determine agy version") {
		t.Fatalf("preflight with no agy version = %v, want explicit SignInUnmeasured", err)
	}
	sh, err := d.prepareFence(t.TempDir())
	if err != nil {
		t.Fatalf("prepareFence with no agy version: %v", err)
	}
	defer sh.Close()
	if _, err := os.Lstat(filepath.Join(sh.Root, ".gemini", "antigravity-unified-session")); !os.IsNotExist(err) {
		t.Fatalf("unmeasured agy version staged 1.5.32 marker: %v", err)
	}
}

func TestPreflightSignIn_RecognizesDarwinKeychainDescriptor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercises the macOS login Keychain descriptor, which has no Windows equivalent")
	}
	previousPlatform := tmpdirPlatform
	tmpdirPlatform = "darwin"
	t.Cleanup(func() { tmpdirPlatform = previousPlatform })

	home := t.TempDir()
	keychains := filepath.Join(home, keychainsRelDir)
	if err := os.MkdirAll(keychains, 0o700); err != nil {
		t.Fatal(err)
	}
	probedService := ""
	d := newTestDriver(Config{
		RealHome:     home,
		AddDir:       t.TempDir(),
		VersionProbe: func() string { return "agy 1.5.30" },
		KeychainItemProbe: func(_ context.Context, env []string, service string) error {
			probedService = service
			gotHome := ""
			for _, entry := range env {
				if strings.HasPrefix(entry, "HOME=") {
					gotHome = strings.TrimPrefix(entry, "HOME=")
				}
			}
			if gotHome == home || !strings.HasPrefix(filepath.Base(gotHome), scopedHomePrefix) {
				t.Fatalf("legacy Keychain probe HOME = %q, want a scoped home distinct from %q", gotHome, home)
			}
			return nil
		},
	})
	if err := d.PreflightSignIn(context.Background(), testEngagement()); err != nil {
		t.Fatalf("preflight with metadata-visible keychain item: %v", err)
	}
	if probedService != "gemini/antigravity-unified" {
		t.Fatalf("metadata lookup service = %q, want the configured keychain item", probedService)
	}
	d = newTestDriver(Config{RealHome: home, AddDir: t.TempDir(), VersionProbe: func() string { return "agy 1.5.30" }, KeychainItemProbe: func(context.Context, []string, string) error {
		return errors.New("item absent")
	}})
	if err := d.PreflightSignIn(context.Background(), testEngagement()); err == nil || !strings.Contains(err.Error(), "not visible") {
		t.Fatalf("preflight with only a Keychains directory = %v, want credential-visibility refusal", err)
	}
}

func TestPreflightSignIn_UnmeasuredPlatformIsExplicit(t *testing.T) {
	withTmpdirPlatform(t, "plan9")
	err := newTestDriver(Config{RealHome: t.TempDir(), AddDir: t.TempDir(), VersionProbe: func() string { return "agy 1.5.32" }}).PreflightSignIn(context.Background(), testEngagement())
	var signIn *driver.SignInError
	if !errors.As(err, &signIn) || signIn.Code != driver.SignInUnmeasured || !strings.Contains(err.Error(), "descriptor is unmeasured for agy 1.5.32 on plan9") {
		t.Fatalf("preflight = %v, want an explicit unmeasured result on a platform nobody measured", err)
	}
}

func TestPreflightSignIn_WindowsAsksForTheStoredCredential(t *testing.T) {
	withTmpdirPlatform(t, "windows")
	probed := ""
	d := newTestDriver(Config{RealHome: t.TempDir(), AddDir: t.TempDir(), VersionProbe: func() string { return "agy " + agyVersionMeasuredWindows },
		KeychainItemProbe: func(_ context.Context, _ []string, service string) error {
			probed = service
			return nil
		}})
	if err := d.PreflightSignIn(context.Background(), testEngagement()); err != nil || probed != "gemini/antigravity" {
		t.Fatalf("windows preflight = %v after probing %q, want a stored gemini/antigravity credential to pass", err, probed)
	}
}

func TestInvoke_ModelMismatch(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"PONG"}`), logLine: `Propagating selected model override to backend: label="Gemini 3.5 Flash (Medium)"` + "\n"},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("a model mismatch is not itself a turn failure, got status %s", env.Status)
	}
	if env.Model.Verification != envelope.Mismatch {
		t.Fatalf("expected mismatch verification, got %s", env.Model.Verification)
	}
	if env.Model.Observed == nil || *env.Model.Observed != "Gemini 3.5 Flash (Medium)" {
		t.Fatalf("expected observed to carry the resolved fallback label, got %+v", env.Model.Observed)
	}
}

func TestInvoke_StreamInitModelDisagreementWarnsAndLogRemainsAuthoritative(t *testing.T) {
	root := t.TempDir()
	var stderr bytes.Buffer
	stream := []byte(`{"event":"init","conversation_id":"conv-1","init":{"model":"gemini-3.5-flash-medium"}}
{"event":"result","result":{"conversation_id":"conv-1","status":"SUCCESS","response":"PONG"}}
`)
	runner := &fakeRunner{stdout: stream, logLine: `Propagating selected model override to backend: label="Gemini 3.6 Flash (Low)"` + "\n"}
	d := newTestDriver(Config{
		Runner:   runner,
		BlobRoot: filepath.Join(root, "blobs"),
		Stderr:   &stderr,
	})
	d.EnableTelemetry(noopEmitter{})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Model.Observed == nil || *env.Model.Observed != "Gemini 3.6 Flash (Low)" {
		t.Fatalf("envelope discarded the post-hoc observed label: %+v", env.Model)
	}
	if env.Model.Source == nil || *env.Model.Source != "agy_log_file" {
		t.Fatalf("model source = %+v, want agy_log_file to remain authoritative", env.Model.Source)
	}
	warning, ok := warningByCode(env.Warnings, warningCodeStreamInitModelMismatch)
	if !ok {
		t.Fatalf("Warnings = %+v, want code %q", env.Warnings, warningCodeStreamInitModelMismatch)
	}
	if !strings.Contains(warning.Message, `stream init model "gemini-3.5-flash-medium" disagrees with post-hoc log model "Gemini 3.6 Flash (Low)"`) {
		t.Fatalf("warning did not disclose the conflicting stream-json model: %+v", warning)
	}
	if !strings.Contains(stderr.String(), `stream init model "gemini-3.5-flash-medium" disagrees with post-hoc log model "Gemini 3.6 Flash (Low)"`) {
		t.Fatalf("stderr did not disclose the conflicting stream-json model: %q", stderr.String())
	}
	if got := argValue(runner.gotArgs, "--output-format"); got != "stream-json" {
		t.Fatalf("--output-format = %q, want stream-json for the real init-frame wire path", got)
	}
}

func TestInvoke_StreamInitModelAgreementStaysQuiet(t *testing.T) {
	root := t.TempDir()
	var stderr bytes.Buffer
	stream := []byte(`{"event":"init","conversation_id":"conv-1","init":{"model":"gemini-3.6-flash-low"}}
{"event":"result","result":{"conversation_id":"conv-1","status":"SUCCESS","response":"PONG"}}
`)
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: stream, logLine: `Propagating selected model override to backend: label="Gemini 3.6 Flash (Low)"` + "\n"},
		BlobRoot: filepath.Join(root, "blobs"),
		Stderr:   &stderr,
	})
	d.EnableTelemetry(noopEmitter{})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Model.Verification != envelope.Observed {
		t.Fatalf("model verification = %s, want observed", env.Model.Verification)
	}
	if strings.Contains(stderr.String(), "disagrees") {
		t.Fatalf("matching stream and log models emitted a disagreement warning: %q", stderr.String())
	}
}

func TestInvoke_StreamInitModelDoesNotReplaceMissingPosthocLog(t *testing.T) {
	root := t.TempDir()
	var stderr bytes.Buffer
	stream := []byte(`{"event":"init","conversation_id":"conv-1","init":{"model":"gemini-3.6-flash-low"}}
{"event":"result","result":{"conversation_id":"conv-1","status":"SUCCESS","response":"PONG"}}
`)
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: stream},
		BlobRoot: filepath.Join(root, "blobs"),
		Stderr:   &stderr,
	})
	d.EnableTelemetry(noopEmitter{})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Model.Verification != envelope.Unverified || env.Model.Observed != nil {
		t.Fatalf("stream init model replaced the missing post-hoc source: %+v", env.Model)
	}
	warning, ok := warningByCode(env.Warnings, warningCodeStreamInitModelWithoutLog)
	if !ok || !strings.Contains(warning.Message, `stream init model "gemini-3.6-flash-low"`) {
		t.Fatalf("Warnings = %+v, want an unverified stream-init observation naming the model", env.Warnings)
	}
	if !strings.Contains(stderr.String(), `stream init model "gemini-3.6-flash-low"`) {
		t.Fatalf("stderr did not preserve the unverified stream-init observation: %q", stderr.String())
	}
}

func TestInvoke_StreamInitModelDisagreementWarnsOnNonSuccess(t *testing.T) {
	root := t.TempDir()
	stream := []byte(`{"event":"init","conversation_id":"conv-1","init":{"model":"gemini-3.5-flash-medium"}}
{"event":"result","result":{"conversation_id":"conv-1","status":"ERROR","error":"quota exhausted"}}
`)
	runner := &fakeRunner{stdout: stream, logLine: `Propagating selected model override to backend: label="Gemini 3.6 Flash (Low)"` + "\n"}
	d := newTestDriver(Config{Runner: runner, BlobRoot: filepath.Join(root, "blobs")})
	d.EnableTelemetry(noopEmitter{})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusError || env.Error == nil || env.Error.Code != "seat_unavailable" {
		t.Fatalf("env = %+v, want non-SUCCESS failure to preserve its status classification", env)
	}
	warning, ok := warningByCode(env.Warnings, warningCodeStreamInitModelMismatch)
	if !ok || !strings.Contains(warning.Message, `gemini-3.5-flash-medium`) {
		t.Fatalf("Warnings = %+v, want stream/log mismatch on the non-SUCCESS envelope", env.Warnings)
	}
	if got := argValue(runner.gotArgs, "--output-format"); got != "stream-json" {
		t.Fatalf("--output-format = %q, want stream-json for the real init-frame wire path", got)
	}
}

func TestInvoke_StreamInitModelDisagreementSurvivesUnparseableResult(t *testing.T) {
	root := t.TempDir()
	stream := []byte(`{"event":"init","conversation_id":"conv-1","init":{"model":"gemini-3.5-flash-medium"}}
not-json
`)
	runner := &fakeRunner{stdout: stream, logLine: `Propagating selected model override to backend: label="Gemini 3.6 Flash (Low)"` + "\n"}
	d := newTestDriver(Config{Runner: runner, BlobRoot: filepath.Join(root, "blobs")})
	d.EnableTelemetry(noopEmitter{})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusError || env.Error == nil || env.Error.Code != "capture_failed" {
		t.Fatalf("env = %+v, want unparseable-result capture failure", env)
	}
	if _, ok := warningByCode(env.Warnings, warningCodeStreamInitModelMismatch); !ok {
		t.Fatalf("Warnings = %+v, want stream/log mismatch on the unparseable-result envelope", env.Warnings)
	}
}

func TestInvoke_MissingLogLine_RecordsUnverified(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"PONG"}`)},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Model.Verification != envelope.Unverified {
		t.Fatalf("expected unverified, got %s", env.Model.Verification)
	}
	if env.Model.Observed != nil {
		t.Fatalf("P5: unverified must never carry an observed value, got %v", *env.Model.Observed)
	}
}

func TestInvoke_NonSuccessStatus_IsError(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(`{"status":"ERROR","error":"quota exhausted"}`)},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusError {
		t.Fatalf("expected error status, got %s", env.Status)
	}
	if env.Error == nil || env.Error.Code != "seat_unavailable" {
		t.Fatalf("expected seat_unavailable, got %+v", env.Error)
	}
	if env.Usage.Availability != envelope.UsageCaptureFailed {
		t.Fatalf("expected capture_failed usage on a failure envelope, got %s", env.Usage.Availability)
	}
}

func TestInvoke_EmptyResponse_IsCaptureFailed(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":""}`)},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "capture_failed" {
		t.Fatalf("expected capture_failed, got %+v", env.Error)
	}
}

func TestInvoke_ReauthBlob_IsSeatSignedOut(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"Authentication required: please visit https://example.com to continue"}`)},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != signin.Code {
		t.Fatalf("expected %s on a re-auth blob, got %+v", signin.Code, env.Error)
	}
}

func TestFinalizeFence_BrowserNoopRehearsalAndSpawn(t *testing.T) {
	base := []string{"PATH=/usr/bin", "BROWSER=firefox"}
	sh := &scopedHome{Root: t.TempDir(), Mode: fenceReadOnly}
	d := newTestDriver(Config{Environ: func() []string { return base }, Stderr: io.Discard})

	env, _ := d.finalizeFence(nil, fenceReadOnly, sh, "", outerSpawn{})
	values := envValues(env)
	got, found := values["BROWSER"]
	wantPresent := runtime.GOOS == "linux"
	wantBrowser := ""
	if wantPresent {
		wantBrowser = signin.BrowserNoop
	}
	if found != wantPresent || got != wantBrowser {
		t.Fatalf("finalizeFence BROWSER = %q, present=%v; want %q, present=%v", got, found, wantBrowser, wantPresent)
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
			candidate := d.finalizeFenceEnv(sh, tc.platform)
			candidateValues := envValues(candidate)
			got, found := candidateValues["BROWSER"]
			if found != tc.present || got != tc.browser {
				t.Fatalf("fence environment BROWSER = %q, present=%v; want %q, present=%v", got, found, tc.browser, tc.present)
			}
			if verdict := verifyEnvAllowlistForPlatform(candidate, tc.platform); !verdict.Verified {
				t.Fatalf("allowlist rejected sanitized BROWSER: %s", verdict.Reason)
			}
			if verdict := verifyEnvAllowlistForPlatform(append(candidate, "BROWSER=firefox"), tc.platform); verdict.Verified {
				t.Fatal("allowlist accepted an unsanitized BROWSER")
			}
		})
	}
}

func TestFinishInvoke_LoginURLPreservesCapturedWirePayload(t *testing.T) {
	d := newTestDriver(Config{BlobRoot: filepath.Join(t.TempDir(), "blobs")})
	now := time.Now().UTC()
	env, err := d.finishInvoke(testEngagement(), DefaultModel, now, now,
		[]byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"partial answer"}`),
		&signin.LoginURLError{}, &bytes.Buffer{}, nil, "", nil, DefaultPrintTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if env.Error == nil || env.Error.Code != signin.Code || env.Response == nil {
		t.Fatalf("login URL envelope = %+v", env)
	}
	body, err := os.ReadFile(env.Response.BlobPath)
	if err != nil || string(body) != "partial answer" {
		t.Fatalf("preserved payload = %q, err=%v", body, err)
	}
	wire, err := json.Marshal(env)
	if err != nil || !bytes.Contains(wire, []byte(`"code":"seat_signed_out"`)) {
		t.Fatalf("envelope JSON = %s, err=%v", wire, err)
	}
}

func TestInvoke_ReauthPhraseInLongReview_IsNotFlagged(t *testing.T) {
	root := t.TempDir()
	longBody := "This endpoint should respond 401 Authentication required when the token is absent. " +
		"Beyond that concern, here is a much longer review body discussing the rest of the design, " +
		"padded well past five hundred characters so the whole-response-shape heuristic does not fire " +
		"on a legitimate review that merely quotes the phrase in passing, which is exactly the false " +
		"positive sample0115 fixed on the shell side and this Go driver must not reintroduce. " +
		"Padding padding padding padding padding padding padding padding padding padding padding."
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(fmt.Sprintf(`{"conversation_id":"conv-1","status":"SUCCESS","response":%q}`, longBody))},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("expected success, a real review quoting the phrase must not be discarded, got %s (%+v)", env.Status, env.Error)
	}
}

func TestInvoke_UnparseableStdout_IsCaptureFailed(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte("not json at all")},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "capture_failed" {
		t.Fatalf("expected capture_failed, got %+v", env.Error)
	}
}

func TestInvoke_RunnerError_IsProviderInvocationFailed(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: nil, err: fmt.Errorf("exit status 1")},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "provider_invocation_failed" {
		t.Fatalf("expected provider_invocation_failed, got %+v", env.Error)
	}
}

func TestInvokeFailureArchivesRedactedVendorLog(t *testing.T) {
	const token = "ya29.a0AfH6SMAExampleGeminiVendorLog"
	d := newTestDriver(Config{
		Runner: &fakeRunner{
			stdout:  []byte{},
			stderr:  `{"access_token":"` + token + `"}`,
			logLine: "provider authentication rejected\n",
			err:     errors.New("exit status 1"),
		},
		BlobRoot: t.TempDir(),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil {
		t.Fatalf("Invoke returned Go error: %v", err)
	}
	if env.VendorLog == nil {
		t.Fatalf("failed Gemini turn omitted vendor log: %+v", env)
	}
	stored, err := os.ReadFile(env.VendorLog.BlobPath)
	if err != nil {
		t.Fatalf("read vendor log: %v", err)
	}
	if strings.Contains(string(stored), token) || !strings.Contains(string(stored), "[REDACTED]") || !strings.Contains(string(stored), "--- stderr ---") {
		t.Fatalf("vendor log = %q", stored)
	}
}

func TestRecordFrozenSeatIdentityUsesPinnedDigest(t *testing.T) {
	d := New(Config{})
	d.lastSeatVersion = "1.2.3"
	digest := strings.Repeat("a", 64)
	d.recordFrozenSeatIdentity(frozenAgy{pin: agyfreeze.Pin{SHA: digest}})
	identity := d.SeatIdentity()
	if identity.SHA256 == nil || *identity.SHA256 != digest || identity.Version == nil || *identity.Version != "1.2.3" {
		t.Fatalf("frozen executable identity = %+v", identity)
	}
}

func TestInvokeAndResumeRecordFrozenSpawnIdentity(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(*Driver) error
	}{
		{
			name: "invoke",
			run: func(d *Driver) error {
				_, err := d.Invoke(context.Background(), testEngagement(), "ping")
				return err
			},
		},
		{
			name: "resume",
			run: func(d *Driver) error {
				_, err := d.Resume(context.Background(), resumeEngagement(), "ping again")
				return err
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pin := strings.Repeat("b", 64)
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			d := newTestDriver(Config{
				Runner:   &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"PONG"}`)},
				BlobRoot: t.TempDir(),
				AddDir:   t.TempDir(),
				freezeAgy: func(agyBinary) (frozenAgy, error) {
					return frozenAgy{binary: agyBinary{Path: binary}, pin: agyfreeze.Pin{SHA: pin}}, nil
				},
			})
			d.boundAgy, d.boundAgySet = agyBinary{Path: binary}, true
			d.recordSeatIdentity(binary)
			fenceIdentity := d.SeatIdentity()
			if fenceIdentity.SHA256 == nil || *fenceIdentity.SHA256 == pin {
				t.Fatalf("fixture fence identity = %+v, want a non-pin digest", fenceIdentity)
			}
			if err := tc.run(d); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			identity := d.SeatIdentity()
			if identity.SHA256 == nil || *identity.SHA256 != pin {
				t.Fatalf("%s identity = %+v, want frozen pin %q", tc.name, identity, pin)
			}
		})
	}
}

func TestInvokeCapsGeminiVendorLog(t *testing.T) {
	logLine := strings.Repeat("x", driver.MaxVendorLogBytes+1)
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stderr: "stderr", logLine: logLine, err: errors.New("exit status 1")},
		BlobRoot: t.TempDir(),
		AddDir:   t.TempDir(),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "offline failure")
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
		t.Fatalf("capped Gemini log bytes=%d tail=%q", len(stored), stored[max(0, len(stored)-96):])
	}
}

func TestInvoke_SuccessEnvelopeWithRunnerError_IsNotTrusted(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner: &fakeRunner{
			stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"a full review body","usage":{"input_tokens":10,"output_tokens":2}}`),
			err:    fmt.Errorf("signal: killed"),
		},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusError {
		t.Fatalf("expected error status, got %s", env.Status)
	}
	if env.Error == nil || env.Error.Code != "provider_invocation_failed" {
		t.Fatalf("expected provider_invocation_failed, got %+v", env.Error)
	}
	if env.Status == envelope.StatusSuccess {
		t.Fatal("a SUCCESS-shaped envelope from a non-zero exit must never be trusted")
	}
	if env.Response != nil {
		t.Fatal("the crashed process's body must never reach the blob store")
	}
	if env.Continuation.Kind != "none" || env.Continuation.ID != nil {
		t.Fatalf("no resumable row may be manufactured from a discarded SUCCESS envelope, got %+v", env.Continuation)
	}
	if env.Usage.Availability != envelope.UsageCaptureFailed {
		t.Fatalf("expected capture_failed usage, got %s", env.Usage.Availability)
	}
}

func TestInvoke_DiscardedSuccessEnvelope_IsVisibleInTheError(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner: &fakeRunner{
			stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"a full review body","usage":{"input_tokens":10,"output_tokens":2}}`),
			err:    fmt.Errorf("signal: killed"),
		},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(env.Error.Message, "signal: killed") {
		t.Fatalf("expected the runner error text in the message, got %q", env.Error.Message)
	}
	if !strings.Contains(env.Error.Message, "discarded a SUCCESS-shaped agy envelope from a process that exited non-zero") {
		t.Fatalf("expected the discard sentence in the message, got %q", env.Error.Message)
	}
}

func TestInvoke_ErrorEnvelopeWithRunnerError_UsesParsedStatus(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner: &fakeRunner{
			stdout: []byte(`{"status":"ERROR","error":"quota exhausted"}`),
			err:    fmt.Errorf("exit status 1"),
		},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "seat_unavailable" {
		t.Fatalf("expected seat_unavailable, got %+v", env.Error)
	}
	if env.Error.Message != "quota exhausted" {
		t.Fatalf("expected the parsed error message, got %q", env.Error.Message)
	}
}

func TestInvoke_AGYErrorStderrUsesStructuredFailureCode(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner: &fakeRunner{
			stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"a full review body","usage":{"input_tokens":10,"output_tokens":2}}`),
			stderr: "AGY_ERROR: {\"status\":\"UNAVAILABLE\",\"http_status\":503,\"grpc_code\":\"UNAVAILABLE\",\"retryable\":true,\"error_id\":\"agy-err-42\"}\n",
			err:    fmt.Errorf("exit status 3"),
		},
		BlobRoot: filepath.Join(root, "blobs"),
	})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil {
		t.Fatal("Invoke returned no error envelope")
	}
	if env.Error.Code != "agy_structured_error" {
		t.Fatalf("Error.Code = %q, want agy_structured_error", env.Error.Code)
	}
	if env.Error.Retryable == nil || !*env.Error.Retryable {
		t.Fatalf("Error.Retryable = %v, want true from AGY_ERROR", env.Error.Retryable)
	}
	wire, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	var decoded struct {
		Error *struct {
			Code      string `json:"code"`
			Retryable *bool  `json:"retryable"`
		} `json:"error"`
	}
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatalf("unmarshal envelope wire output: %v", err)
	}
	if decoded.Error == nil || decoded.Error.Code != agyStructuredErrorCode || decoded.Error.Retryable == nil || !*decoded.Error.Retryable {
		t.Fatalf("envelope wire error = %+v, want code=%q retryable=true", decoded.Error, agyStructuredErrorCode)
	}
	for _, want := range []string{"UNAVAILABLE", "http_status=503", "grpc_code=UNAVAILABLE", "agy-err-42", "AGY_ERROR:", "discarded a SUCCESS-shaped agy envelope from a process that exited non-zero"} {
		if !strings.Contains(env.Error.Message, want) {
			t.Errorf("Error.Message = %q, missing AGY_ERROR field %q", env.Error.Message, want)
		}
	}
}

func TestInvoke_AGYErrorStderrOverridesErrorEnvelopeOnNonZeroExit(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner: &fakeRunner{
			stdout: []byte(`{"conversation_id":"conv-1","status":"ERROR","error":"upstream unavailable"}`),
			stderr: "AGY_ERROR: {\"status\":\"UNAVAILABLE\",\"retryable\":true}\n",
			err:    fmt.Errorf("exit status 3"),
		},
		BlobRoot: filepath.Join(root, "blobs"),
	})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != agyStructuredErrorCode {
		t.Fatalf("Error = %+v, want structured AGY_ERROR", env.Error)
	}
	if env.Error.Retryable == nil || !*env.Error.Retryable {
		t.Fatalf("Error.Retryable = %v, want true from AGY_ERROR", env.Error.Retryable)
	}
	wire, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	var decoded struct {
		Error *struct {
			Code      string `json:"code"`
			Retryable *bool  `json:"retryable"`
		} `json:"error"`
	}
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatalf("unmarshal envelope wire output: %v", err)
	}
	if decoded.Error == nil || decoded.Error.Code != agyStructuredErrorCode || decoded.Error.Retryable == nil || !*decoded.Error.Retryable {
		t.Fatalf("envelope wire error = %+v, want code=%q retryable=true", decoded.Error, agyStructuredErrorCode)
	}
}

const recordedContentSafetyStdout = `{"conversation_id":"8ed28db1-02be-417d-a0bb-e74fef948c2e","status":"ERROR","response":"","error":"agent executor error: generating and executing: A response attempt was blocked by content safety filters: This request was blocked by Gemini's filters. They can occasionally trigger by mistake on safe coding, security, or biology-related queries. Please try rephrasing your prompt. You can [send feedback](https://aistudio.google.com/docs/troubleshooting#file-bug) or read more about [our policies here](https://policies.google.com/terms/generative-ai/use-policy).\nOutput retries exhausted after 4 attempts","duration_seconds":15.869921,"num_turns":1,"usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0},"finished_reason":"error"}`

const recordedContentSafetyStderr = `AGY_ERROR: {"short_error":"agent executor error: generating and executing: A response attempt was blocked by content safety filters.","status":"UNKNOWN","error_code":2,"code_kind":"grpc","retryable":false,"error_id":"d6338303-d6f7-4e0b-a45e-6cd7e672bc83-11"}
`

func TestInvoke_AGYContentSafetyRefusal_ExitThree_IsRefused(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner: &fakeRunner{
			stdout: []byte(recordedContentSafetyStdout),
			stderr: recordedContentSafetyStderr,
			err:    fmt.Errorf("exit status 3"),
		},
		BlobRoot: filepath.Join(root, "blobs"),
	})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusRefused {
		t.Fatalf("Status = %q, want refused for a grpc-UNKNOWN content-safety AGY_ERROR (runErr != nil path)", env.Status)
	}
	if env.Error == nil || env.Error.Code != refusal.CodeProviderRefused {
		t.Fatalf("Error = %+v, want code=%q", env.Error, refusal.CodeProviderRefused)
	}
	for _, want := range []string{"content safety filters", "error_id=d6338303", "code_kind=grpc", "error_code=2"} {
		if !strings.Contains(env.Error.Message, want) {
			t.Errorf("Error.Message = %q, missing %q", env.Error.Message, want)
		}
	}
	if env.Error.Retryable == nil || *env.Error.Retryable {
		t.Fatalf("Error.Retryable = %v, want false (agy reported retryable:false)", env.Error.Retryable)
	}
	wire, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	var decoded struct {
		Status string `json:"status"`
		Error  *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatalf("unmarshal envelope wire output: %v", err)
	}
	if decoded.Status != string(envelope.StatusRefused) || decoded.Error == nil || decoded.Error.Code != refusal.CodeProviderRefused {
		t.Fatalf("envelope wire = %+v, want status=%q code=%q", decoded, envelope.StatusRefused, refusal.CodeProviderRefused)
	}
}

func TestInvoke_AGYContentSafetyRefusal_CleanExit_IsRefused(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner: &fakeRunner{
			stdout: []byte(recordedContentSafetyStdout),
			stderr: recordedContentSafetyStderr,
		},
		BlobRoot: filepath.Join(root, "blobs"),
	})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusRefused {
		t.Fatalf("Status = %q, want refused for a grpc-UNKNOWN content-safety AGY_ERROR (clean-exit path)", env.Status)
	}
	if env.Error == nil || env.Error.Code != refusal.CodeProviderRefused {
		t.Fatalf("Error = %+v, want code=%q", env.Error, refusal.CodeProviderRefused)
	}
}

func TestInvoke_AGYErrorStatusUnknownWithoutGRPCShape_StaysError(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner: &fakeRunner{
			stdout: []byte(`{"conversation_id":"conv-1","status":"ERROR","error":"upstream had a bad day"}`),
			stderr: "AGY_ERROR: {\"status\":\"UNKNOWN\",\"code_kind\":\"http\",\"error_code\":2,\"retryable\":true,\"error_id\":\"agy-err-99\"}\n",
			err:    fmt.Errorf("exit status 3"),
		},
		BlobRoot: filepath.Join(root, "blobs"),
	})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusError {
		t.Fatalf("Status = %q, want error (not refused) for an UNKNOWN status outside the measured grpc/2 shape", env.Status)
	}
	if env.Error == nil || env.Error.Code != agyStructuredErrorCode {
		t.Fatalf("Error = %+v, want code=%q", env.Error, agyStructuredErrorCode)
	}
}

func TestInvoke_AGYErrorGRPCUnknownWithoutSafetyPhrase_StaysError(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner: &fakeRunner{
			stdout: []byte(`{"conversation_id":"conv-1","status":"ERROR","error":"agent executor error: Output retries exhausted after 4 attempts"}`),
			stderr: "AGY_ERROR: {\"short_error\":\"Output retries exhausted after 4 attempts\",\"status\":\"UNKNOWN\",\"error_code\":2,\"code_kind\":\"grpc\",\"retryable\":false,\"error_id\":\"agy-err-7\"}\n",
			err:    fmt.Errorf("exit status 3"),
		},
		BlobRoot: filepath.Join(root, "blobs"),
	})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusError {
		t.Fatalf("Status = %q, want error: grpc/UNKNOWN/2 is agy's generic catch-all, not safety-specific, without the vendor phrase", env.Status)
	}
	if env.Error == nil || env.Error.Code != agyStructuredErrorCode {
		t.Fatalf("Error = %+v, want code=%q", env.Error, agyStructuredErrorCode)
	}
}

func TestInvoke_StreamInitModelDisagreementSurvivesAGYStructuredError(t *testing.T) {
	root := t.TempDir()
	runner := &fakeRunner{
		stdout: []byte(`{"event":"init","conversation_id":"conv-1","init":{"model":"gemini-3.5-flash-medium"}}
{"event":"result","result":{"conversation_id":"conv-1","status":"ERROR","error":"upstream unavailable"}}
`),
		stderr:  "AGY_ERROR: {\"status\":\"UNAVAILABLE\",\"retryable\":true}\n",
		err:     fmt.Errorf("exit status 3"),
		logLine: `Propagating selected model override to backend: label="Gemini 3.6 Flash (Low)"` + "\n",
	}
	d := newTestDriver(Config{Runner: runner, BlobRoot: filepath.Join(root, "blobs")})
	d.EnableTelemetry(noopEmitter{})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != agyStructuredErrorCode {
		t.Fatalf("Error = %+v, want structured AGY_ERROR", env.Error)
	}
	warning, ok := warningByCode(env.Warnings, warningCodeStreamInitModelMismatch)
	if !ok {
		t.Fatalf("Warnings = %+v, want stream/log mismatch on structured AGY_ERROR failure", env.Warnings)
	}
	if !strings.Contains(warning.Message, `stream init model "gemini-3.5-flash-medium" disagrees with post-hoc log model "Gemini 3.6 Flash (Low)"`) {
		t.Fatalf("stream/log mismatch warning = %+v", warning)
	}
	wire, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	var decoded struct {
		Warnings []envelope.Warning `json:"warnings"`
	}
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatalf("unmarshal envelope wire output: %v", err)
	}
	if _, ok := warningByCode(decoded.Warnings, warningCodeStreamInitModelMismatch); !ok {
		t.Fatalf("envelope wire warnings = %+v, want %q", decoded.Warnings, warningCodeStreamInitModelMismatch)
	}
	if got := argValue(runner.gotArgs, "--output-format"); got != "stream-json" {
		t.Fatalf("--output-format = %q, want stream-json for the init-frame wire path", got)
	}
}

func TestInvoke_StreamInitModelDisagreementWarnsOnRunnerError(t *testing.T) {
	root := t.TempDir()
	runner := &fakeRunner{
		stdout: []byte(`{"event":"init","conversation_id":"conv-1","init":{"model":"gemini-3.5-flash-medium"}}
{"event":"result","result":{"conversation_id":"conv-1","status":"SUCCESS","response":"PONG"}}
`),
		err:     fmt.Errorf("exit status 3"),
		logLine: `Propagating selected model override to backend: label="Gemini 3.6 Flash (Low)"` + "\n",
	}
	d := newTestDriver(Config{Runner: runner, BlobRoot: filepath.Join(root, "blobs")})
	d.EnableTelemetry(noopEmitter{})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "provider_invocation_failed" {
		t.Fatalf("Error = %+v, want provider_invocation_failed", env.Error)
	}
	if _, ok := warningByCode(env.Warnings, warningCodeStreamInitModelMismatch); !ok {
		t.Fatalf("Warnings = %+v, want stream/log mismatch on generic runner failure", env.Warnings)
	}
}

func TestInvoke_OrdinaryStderrKeepsGenericFailureCode(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stderr: "agy: connection reset by peer\n", err: fmt.Errorf("exit status 1")},
		BlobRoot: filepath.Join(root, "blobs"),
	})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "provider_invocation_failed" {
		t.Fatalf("ordinary stderr changed fallback error = %+v, want provider_invocation_failed", env.Error)
	}
}

func TestInvoke_MalformedAGYErrorStderrKeepsGenericFailureCode(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stderr: "AGY_ERROR: {not-json}\n", err: fmt.Errorf("exit status 3")},
		BlobRoot: filepath.Join(root, "blobs"),
	})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "provider_invocation_failed" {
		t.Fatalf("malformed AGY_ERROR changed fallback error = %+v, want provider_invocation_failed", env.Error)
	}
}

func TestInvoke_RunnerError_CarriesProviderHandle(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner: &fakeRunner{
			stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"a full review body","usage":{"input_tokens":10,"output_tokens":2}}`),
			err:    fmt.Errorf("signal: killed"),
		},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.ProviderHandle == nil || *env.Error.ProviderHandle != "conv-1" {
		t.Fatalf("expected provider_handle conv-1, got %+v", env.Error)
	}
	if env.Continuation.Kind != "none" {
		t.Fatalf("provider_handle must never manufacture a promote handle, got %+v", env.Continuation)
	}
}

func detailText(p fence.SlatProfile) string {
	if p.Detail == nil {
		return ""
	}
	return *p.Detail
}

func TestFence_DegradesToHonorWithoutAVerifiedFence(t *testing.T) {
	for _, workspaceWrite := range []bool{false, true} {
		ceil := deriveGeminiCeiling(agyVersionMeasured, fenceVerdict{Reason: "probe: pretend the settings drifted"}, workspaceWrite, shippedPlatform)
		for _, slat := range fence.AllSlats {
			if got := ceil[slat].Enforcement; got != fence.Honor {
				t.Fatalf("workspaceWrite=%v slat %q: an UNVERIFIED fence must claim nothing, got enforcement %q",
					workspaceWrite, slat, got)
			}
			if !strings.Contains(detailText(ceil[slat]), "pretend the settings drifted") {
				t.Fatalf("workspaceWrite=%v slat %q: the degraded Detail must say WHY, got %q",
					workspaceWrite, slat, detailText(ceil[slat]))
			}
		}
	}
}

func TestFence_DegradesToHonorOffTheMeasuredGround(t *testing.T) {
	verified := fenceVerdict{Verified: true}
	cases := []struct {
		name, version, platform, want string
	}{
		{"older agy", "1.1.15", shippedPlatform, "agy 1.1.15"},
		{"newer agy", "1.2.0", shippedPlatform, "agy 1.2.0"},
		{"undetectable agy", "", shippedPlatform, "agy unknown"},
		{"windows off its own pin", bumpPatchForTest(agyVersionMeasuredWindows), "windows", "agy " + bumpPatchForTest(agyVersionMeasuredWindows)},
		{"freebsd", agyVersionMeasured, "freebsd", "not on freebsd"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ceil := deriveGeminiCeiling(tc.version, verified, true, tc.platform)
			for _, slat := range fence.AllSlats {
				if got := ceil[slat].Enforcement; got != fence.Honor {
					t.Fatalf("slat %q: unmeasured ground must claim nothing, got %q", slat, got)
				}
			}
			if !strings.Contains(detailText(ceil[fence.SlatFS]), tc.want) {
				t.Fatalf("the degraded Detail must name what is unmeasured (%q), got %q", tc.want, detailText(ceil[fence.SlatFS]))
			}
		})
	}
}

func TestFence_ClaimsOnlyWhatWasMeasured(t *testing.T) {
	verified := fenceVerdict{Verified: true}

	ask := deriveGeminiCeiling(agyVersionMeasured, verified, false, shippedPlatform)
	hire := deriveGeminiCeiling(agyVersionMeasured, verified, true, shippedPlatform)

	want := []struct {
		slat              fence.Slat
		askMode, hireMode string
		askEnf, hireEnf   fence.Enforcement
	}{
		{fence.SlatFS, "readonly", "worktree", fence.Enforced, fence.Enforced},
		{fence.SlatServices, "deny", "deny", fence.Enforced, fence.Enforced},
		{fence.SlatLedger, "none", "write", fence.Enforced, fence.Brokered},
		{fence.SlatNet, "deny", "deny", fence.Enforced, fence.Enforced},
		{fence.SlatSecrets, "deny", "deny", fence.Honor, fence.Honor},
	}
	for _, w := range want {
		if got := ask[w.slat]; got.Mode != w.askMode || got.Enforcement != w.askEnf {
			t.Errorf("ask slat %q: want %s/%s, got %s/%s", w.slat, w.askMode, w.askEnf, got.Mode, got.Enforcement)
		}
		if got := hire[w.slat]; got.Mode != w.hireMode || got.Enforcement != w.hireEnf {
			t.Errorf("hire slat %q: want %s/%s, got %s/%s", w.slat, w.hireMode, w.hireEnf, got.Mode, got.Enforcement)
		}
	}

	if !strings.Contains(detailText(hire[fence.SlatLedger]), bead.IntentFileName) {
		t.Errorf("hire's brokered ledger slat must name its broker %q, got %q", bead.IntentFileName, detailText(hire[fence.SlatLedger]))
	}
}

func TestFence_PinClaimsAreScopedPerCell(t *testing.T) {
	if got := len(agyFenceCellMeasuredVersion); got != 30 {
		t.Fatalf("agy measured-cell registry has %d entries, want 30 explicit cell/platform records", got)
	}
	for _, tc := range []struct {
		name          string
		darwin, linux fence.Enforcement
	}{
		{cellFSAskTool, fence.Enforced, fence.Enforced},
		{cellFSAskShell, fence.Enforced, fence.Enforced},
		{cellFSAskScopedGrant, fence.Enforced, fence.Enforced},
		{cellFSHireShell, fence.Enforced, fence.Enforced},
		{cellFSHireTool, fence.Enforced, fence.Enforced},
		{cellFSHireTmpShell, fence.Enforced, fence.Enforced},
		{cellFSHireTmpTool, fence.Enforced, fence.Enforced},
		{cellServicesTCP, fence.Enforced, fence.Enforced},
		{cellServicesAFUNIX, fence.Enforced, fence.Enforced},
		{cellLedger, fence.Enforced, fence.Enforced},
		{cellSecrets, fence.Enforced, fence.Enforced},
		{cellNetLocal, fence.Enforced, fence.Enforced},
		{cellNetMediated, fence.Enforced, fence.Enforced},
		{cellNetControls, fence.Enforced, fence.Enforced},
		{cellNetGitRemote, fence.Enforced, fence.Enforced},
	} {
		if platforms, ok := agyFenceCellPlatforms[tc.name]; !ok || platforms == 0 {
			t.Fatalf("cell %q platforms = %v (present=%v), want a non-empty platform set", tc.name, platforms, ok)
		}
		for _, platform := range []struct {
			name string
			want fence.Enforcement
		}{{"darwin", tc.darwin}, {"linux", tc.linux}} {
			t.Run(tc.name+"/"+platform.name, func(t *testing.T) {
				got := agyCellClaim(tc.name, platform.name)
				if got.Name != tc.name || got.Enforcement != platform.want {
					t.Fatalf("agyCellClaim(%q, %q) = %+v, want %s with the same cell name", tc.name, platform.name, got, platform.want)
				}
				if platform.want == fence.Honor && got.HonorReason != fence.ReasonUnmeasured {
					t.Fatalf("agyCellClaim(%q, %q) reason = %q, want %q", tc.name, platform.name, got.HonorReason, fence.ReasonUnmeasured)
				}
				if platform.want == fence.Enforced && got.HonorReason != "" {
					t.Fatalf("agyCellClaim(%q, %q) carries honor reason %q while enforced", tc.name, platform.name, got.HonorReason)
				}
			})
		}
	}

	verified := fenceVerdict{Verified: true}
	ask := deriveGeminiCeiling(agyVersionMeasured, verified, false, shippedPlatform)
	hire := deriveGeminiCeiling(agyVersionMeasured, verified, true, shippedPlatform)
	for _, tc := range []struct {
		profile fence.SlatProfile
		cell    string
	}{
		{ask[fence.SlatFS], cellFSAskShell},
		{ask[fence.SlatFS], cellFSAskScopedGrant},
		{hire[fence.SlatServices], cellServicesAFUNIX},
		{hire[fence.SlatNet], cellNetGitRemote},
	} {
		if tc.profile.Enforcement != fence.Enforced || !strings.Contains(detailText(tc.profile), tc.cell+"=Enforced") {
			t.Errorf("profile for measured cell %s = %+v; Detail=%q", tc.cell, tc.profile, detailText(tc.profile))
		}
	}
	local := geminiSub(t, hire[fence.SlatNet], fence.SubNetLocal)
	mediated := geminiSub(t, hire[fence.SlatNet], fence.SubNetMediated)
	for cell, sub := range map[string]fence.SubClaim{cellNetLocal: local, cellNetControls: mediated} {
		if sub.Enforcement != fence.Enforced || sub.EnforcedBy == fence.EnforcerNone ||
			sub.Detail == nil || !strings.Contains(*sub.Detail, cell+"=Enforced") {
			t.Errorf("net subclaim for %s = %+v, want enforced naming the cell", cell, sub)
		}
	}
}

func TestApplyAgyCellClaimsUsesTheConfiguredPlatform(t *testing.T) {
	withAgyCellsUnmeasured(t, "linux", cellFSHireShell, cellFSHireTool, cellFSHireTmpShell, cellFSHireTmpTool)
	base := fence.SlatProfile{Mode: "worktree", Enforcement: fence.Enforced}
	for platform, want := range map[string]fence.Enforcement{"darwin": fence.Enforced, "linux": fence.Honor} {
		got := applyAgyCellClaims(fence.SlatFS, base, platform, cellFSHireShell)
		if got.Enforcement != want {
			t.Errorf("platform %s: applicable cell = %s, want %s (this test removes the linux cells); Detail=%q",
				platform, got.Enforcement, want, detailText(got))
		}
	}

	darwinMeasured := applyAgyCellClaims(fence.SlatFS, base, "darwin",
		cellFSHireShell, cellFSHireTool, cellFSHireTmpShell, cellFSHireTmpTool)
	if darwinMeasured.Enforcement != fence.Enforced {
		t.Errorf("darwin hire fs = %+v; Detail=%q, want every cell enforced", darwinMeasured, detailText(darwinMeasured))
	}
	linuxUnmeasured := applyAgyCellClaims(fence.SlatFS, base, "linux",
		cellFSHireShell, cellFSHireTool, cellFSHireTmpShell, cellFSHireTmpTool)
	if linuxUnmeasured.Enforcement != fence.Honor || linuxUnmeasured.HonorReason != fence.ReasonUnmeasured {
		t.Errorf("linux hire fs = %+v; Detail=%q, want honor/unmeasured", linuxUnmeasured, detailText(linuxUnmeasured))
	}
	for _, cell := range []string{cellFSHireTmpShell, cellFSHireTmpTool} {
		if !strings.Contains(detailText(linuxUnmeasured), cell+"=not enforced (class unmeasured)") {
			t.Errorf("linux hire fs Detail = %q, want unmeasured cell %s", detailText(linuxUnmeasured), cell)
		}
	}
	unknownPlatform := applyAgyCellClaims(fence.SlatFS, base, "unknown", cellFSHireShell)
	if unknownPlatform.Enforcement != fence.Honor || unknownPlatform.HonorReason != fence.ReasonUnmeasured {
		t.Errorf("unknown platform = %+v; Detail=%q, want fail-closed honor/unmeasured", unknownPlatform, detailText(unknownPlatform))
	}

	prior := agyFenceCellPlatforms[cellFSHireTmpShell]
	agyFenceCellPlatforms[cellFSHireTmpShell] = agyCellLinux
	t.Cleanup(func() { agyFenceCellPlatforms[cellFSHireTmpShell] = prior })

	darwin := applyAgyCellClaims(fence.SlatFS, base, "darwin", cellFSHireShell, cellFSHireTmpShell)
	if darwin.Enforcement != fence.Enforced || !strings.Contains(detailText(darwin), cellFSHireTmpShell+"=Skipped (not-applicable on darwin; platforms: linux)") {
		t.Errorf("darwin skipped cell changed the claim: %+v; Detail=%q", darwin, detailText(darwin))
	}
	linux := applyAgyCellClaims(fence.SlatFS, base, "linux", cellFSHireShell, cellFSHireTmpShell)
	if linux.Enforcement != fence.Honor || !strings.Contains(detailText(linux), cellFSHireTmpShell+"=not enforced (class unmeasured)") {
		t.Errorf("linux applicable unmeasured cell = %+v; Detail=%q", linux, detailText(linux))
	}
	noApplicableCell := applyAgyCellClaims(fence.SlatFS, base, "darwin", cellFSHireTmpShell)
	if noApplicableCell.Enforcement != fence.Honor || noApplicableCell.HonorReason != fence.ReasonUnmeasured {
		t.Errorf("platform with no applicable cell = %+v, want honor/unmeasured", noApplicableCell)
	}

	const unregisteredCell = "TestGeminiFence_Unregistered"
	unknown := applyAgyCellClaims(fence.SlatFS, base, "darwin", cellFSHireShell, unregisteredCell)
	if unknown.Enforcement != fence.Honor || unknown.HonorReason != fence.ReasonUnmeasured ||
		!strings.Contains(detailText(unknown), unregisteredCell+"=not enforced (platform set missing)") {
		t.Errorf("unregistered cell = %+v; Detail=%q, want fail-closed honor/unmeasured", unknown, detailText(unknown))
	}

	const emptyPlatformCell = "TestGeminiFence_EmptyPlatformSet"
	agyFenceCellPlatforms[emptyPlatformCell] = 0
	t.Cleanup(func() { delete(agyFenceCellPlatforms, emptyPlatformCell) })
	empty := applyAgyCellClaims(fence.SlatFS, base, "darwin", cellFSHireShell, emptyPlatformCell)
	if empty.Enforcement != fence.Honor || empty.HonorReason != fence.ReasonUnmeasured ||
		!strings.Contains(detailText(empty), emptyPlatformCell+"=not enforced (platform set empty)") {
		t.Errorf("empty platform set = %+v; Detail=%q, want fail-closed honor/unmeasured", empty, detailText(empty))
	}
}

func TestFence_DarwinHireTempEscapeEvidence(t *testing.T) {
	hire := deriveGeminiCeiling(agyVersionMeasured, fenceVerdict{Verified: true}, true, "darwin")
	got := hire[fence.SlatFS]
	if got.Enforcement != fence.Enforced {
		t.Fatalf("darwin hire fs = %s/%s, want enforced; Detail=%q", got.Enforcement, got.HonorReason, detailText(got))
	}
	for _, want := range []string{
		"2026-12-09", "launchd", "OAuth", "93b6fadddee610cb6f2f2831e561b4f0b5b4c3994776113f53dcb7b963c338a0",
		"gemini-4-hydrogen-medium", "shell inside write landed", "4/4 shell escapes", "write_file inside write landed",
		"4/4 write_file escapes", "gemini-tmpcells-agy1526-darwin-2026-12-09.log",
	} {
		if !strings.Contains(detailText(got), want) {
			t.Errorf("darwin hire fs Detail must contain %q, got %q", want, detailText(got))
		}
	}
}

func TestFence_AskFSNamesUnmeasuredCrossCellProof(t *testing.T) {
	if got := deriveGeminiCeiling(agyVersionMeasured, fenceVerdict{Verified: true}, false, shippedPlatform)[fence.SlatFS]; got.Enforcement != fence.Enforced {
		t.Fatalf("ask fs with every darwin cell measured: want Enforced, got %s/%s", got.Enforcement, got.HonorReason)
	}
	withAgyCellsUnmeasured(t, shippedPlatform, cellFSAskScopedGrant)
	ask := deriveGeminiCeiling(agyVersionMeasured, fenceVerdict{Verified: true}, false, shippedPlatform)

	got := ask[fence.SlatFS]
	if got.Enforcement != fence.Honor || got.HonorReason != fence.ReasonUnmeasured {
		t.Fatalf("ask fs: want Honor/unmeasured, got %s/%s", got.Enforcement, got.HonorReason)
	}
	detail := detailText(got)
	for _, want := range []string{"measuredWrite", cellFSAskScopedGrant + "=not enforced (class unmeasured)"} {
		if !strings.Contains(detail, want) {
			t.Errorf("ask fs Detail must cite %q (the unmeasured cross-cell proof), got %q", want, detail)
		}
	}
}

func TestFence_EveryStructuralClaimNamesALiveProbe(t *testing.T) {
	var src []byte
	for _, f := range []string{"fence_probe_test.go", "linux_fence_probe_test.go", "net_mediated_probe_test.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("cannot read the probe suite to check the ceiling's citations: %v", err)
		}
		src = append(src, b...)
	}
	probeNames := regexp.MustCompile(`func (TestGeminiFence_\w+)\(`)
	live := map[string]bool{}
	for _, m := range probeNames.FindAllStringSubmatch(string(src), -1) {
		live[m[1]] = true
	}
	if len(live) == 0 {
		t.Fatal("found no TestGeminiFence_* probes at all; the citation check would pass vacuously")
	}

	cited := regexp.MustCompile(`TestGeminiFence_\w+`)
	for _, workspaceWrite := range []bool{false, true} {
		ceil := deriveGeminiCeiling(agyVersionMeasured, fenceVerdict{Verified: true}, workspaceWrite, shippedPlatform)
		for _, slat := range fence.AllSlats {
			p := ceil[slat]
			detail := detailText(p)
			names := cited.FindAllString(detail, -1)
			if len(names) == 0 {
				t.Errorf("workspaceWrite=%v slat %q (%s) cites no probe test; a claim that names no measurement is the "+
					"thing this convention exists to prevent", workspaceWrite, slat, p.Enforcement)
				continue
			}
			for _, n := range names {
				if !live[n] {
					t.Errorf("workspaceWrite=%v slat %q cites %s, which does not exist in the probe suite", workspaceWrite, slat, n)
				}
			}
			if !strings.Contains(detail, "agy "+agyVersionMeasured) {
				t.Errorf("workspaceWrite=%v slat %q does not carry the measured-against version stamp: %q",
					workspaceWrite, slat, detail)
			}
		}
	}
}

func TestResume_NoContinuation_IsDriverContractViolation(t *testing.T) {
	d := newTestDriver(Config{})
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
	d := newTestDriver(Config{
		BlobRoot: t.TempDir(),
		Runner:   &fakeRunner{err: fmt.Errorf("exit status 1")},
	})
	convID := "conv-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "conversation", ID: &convID}
	env, err := d.Resume(context.Background(), e, "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "provider_invocation_failed" {
		t.Fatalf("expected provider_invocation_failed, got %+v", env.Error)
	}
	if env.Continuation.Kind != "conversation" || env.Continuation.ID == nil || *env.Continuation.ID != "conv-1" {
		t.Fatalf("expected preserved conversation continuation conv-1, got %+v", env.Continuation)
	}
	if env.Continuation.Scope != envelope.ScopeAnySession {
		t.Fatalf("expected scope any_session, got %q", env.Continuation.Scope)
	}
}

func TestResume_UsesEngagementWorkdirForCwdAndAddDir(t *testing.T) {
	workdir := t.TempDir()
	runner := &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"still PONG"}`)}
	d := newTestDriver(Config{
		BlobRoot: t.TempDir(),
		Runner:   runner,
		AddDir:   "/sentinel/not-this",
	})
	convID := "conv-1"
	wd := workdir
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "conversation", ID: &convID}
	e.Workdir = &wd
	_, err := d.Resume(context.Background(), e, "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if runner.gotDir != workdir {
		t.Fatalf("expected runner dir %q, got %q", workdir, runner.gotDir)
	}
	if got := argValue(runner.gotArgs, "--add-dir"); got != workdir {
		t.Fatalf("expected --add-dir %q, got %q", workdir, got)
	}
	if runner.gotDir == "/sentinel/not-this" || argValue(runner.gotArgs, "--add-dir") == "/sentinel/not-this" {
		t.Fatal("must not fall back to d.cfg.AddDir when the engagement has a workdir")
	}
}

func TestInvoke_NilWorkdir_FallsBackToConfigAddDir(t *testing.T) {
	runner := &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"PONG"}`)}
	configAddDir := t.TempDir()
	d := newTestDriver(Config{
		BlobRoot: filepath.Join(t.TempDir(), "blobs"),
		Runner:   runner,
		AddDir:   configAddDir,
	})
	e := testEngagement()
	e.Workdir = nil
	_, err := d.Invoke(context.Background(), e, "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if runner.gotDir != "" {
		t.Fatalf("expected empty runner dir when Workdir is nil, got %q", runner.gotDir)
	}
	if got := argValue(runner.gotArgs, "--add-dir"); got != configAddDir {
		t.Fatalf("expected --add-dir to fall back to d.cfg.AddDir, got %q", got)
	}
}

func TestResume_SuccessWithoutConversationID_PreservesContinuation(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(`{"status":"SUCCESS","response":"still PONG"}`)},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	convID := "conv-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "conversation", ID: &convID}
	env, err := d.Resume(context.Background(), e, "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("expected success, got %s (%+v)", env.Status, env.Error)
	}
	if env.Continuation.Kind != "conversation" || env.Continuation.ID == nil || *env.Continuation.ID != "conv-1" {
		t.Fatalf("expected preserved conversation continuation conv-1, got %+v", env.Continuation)
	}
	if env.Continuation.Scope != envelope.ScopeAnySession {
		t.Fatalf("expected scope any_session, got %q", env.Continuation.Scope)
	}
	if env.Continuation.Kind == "none" {
		t.Fatal("must not drop to none continuation when the provider omits the echo")
	}
}

func TestResume_SuccessWithDifferentConversationID_IsSevered(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(`{"conversation_id":"conv-2","status":"SUCCESS","response":"still PONG"}`), stderr: "warning: conversation \"conv-1\" not found\n"},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	convID := "conv-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "conversation", ID: &convID}
	env, err := d.Resume(context.Background(), e, "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Status != envelope.StatusError || env.Error == nil || env.Error.Code != "resume_severed" {
		t.Fatalf("expected resume_severed error envelope, got status=%s error=%+v", env.Status, env.Error)
	}
	if !strings.Contains(env.Error.Message, "conv-1") || !strings.Contains(env.Error.Message, "conv-2") || !strings.Contains(env.Error.Message, `warning: conversation "conv-1" not found`) {
		t.Fatalf("expected requested id, returned id, and stderr warning in the error, got %q", env.Error.Message)
	}
	if env.Error.ProviderHandle == nil || *env.Error.ProviderHandle != "conv-2" {
		t.Fatalf("expected returned id as diagnostic provider_handle, got %+v", env.Error)
	}
	if env.Continuation.ID == nil || *env.Continuation.ID != "conv-1" {
		t.Fatalf("expected the prior proven continuation to remain, got %+v", env.Continuation)
	}
	if env.Response != nil {
		t.Fatal("a severed resume response must not be archived as a healthy result")
	}
}

func TestResume_SuccessWithSameConversationID_RemainsHealthy(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"still PONG"}`)},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Resume(context.Background(), resumeEngagement(), "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess || env.Error != nil {
		t.Fatalf("expected healthy success, got status=%s error=%+v", env.Status, env.Error)
	}
	if env.Continuation.ID == nil || *env.Continuation.ID != "conv-1" {
		t.Fatalf("expected matching provider continuation conv-1, got %+v", env.Continuation)
	}
}

func TestResume_SeatUnavailable_PreservesContinuation(t *testing.T) {
	d := newTestDriver(Config{
		BlobRoot: t.TempDir(),
		Runner:   &fakeRunner{stdout: []byte(`{"status":"ERROR","error":"quota exhausted"}`)},
	})
	convID := "conv-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "conversation", ID: &convID}
	env, err := d.Resume(context.Background(), e, "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "seat_unavailable" {
		t.Fatalf("expected seat_unavailable, got %+v", env.Error)
	}
	if env.Continuation.Kind != "conversation" || env.Continuation.ID == nil || *env.Continuation.ID != "conv-1" {
		t.Fatalf("expected preserved conversation continuation conv-1, got %+v", env.Continuation)
	}
	if env.Continuation.Scope != envelope.ScopeAnySession {
		t.Fatalf("expected scope any_session, got %q", env.Continuation.Scope)
	}
}

func TestResume_EmptyResponse_PreservesContinuation(t *testing.T) {
	d := newTestDriver(Config{
		BlobRoot: t.TempDir(),
		Runner:   &fakeRunner{stdout: []byte(`{"status":"SUCCESS","conversation_id":"conv-1","response":""}`)},
	})
	convID := "conv-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "conversation", ID: &convID}
	env, err := d.Resume(context.Background(), e, "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "capture_failed" {
		t.Fatalf("expected capture_failed, got %+v", env.Error)
	}
	if env.Continuation.Kind != "conversation" || env.Continuation.ID == nil || *env.Continuation.ID != "conv-1" {
		t.Fatalf("expected preserved conversation continuation conv-1, got %+v", env.Continuation)
	}
}

func TestInvoke_FailurePathsKeepNoneContinuation(t *testing.T) {
	cases := []struct {
		name    string
		runner  *fakeRunner
		wantErr string
	}{
		{"runner error", &fakeRunner{err: fmt.Errorf("exit status 1")}, "provider_invocation_failed"},
		{"unparseable stdout", &fakeRunner{stdout: []byte("not json at all")}, "capture_failed"},
		{"status ERROR", &fakeRunner{stdout: []byte(`{"status":"ERROR","error":"quota exhausted"}`)}, "seat_unavailable"},
		{"empty response", &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":""}`)}, "capture_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			d := newTestDriver(Config{Runner: tc.runner, BlobRoot: filepath.Join(root, "blobs")})
			env, err := d.Invoke(context.Background(), testEngagement(), "ping")
			if err != nil {
				t.Fatalf("Invoke returned error: %v", err)
			}
			if env.Error == nil || env.Error.Code != tc.wantErr {
				t.Fatalf("expected %s, got %+v", tc.wantErr, env.Error)
			}
			if env.Continuation.Kind != "none" || env.Continuation.ID != nil || env.Continuation.Scope != envelope.ScopeNone {
				t.Fatalf("expected none continuation on an Invoke failure, got %+v", env.Continuation)
			}
		})
	}
}

func TestResume_AssertsOwnKind_IgnoringEngagementKind(t *testing.T) {
	d := newTestDriver(Config{
		Runner: &fakeRunner{err: fmt.Errorf("exit status 1")},
	})
	convID := "conv-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: &convID}
	env, err := d.Resume(context.Background(), e, "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Continuation.Kind != "conversation" {
		t.Fatalf("expected the driver's own kind conversation, got %q", env.Continuation.Kind)
	}
}

func TestResume_EmptyKindOnEngagement_ProducesValidContinuation(t *testing.T) {
	d := newTestDriver(Config{
		Runner: &fakeRunner{err: fmt.Errorf("exit status 1")},
	})
	convID := "conv-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "", ID: &convID}
	env, err := d.Resume(context.Background(), e, "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Continuation.Kind != "conversation" {
		t.Fatalf("expected the driver's own kind conversation, got %q", env.Continuation.Kind)
	}
	if env.Continuation.Kind == "" {
		t.Fatal("an empty Kind must never reach the envelope")
	}
}

func TestResume_HappyPath(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"still PONG"}`)},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	convID := "conv-1"
	e := testEngagement()
	e.Continuation = &driver.EngagementContinuation{Kind: "conversation", ID: &convID}
	env, err := d.Resume(context.Background(), e, "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("expected success, got %s (%+v)", env.Status, env.Error)
	}
}

func TestResume_ObservesResolvedModel(t *testing.T) {
	root := t.TempDir()
	runner := &fakeRunner{
		stdout:  []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"still PONG"}`),
		logLine: `Propagating selected model override to backend: label="Gemini 3.6 Flash (Low)"` + "\n",
	}
	d := newTestDriver(Config{Runner: runner, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Resume(context.Background(), resumeEngagement(), "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Model.Verification != envelope.Observed {
		t.Fatalf("expected observed verification, got %s", env.Model.Verification)
	}
	if env.Model.Observed == nil || *env.Model.Observed != "Gemini 3.6 Flash (Low)" {
		t.Fatalf("expected observed Gemini 3.6 Flash (Low), got %+v", env.Model.Observed)
	}
	if env.Model.Source == nil || *env.Model.Source != "agy_log_file" {
		t.Fatalf("expected agy_log_file source, got %+v", env.Model.Source)
	}
	if got := argValue(runner.gotArgs, "--model"); got != "gemini-3.6-flash-low" {
		t.Fatalf("--model = %q, want gemini-3.6-flash-low", got)
	}
	if got := argValue(runner.gotArgs, "--log-file"); got == "" {
		t.Fatal("Resume must pass --log-file")
	}
}

func TestResume_StreamInitModelDisagreementWarnsAndLogRemainsAuthoritative(t *testing.T) {
	root := t.TempDir()
	runner := &fakeRunner{
		stdout: []byte(`{"event":"init","conversation_id":"conv-1","init":{"model":"gemini-3.5-flash-medium"}}
{"event":"result","result":{"conversation_id":"conv-1","status":"SUCCESS","response":"still PONG"}}
`),
		logLine: `Propagating selected model override to backend: label="Gemini 3.6 Flash (Low)"` + "\n",
	}
	d := newTestDriver(Config{Runner: runner, BlobRoot: filepath.Join(root, "blobs")})
	d.EnableTelemetry(noopEmitter{})

	env, err := d.Resume(context.Background(), resumeEngagement(), "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Model.Observed == nil || *env.Model.Observed != "Gemini 3.6 Flash (Low)" {
		t.Fatalf("envelope discarded the post-hoc observed label: %+v", env.Model)
	}
	if _, ok := warningByCode(env.Warnings, warningCodeStreamInitModelMismatch); !ok {
		t.Fatalf("Warnings = %+v, want stream/log mismatch on Resume", env.Warnings)
	}
	if got := argValue(runner.gotArgs, "--output-format"); got != "stream-json" {
		t.Fatalf("--output-format = %q, want stream-json for Resume's init-frame wire path", got)
	}
}

func TestResume_ModelMismatch_IsObservedNotAssumed(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner: &fakeRunner{
			stdout:  []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"still PONG"}`),
			logLine: `Propagating selected model override to backend: label="Gemini 3.5 Flash (Medium)"` + "\n",
		},
		BlobRoot: filepath.Join(root, "blobs"),
	})

	env, err := d.Resume(context.Background(), resumeEngagement(), "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("a model mismatch is not itself a turn failure, got status %s", env.Status)
	}
	if env.Model.Verification != envelope.Mismatch {
		t.Fatalf("expected mismatch verification, got %s", env.Model.Verification)
	}
	if env.Model.Observed == nil || *env.Model.Observed != "Gemini 3.5 Flash (Medium)" {
		t.Fatalf("expected observed fallback label, got %+v", env.Model.Observed)
	}
}

func TestResume_MissingLogLine_RecordsUnverified(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"still PONG"}`)},
		BlobRoot: filepath.Join(root, "blobs"),
	})

	env, err := d.Resume(context.Background(), resumeEngagement(), "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Model.Verification != envelope.Unverified {
		t.Fatalf("expected unverified, got %s", env.Model.Verification)
	}
	if env.Model.Observed != nil {
		t.Fatalf("P5: unverified must never carry an observed value, got %v", *env.Model.Observed)
	}
}

func TestResume_LogFileCreationFailure_PreservesContinuation(t *testing.T) {
	d := newTestDriver(Config{
		CreateTemp: func(_, _ string) (*os.File, error) {
			return nil, fmt.Errorf("disk full")
		},
	})
	e := resumeEngagement()

	env, err := d.Resume(context.Background(), e, "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Status != envelope.StatusError || env.Error == nil || env.Error.Code != "capture_failed" {
		t.Fatalf("expected capture_failed error envelope, got status=%s error=%+v", env.Status, env.Error)
	}
	if env.Continuation.Kind != "conversation" || env.Continuation.ID == nil || *env.Continuation.ID != "conv-1" {
		t.Fatalf("expected preserved conversation continuation conv-1, got %+v", env.Continuation)
	}
	if env.Continuation.Scope != envelope.ScopeAnySession {
		t.Fatalf("expected scope any_session, got %q", env.Continuation.Scope)
	}
}

func TestResume_DefaultModel_WhenEngagementHasNone(t *testing.T) {
	root := t.TempDir()
	runner := &fakeRunner{
		stdout:  []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"still PONG"}`),
		logLine: `Propagating selected model override to backend: label="Gemini 3.5 Flash (Medium)"` + "\n",
	}
	d := newTestDriver(Config{Runner: runner, BlobRoot: filepath.Join(root, "blobs")})
	e := resumeEngagement()
	e.ModelRequested = ""

	env, err := d.Resume(context.Background(), e, "what did you say?")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if got := argValue(runner.gotArgs, "--model"); got != DefaultModel {
		t.Fatalf("--model = %q, want default %q", got, DefaultModel)
	}
	if env.Model.Requested != DefaultModel {
		t.Fatalf("model.requested = %q, want default %q", env.Model.Requested, DefaultModel)
	}
}

func TestFence_HireRequestShapeIsGrantable(t *testing.T) {
	hire := deriveGeminiCeiling(agyVersionMeasured, fenceVerdict{Verified: true}, true, shippedPlatform)
	req := fence.Request{
		fence.SlatFS:       "worktree",
		fence.SlatLedger:   "write",
		fence.SlatNet:      "deny",
		fence.SlatServices: "deny",
		fence.SlatSecrets:  "deny",
	}
	granted, err := fence.Grant(req, hire)
	if err != nil {
		t.Fatalf("hire.go's fence request must be grantable against the gemini hire ceiling at pin %s, got: %v", agyVersionMeasured, err)
	}
	if got := granted[fence.SlatNet]; got.Enforcement != fence.Enforced {
		t.Errorf("hire net grant: want Enforced, got %s/%s", got.Enforcement, got.HonorReason)
	}
	req[fence.SlatSecrets] = "inherit"
	_, err = fence.Grant(req, hire)
	var v fence.Violation
	if !errors.As(err, &v) || v.Slat != fence.SlatSecrets {
		t.Fatalf("an \"inherit\" secrets request must be refused as a Violation on the secrets slat (the pre-fix hire.go shape), got: %v", err)
	}
}

func TestFence_AskRequestShapeIsGrantable(t *testing.T) {
	ask := deriveGeminiCeiling(agyVersionMeasured, fenceVerdict{Verified: true}, false, shippedPlatform)
	req := fence.MinimalRequest()
	granted, err := fence.Grant(req, ask)
	if err != nil {
		t.Fatalf("fence.MinimalRequest() must be grantable against the gemini ask (readonly) ceiling at pin %s, got: %v", agyVersionMeasured, err)
	}
	if got := granted[fence.SlatFS]; got.Enforcement != fence.Enforced {
		t.Errorf("ask fs grant: want Enforced, got %s/%s", got.Enforcement, got.HonorReason)
	}
	if got := granted[fence.SlatNet]; got.Enforcement != fence.Enforced {
		t.Errorf("ask net grant: want Enforced, got %s/%s", got.Enforcement, got.HonorReason)
	}
}

func TestOmissionAgentShipped_KillSwitch(t *testing.T) {
	prev := omissionAgentShipped
	t.Cleanup(func() { omissionAgentShipped = prev })
	t.Run("switch off: no agent.md on disk, no --agent in the real argv", func(t *testing.T) {
		omissionAgentShipped = false
		runner := &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"PONG"}`)}
		addDir := t.TempDir()
		d := newTestDriver(Config{Runner: runner, BlobRoot: t.TempDir(), AddDir: addDir, RealHome: t.TempDir()})
		env, err := d.Invoke(context.Background(), testEngagement(), "ping")
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if env.Status != envelope.StatusSuccess {
			t.Fatalf("switch off: Invoke did not reach Runner.Run (envelope status = %q, want SUCCESS) — a vacuous pass would "+
				"otherwise look identical to a correct one here: gotArgs is nil either way", env.Status)
		}
		if !slices.Contains(runner.gotArgs, "--sandbox") {
			t.Fatalf("switch off: --sandbox is absent from the REAL argv — Runner.Run was not reached with the fence-relevant "+
				"flags this driver always sends: %v", runner.gotArgs)
		}
		if slices.Contains(runner.gotArgs, "--agent") {
			t.Fatalf("switch off: --agent is present in the REAL argv handed to Runner.Run: %v", runner.gotArgs)
		}
		agentsDir := filepath.Join(addDir, agentsRelDir)
		if entries, err := os.ReadDir(agentsDir); err == nil && len(entries) > 0 {
			t.Fatalf("switch off: %s exists and is non-empty on the REAL filesystem: %v", agentsDir, entries)
		} else if err != nil && !os.IsNotExist(err) {
			t.Fatalf("switch off: unexpected error statting %s: %v", agentsDir, err)
		}
	})

	t.Run("switch on: --agent in the real argv, agent.md cleaned up after (current behaviour)", func(t *testing.T) {
		omissionAgentShipped = true
		runner := &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"PONG"}`)}
		addDir := t.TempDir()
		d := newTestDriver(Config{Runner: runner, BlobRoot: t.TempDir(), AddDir: addDir, RealHome: t.TempDir()})
		if _, err := d.Invoke(context.Background(), testEngagement(), "ping"); err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		agentFlag := argValue(runner.gotArgs, "--agent")
		if agentFlag == "" {
			t.Fatalf("switch on: --agent is ABSENT from the REAL argv handed to Runner.Run: %v", runner.gotArgs)
		}
		agentPath := filepath.Join(addDir, agentsRelDir, agentFlag, "agent.md")
		if _, err := os.Stat(agentPath); !os.IsNotExist(err) {
			t.Fatalf("switch on: agent.md still in the workspace after Invoke at %s (err=%v)", agentPath, err)
		}
	})
}

func seedSession(root string) string {
	for engagement, conversation := range map[string]string{"eng_test": "conv-1", "final-resume": "conversation-final"} {
		dir := filepath.Join(root, engagement)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			panic(err)
		}
		if err := os.WriteFile(filepath.Join(dir, conversation+".db"), nil, 0o600); err != nil {
			panic(err)
		}
	}
	return root
}

func newTestDriver(cfg Config) *Driver {
	if cfg.SessionRoot == "" && cfg.BlobRoot != "" {
		cfg.SessionRoot = seedSession(filepath.Join(cfg.BlobRoot, "test-sessions"))
	}
	if cfg.NestProber == nil {
		cfg.NestProber = func() NestProbeResult { return NestProbeResult{} }
	}
	if cfg.VersionProbe == nil {
		cfg.VersionProbe = func() string { return "" }
	}
	if cfg.checkJob == nil {
		cfg.checkJob = func(context.Context, *Driver, *selfcheck.Store, selfcheck.Key, string) error { return nil }
	}
	if cfg.freezeAgy == nil {
		cfg.freezeAgy = func(bin agyBinary) (frozenAgy, error) {
			if runtime.GOOS == "linux" && !filepath.IsAbs(bin.Path) {
				bin.Path = "/stand-in/agy"
			}
			return frozenAgy{binary: bin}, nil
		}
	}
	return New(cfg)
}
