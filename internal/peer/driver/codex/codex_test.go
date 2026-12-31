package codex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func requireCodexSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}
}

type fakeRunner struct {
	called       bool
	gotName      string
	gotArgs      []string
	gotDir       string
	gotEnv       []string
	stdout       []byte
	stderr       []byte
	err          error
	mutatePinned func(string) error
	seatPath     string
	seatResolver func(string) string
	inspectRun   func(string, []string)

	simulatedPid   int
	gotPidCBCalled bool
}

func TestSpawnEnvScrubsWSLInteropAtTheDriverBoundary(t *testing.T) {
	previous, previousScrub := codexWSLInfo, scrubWSLInteropEnvFn
	codexWSLInfo = func() wsl.Info { return wsl.Info{Detected: true} }
	called := false
	scrubWSLInteropEnvFn = func(env []string) []string {
		called = true
		return scrubWSLInteropEnv(env)
	}
	t.Cleanup(func() { codexWSLInfo, scrubWSLInteropEnvFn = previous, previousScrub })
	if got := scrubWSLInteropEnv([]string{"PATH=/bin", "WSL_INTEROP=/run/WSL/socket", "WSL_DISTRO_NAME=Ubuntu", "WSLENV=FOO/u"}); !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Fatalf("Codex WSL scrub helper = %q, want only non-interop entries", got)
	}
	d := New(Config{CodexHome: t.TempDir()})
	got := d.spawnEnv([]string{"PATH=/bin", "WSL_INTEROP=/run/WSL/socket", "WSL_DISTRO_NAME=Ubuntu", "WSLENV=FOO/u"})
	if !called || slices.ContainsFunc(got, func(v string) bool { return strings.HasPrefix(v, "WSL_") }) {
		t.Fatalf("Codex spawn env missed its WSL scrub boundary: called=%t env=%q", called, got)
	}
}

func init() {
	if len(os.Args) > 2 && slices.Equal(os.Args[1:3], []string{"debug", "models"}) {
		os.Exit(1)
	}
	if slices.Equal(os.Args[1:], []string{"features", "list"}) {
		os.Exit(0)
	}
}

func (f *fakeRunner) SeatExecutable(command string) string {
	if f.seatResolver != nil {
		return f.seatResolver(command)
	}
	if f.seatPath != "" {
		return f.seatPath
	}
	// The fake wins over any saved seat setup on the host, so tests stay hermetic from
	// its PATH; fixture-setup tests opt in via seatPath or seatResolver.
	return os.Args[0]
}

func (f *fakeRunner) Run(_ context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, tap *provstream.Tap, pidCB func(int)) ([]byte, error) {
	f.called = true
	f.gotName = name
	f.gotArgs = args
	f.gotDir = dir
	f.gotEnv = env
	if f.inspectRun != nil {
		f.inspectRun(name, env)
	}
	if f.mutatePinned != nil {
		if err := f.mutatePinned(name); err != nil {
			return nil, err
		}
	}
	if stderrW != nil {
		_, _ = stderrW.Write(f.stderr)
	}
	if pidCB != nil {
		f.gotPidCBCalled = true
		pidCB(f.simulatedPid)
	}
	if f.stdout != nil {
		if tap != nil {
			return provstream.CopyAndTap(bytes.NewReader(f.stdout), tap)
		}
		return f.stdout, f.err
	}
	stream := `{"type":"thread.started","thread_id":"t1"}
{"type":"turn.started"}
{"type":"item.completed","item":{"type":"agent_message","text":"ok"}}
{"type":"turn.completed","usage":{}}
`
	if tap != nil {
		return provstream.CopyAndTap(strings.NewReader(stream), tap)
	}
	return []byte(stream), nil
}

func TestCodexFixtureResolverPrecedesHostPathScript(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hostBin := filepath.Join(root, "host-bin")
	if err := os.Mkdir(hostBin, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "host-codex-ran")
	hostScript := fakecli.Install(t, hostBin, "codex", fakecli.Config{Record: &fakecli.Record{Path: marker, Text: "ran"}})
	t.Setenv("PATH", hostBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	fixture := fakecli.Install(t, root, "fixture-codex", fakecli.Config{})
	fixtureRunner := &fakeRunner{seatResolver: func(string) string { return fixture }}
	if got := driver.ResolveSeatExecutable("codex", fixtureRunner); got != fixture {
		t.Fatalf("fixture resolution = %q, want %q before host PATH script %q", got, fixture, hostScript)
	}

	runner := &fakeRunner{}
	d := New(Config{
		Runner:       runner,
		BlobRoot:     filepath.Join(root, "blobs"),
		VersionProbe: func() string { return "codex-cli 0.175.0" },
		Getenv: func(key string) string {
			if key == "XDG_CONFIG_HOME" {
				return filepath.Join(root, "config")
			}
			return ""
		},
		Environ: func() []string { return []string{"PATH=" + hostBin, "HOME=" + root} },
	})
	if _, err := d.Fence(fence.MinimalRequest()); err != nil {
		t.Fatalf("Fence: %v", err)
	}
	if _, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "resolver-fixture", Turn: 1}, "offline"); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if runner.gotName == "" {
		t.Fatal("fixture resolver did not reach the provider runner")
	}
	if runner.gotName == hostScript {
		t.Fatalf("runner selected host PATH script %q instead of its fixture", hostScript)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("host PATH script executed despite fixture resolver: %v", err)
	}
}

func TestCodexPackageLayoutsStageNativeRuntimeWithoutNode(t *testing.T) {
	for _, layout := range []string{"npm-platform-package", "npm-root-vendor-fallback", "cask"} {
		t.Run(layout, func(t *testing.T) {
			fixture := writeCodexPackageLayout(t, layout)
			var stagedBwrap string
			var bwrapErr error
			bwrapPresentAtRun := false
			runner := &fakeRunner{seatPath: fixture.command, inspectRun: func(name string, _ []string) {
				stagedBwrap = filepath.Join(filepath.Dir(filepath.Dir(name)), "codex-resources", "bwrap")
				_, bwrapErr = os.Stat(stagedBwrap)
				bwrapPresentAtRun = bwrapErr == nil
			}}
			resolved, err := driver.ResolveCodexSeatExecutable("codex", runner)
			if err != nil {
				t.Fatalf("resolve fixture layout: %v", err)
			}
			if resolved.Path != fixture.native {
				t.Fatalf("resolved native = %q, want %q", resolved.Path, fixture.native)
			}
			if layout == "cask" {
				if resolved.ManagedPackageRoot != "" {
					t.Fatalf("cask resolution added npm package root %q", resolved.ManagedPackageRoot)
				}
			} else if resolved.ManagedPackageRoot != fixture.packageRoot {
				t.Fatalf("managed package root = %q, want %q", resolved.ManagedPackageRoot, fixture.packageRoot)
			}

			d := New(Config{
				Runner:       runner,
				BlobRoot:     filepath.Join(t.TempDir(), "blobs"),
				VersionProbe: func() string { return "codex-cli 0.175.0" },
				Getenv:       func(string) string { return "" },
				Environ: func() []string {
					return []string{
						"PATH=/fixture", "HOME=/fixture",
						"npm_config_user_agent=bun/9.9.9 npm/?",
						"CODEX_MANAGED_PACKAGE_ROOT=/forged/package-root",
						"CODEX_MANAGED_BY_NPM=forged-npm", "CODEX_MANAGED_BY_BUN=forged-bun",
						"CODEX_MANAGED_BY_PNPM=forged-pnpm", "CODEX_MANAGED_BY_VITE_PLUS=forged-vite-plus",
					}
				},
			})
			if _, err := d.Fence(fence.MinimalRequest()); err != nil {
				t.Fatalf("Fence: %v", err)
			}
			wantIdentity := driver.IdentityForExecutable(fixture.native, "", "", driver.TierProcess)
			if d.SeatIdentity().SHA256 == nil || wantIdentity.SHA256 == nil || *d.SeatIdentity().SHA256 != *wantIdentity.SHA256 {
				t.Fatalf("Fence identity = %+v, want native digest %+v", d.SeatIdentity(), wantIdentity)
			}
			if _, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "layout-" + layout, Turn: 1}, "offline"); err != nil {
				t.Fatalf("Invoke: %v", err)
			}
			if d.SeatIdentity().SHA256 == nil || *d.SeatIdentity().SHA256 != *wantIdentity.SHA256 {
				t.Fatalf("spawn identity = %+v, want native digest %+v", d.SeatIdentity(), wantIdentity)
			}
			stagedRoot := filepath.Dir(filepath.Dir(runner.gotName))
			if runner.gotName == fixture.native || !strings.HasPrefix(filepath.Base(stagedRoot), "peer-seat-frozen-") || !bwrapPresentAtRun {
				t.Fatalf("runner executable %q did not retain staged codex-resources/bwrap at %q: %v", runner.gotName, stagedBwrap, bwrapErr)
			}
			inherited := map[string]string{
				"npm_config_user_agent":      "bun/9.9.9 npm/?",
				"CODEX_MANAGED_PACKAGE_ROOT": "/forged/package-root",
				"CODEX_MANAGED_BY_NPM":       "forged-npm",
				"CODEX_MANAGED_BY_BUN":       "forged-bun",
				"CODEX_MANAGED_BY_PNPM":      "forged-pnpm",
				"CODEX_MANAGED_BY_VITE_PLUS": "forged-vite-plus",
			}
			for _, name := range []string{"CODEX_MANAGED_PACKAGE_ROOT", "CODEX_MANAGED_BY_NPM", "CODEX_MANAGED_BY_BUN", "CODEX_MANAGED_BY_PNPM", "CODEX_MANAGED_BY_VITE_PLUS", "npm_config_user_agent"} {
				got, present := envValue(runner.gotEnv, name)
				if layout == "cask" {
					if present {
						t.Fatalf("native cask spawn carried %s=%q", name, got)
					}
					continue
				}
				want, wantPresent := map[string]string{
					"CODEX_MANAGED_PACKAGE_ROOT": fixture.packageRoot,
					"CODEX_MANAGED_BY_BUN":       "1",
				}[name]
				if present != wantPresent || (present && got != want) {
					t.Fatalf("npm spawn %s = %q, present=%v; want %q, present=%v (env=%v)", name, got, present, want, wantPresent, runner.gotEnv)
				}
				if present && got == inherited[name] {
					t.Fatalf("npm spawn inherited %s=%q instead of supplying its own marker", name, got)
				}
			}
		})
	}
}

func TestCodexNPMResolutionNamesMissingPackageAndNative(t *testing.T) {
	root := t.TempDir()
	packageRoot := filepath.Join(root, "package")
	if err := os.MkdirAll(filepath.Join(packageRoot, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packageRoot, "package.json"), []byte(`{"name":"@openai/codex","bin":{"codex":"bin/codex.js"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(packageRoot, "bin", "codex.js")
	if err := os.WriteFile(wrapper, []byte("#!/no/such/node\nthrow new Error('wrapper executed')\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{seatPath: wrapper}
	assertReason := func(want driver.SeatBinaryReason) {
		t.Helper()
		_, err := driver.ResolveCodexSeatExecutable("codex", runner)
		var refusal *driver.SeatBinaryError
		if !errors.As(err, &refusal) || refusal.Reason != want {
			t.Fatalf("resolve error = %v, want named reason %q", err, want)
		}
	}
	assertReason(driver.SeatBinaryCodexPackageMissing)

	platformPackage, _ := codexFixturePlatform(t)
	platformRoot := filepath.Join(packageRoot, "node_modules", filepath.FromSlash(platformPackage))
	if err := os.MkdirAll(platformRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(platformRoot, "package.json"), []byte(`{"name":"fixture-platform"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	assertReason(driver.SeatBinaryCodexNativeMissing)
}

type codexPackageLayoutFixture struct {
	command     string
	native      string
	packageRoot string
}

func writeCodexPackageLayout(t *testing.T, kind string) codexPackageLayoutFixture {
	t.Helper()
	root := t.TempDir()
	packageRoot := filepath.Join(root, "package")
	platformPackage, triple := codexFixturePlatform(t)
	var layoutRoot, command string
	switch kind {
	case "npm-platform-package":
		if err := os.MkdirAll(filepath.Join(packageRoot, "bin"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(packageRoot, "package.json"), []byte(`{"name":"@openai/codex","bin":{"codex":"bin/codex.js"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		command = filepath.Join(packageRoot, "bin", "codex.js")
		layoutRoot = filepath.Join(packageRoot, "node_modules", filepath.FromSlash(platformPackage), "vendor", triple)
		if err := os.MkdirAll(filepath.Dir(layoutRoot), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(packageRoot, "node_modules", filepath.FromSlash(platformPackage), "package.json"), []byte(`{"name":"fixture-platform"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	case "npm-root-vendor-fallback":
		if err := os.MkdirAll(filepath.Join(packageRoot, "bin"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(packageRoot, "package.json"), []byte(`{"name":"@openai/codex","bin":{"codex":"bin/codex.js"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		command = filepath.Join(packageRoot, "bin", "codex.js")
		layoutRoot = filepath.Join(packageRoot, "vendor", triple)
	case "cask":
		packageRoot = ""
		layoutRoot = filepath.Join(root, "Caskroom", "codex", "fixture")
		command = filepath.Join(layoutRoot, "bin", codexFixtureNativeName())
	default:
		t.Fatalf("unknown Codex layout fixture %q", kind)
	}
	if kind != "cask" {
		// This deliberately cannot execute: resolution reads package metadata
		// and selects the native layout without asking node to load the wrapper.
		if err := os.WriteFile(command, []byte("#!/no/such/node\nthrow new Error('wrapper executed')\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"bin", "codex-resources", "codex-path"} {
		if err := os.MkdirAll(filepath.Join(layoutRoot, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	native := filepath.Join(layoutRoot, "bin", codexFixtureNativeName())
	for path, body := range map[string][]byte{
		native: []byte("\x7fELFoffline codex native fixture"),
		filepath.Join(layoutRoot, "codex-resources", "bwrap"):              []byte("offline bundled bwrap"),
		filepath.Join(layoutRoot, "codex-path", "rg"+filepath.Ext(native)): []byte("offline bundled rg"),
		filepath.Join(layoutRoot, "codex-package.json"):                    []byte(`{"name":"codex-fixture"}`),
	} {
		if err := os.WriteFile(path, body, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	launcher := filepath.Join(root, "bin", "codex")
	if err := os.MkdirAll(filepath.Dir(launcher), 0o700); err != nil {
		t.Fatal(err)
	}
	requireCodexSymlink(t, command, launcher)
	if packageRoot != "" {
		packageRoot = fixtureRealPath(t, packageRoot)
	}
	return codexPackageLayoutFixture{command: launcher, native: fixtureRealPath(t, native), packageRoot: packageRoot}
}

func codexFixturePlatform(t *testing.T) (string, string) {
	t.Helper()
	platforms := map[string]struct{ packageName, triple string }{
		"linux/amd64":   {"@openai/codex-linux-x64", "x86_64-unknown-linux-musl"},
		"linux/arm64":   {"@openai/codex-linux-arm64", "aarch64-unknown-linux-musl"},
		"darwin/amd64":  {"@openai/codex-darwin-x64", "x86_64-apple-darwin"},
		"darwin/arm64":  {"@openai/codex-darwin-arm64", "aarch64-apple-darwin"},
		"windows/amd64": {"@openai/codex-win32-x64", "x86_64-pc-windows-msvc"},
		"windows/arm64": {"@openai/codex-win32-arm64", "aarch64-pc-windows-msvc"},
	}
	if platform, ok := platforms[runtime.GOOS+"/"+runtime.GOARCH]; ok {
		return platform.packageName, platform.triple
	}
	t.Skipf("fixture has no Codex npm mapping for %s/%s", runtime.GOOS, runtime.GOARCH)
	return "", ""
}

func fixtureRealPath(t *testing.T, path string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolve fixture %s: %v", path, err)
	}
	return real
}

func codexFixtureNativeName() string {
	if runtime.GOOS == "windows" {
		return "codex.exe"
	}
	return "codex"
}

func envValue(env []string, want string) (string, bool) {
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if ok && name == want {
			return value, true
		}
	}
	return "", false
}

func TestInvokeRunsPinnedNativeSeatAfterSecretFinalizer(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	runner := &fakeRunner{}
	d := New(Config{Runner: runner, BlobRoot: t.TempDir(), Environ: func() []string { return []string{"PATH=/usr/bin", "HOME=/fixture"} }})
	if _, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "pinned", Seat: "codex", Turn: 1}, "offline"); err != nil {
		t.Fatal(err)
	}
	if runner.gotName == "codex" || filepath.Base(filepath.Dir(runner.gotName)) == "" || !strings.HasPrefix(filepath.Base(filepath.Dir(runner.gotName)), "peer-seat-frozen-") {
		t.Fatalf("runner received %q, want the shared verified native copy", runner.gotName)
	}
}

func TestInvokeFailureArchivesRedactedVendorLog(t *testing.T) {
	const token = "github_pat_0123456789abcdefghijklmnopqrstuvwxyz"
	d := New(Config{Runner: &fakeRunner{
		stdout: []byte{},
		stderr: []byte(`{"access_token":"` + token + `"}`),
		err:    errors.New("exit status 1"),
	}, BlobRoot: t.TempDir()})
	env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "codex-log", Seat: "codex", Turn: 1}, "review this")
	if err != nil {
		t.Fatalf("Invoke returned Go error: %v", err)
	}
	if env.VendorLog == nil {
		t.Fatalf("failed Codex turn omitted vendor log: %+v", env)
	}
	stored, err := os.ReadFile(env.VendorLog.BlobPath)
	if err != nil {
		t.Fatalf("read vendor log: %v", err)
	}
	if strings.Contains(string(stored), token) || !strings.Contains(string(stored), "[REDACTED]") {
		t.Fatalf("vendor log redaction = %q", stored)
	}
}

func TestInvokeRecordsSpawnIdentityInsteadOfFenceIdentity(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "codex-fence")
	second := filepath.Join(root, "codex-spawn")
	for path, data := range map[string][]byte{
		first:  []byte("\x7fELFcodex fence binary"),
		second: []byte("\x7fELFcodex spawn binary"),
	} {
		if err := os.WriteFile(path, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	configRoot := filepath.Join(root, "config")
	writeCodexSeatPath(t, configRoot, first)
	runner := &fakeRunner{seatResolver: func(command string) string { return command }}
	d := New(Config{
		Runner: runner, BlobRoot: filepath.Join(root, "blobs"), VersionProbe: func() string { return "0.175.0" },
		Getenv: func(key string) string {
			if key == "XDG_CONFIG_HOME" {
				return configRoot
			}
			return ""
		},
		Environ: func() []string {
			return []string{"PATH=/usr/bin", "HOME=" + root, "CODEX_API_KEY=only-in-config-environ"}
		},
	})
	if _, err := d.Fence(fence.MinimalRequest()); err != nil {
		t.Fatalf("Fence: %v", err)
	}
	fenceIdentity := d.SeatIdentity()
	if fenceIdentity.SHA256 == nil {
		t.Fatalf("Fence did not record its selected executable: %+v", fenceIdentity)
	}
	writeCodexSeatPath(t, configRoot, second)
	if _, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "spawn-identity", Seat: "codex", Turn: 1}, "review this"); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	spawnIdentity := d.SeatIdentity()
	if spawnIdentity.SHA256 == nil || *spawnIdentity.SHA256 == *fenceIdentity.SHA256 {
		t.Fatalf("spawn identity = %+v, want a digest for the post-fence selected binary rather than %+v", spawnIdentity, fenceIdentity)
	}
	if spawnIdentity.Version != nil {
		t.Fatalf("spawn identity paired the fence binary's version with a changed spawn executable: %+v", spawnIdentity)
	}
	if got := spawnIdentity.AuthSource; got != "codex_home_login" {
		t.Fatalf("Codex auth source = %q, want codex_home_login after the seat drops the caller API key", got)
	}
	if containsEnv(runnerEnv(d), "CODEX_API_KEY=only-in-config-environ") {
		t.Fatalf("Invoke forwarded the caller API key")
	}
	writeCodexSeatPath(t, configRoot, first)
	if _, err := d.Fence(fence.MinimalRequest()); err != nil {
		t.Fatalf("resume Fence: %v", err)
	}
	resumeFenceIdentity := d.SeatIdentity()
	writeCodexSeatPath(t, configRoot, second)
	threadID := "thread-spawn-identity"
	if _, err := d.Resume(context.Background(), &driver.Engagement{
		EngagementID: "resume-spawn-identity", Seat: "codex", Turn: 2,
		Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &threadID},
	}, "continue"); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	resumeIdentity := d.SeatIdentity()
	if resumeIdentity.SHA256 == nil || *resumeIdentity.SHA256 == *resumeFenceIdentity.SHA256 {
		t.Fatalf("resume identity = %+v, want a digest for the post-fence selected binary rather than %+v", resumeIdentity, resumeFenceIdentity)
	}
	if resumeIdentity.Version != nil || resumeIdentity.AuthSource != "codex_home_login" {
		t.Fatalf("resume identity = %+v, want nil version and codex_home_login after the seat drops the caller API key", resumeIdentity)
	}
}

func TestInvokeAndResumeRefuseSamePathChangedFenceBinaryBeforeRunner(t *testing.T) {
	root := t.TempDir()
	seat := filepath.Join(root, "codex-seat")
	original := []byte("\x7fELFcodex fence binary")
	changed := []byte("\x7fELFcodex changed binary")
	if err := os.WriteFile(seat, original, 0o755); err != nil {
		t.Fatal(err)
	}
	configRoot := filepath.Join(root, "config")
	writeCodexSeatPath(t, configRoot, seat)
	runner := &fakeRunner{seatResolver: func(command string) string { return command }}
	d := New(Config{
		Runner: runner, BlobRoot: filepath.Join(root, "blobs"), VersionProbe: func() string { return "0.175.0" },
		Getenv: func(key string) string {
			if key == "XDG_CONFIG_HOME" {
				return configRoot
			}
			return ""
		},
		Environ: func() []string { return []string{"PATH=/usr/bin", "HOME=" + root} },
	})

	assertRefused := func(t *testing.T, call func() (*envelope.Envelope, error)) {
		t.Helper()
		env, err := call()
		if err != nil {
			t.Fatalf("Invoke returned Go error: %v", err)
		}
		if env.Error == nil || env.Error.Code != "seat_unavailable" || !strings.Contains(env.Error.Message, "changed since Fence") {
			t.Fatalf("changed same-path binary envelope = %#v", env)
		}
		if runner.called {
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
		return d.Invoke(context.Background(), &driver.Engagement{EngagementID: "changed-invoke", Seat: "codex", Turn: 1}, "offline")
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
	threadID := "thread-changed-binary"
	assertRefused(t, func() (*envelope.Envelope, error) {
		return d.Resume(context.Background(), &driver.Engagement{
			EngagementID: "changed-resume", Seat: "codex", Turn: 2,
			Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &threadID},
		}, "offline")
	})
}

func TestInvokeAndResumeRefuseWhenFenceCouldNotResolveCodexLayout(t *testing.T) {
	root := t.TempDir()
	seat := filepath.Join(root, "bin", codexFixtureNativeName())
	if err := os.MkdirAll(filepath.Dir(seat), 0o700); err != nil {
		t.Fatal(err)
	}
	native := []byte("\x7fELFcodex native fixture")
	if err := os.WriteFile(seat, native, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "codex-resources"), 0o700); err != nil {
		t.Fatal(err)
	}
	configRoot := filepath.Join(root, "config")
	writeCodexSeatPath(t, configRoot, seat)
	runner := &fakeRunner{seatResolver: func(command string) string { return command }}
	d := New(Config{
		Runner: runner, BlobRoot: filepath.Join(root, "blobs"), VersionProbe: func() string { return "0.175.0" },
		Getenv: func(key string) string {
			if key == "XDG_CONFIG_HOME" {
				return configRoot
			}
			return ""
		},
		Environ: func() []string { return []string{"PATH=/usr/bin", "HOME=" + root} },
	})
	if _, err := d.Fence(fence.MinimalRequest()); err != nil {
		t.Fatalf("Fence: %v", err)
	}
	sum := sha256.Sum256(native)
	d.lastSeatPath = seat
	d.lastFenceSeatSHA = hex.EncodeToString(sum[:])
	completeCodexNativeLayout(t, root)

	assertRefused := func(t *testing.T, call func() (*envelope.Envelope, error)) {
		t.Helper()
		env, err := call()
		if err != nil {
			t.Fatalf("provider call returned Go error: %v", err)
		}
		if env.Error == nil || env.Error.Code != "seat_unavailable" || !strings.Contains(env.Error.Message, "Fence-time executable identity is unavailable") {
			t.Fatalf("incomplete Fence envelope = %#v", env)
		}
		if runner.called {
			t.Fatal("provider runner started after Fence recorded no executable identity")
		}
	}
	assertRefused(t, func() (*envelope.Envelope, error) {
		return d.Invoke(context.Background(), &driver.Engagement{EngagementID: "unresolved-fence-invoke", Seat: "codex", Turn: 1}, "offline")
	})
	runner.called = false
	threadID := "unresolved-fence-resume"
	assertRefused(t, func() (*envelope.Envelope, error) {
		return d.Resume(context.Background(), &driver.Engagement{
			EngagementID: "unresolved-fence-resume", Seat: "codex", Turn: 2,
			Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &threadID},
		}, "offline")
	})
}

func completeCodexNativeLayout(t *testing.T, root string) {
	t.Helper()
	for path, body := range map[string]string{
		filepath.Join(root, "codex-resources", "bwrap"):                                "bwrap fixture",
		filepath.Join(root, "codex-path", "rg"+filepath.Ext(codexFixtureNativeName())): "rg fixture",
		filepath.Join(root, "codex-package.json"):                                      `{"name":"codex fixture"}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInvokeAndResumeDowngradeFenceAfterPinnedCopyChanges(t *testing.T) {
	root := t.TempDir()
	seat := filepath.Join(root, "codex-seat")
	if err := os.WriteFile(seat, []byte("\x7fELFcodex fence binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	configRoot := filepath.Join(root, "config")
	writeCodexSeatPath(t, configRoot, seat)
	runner := &fakeRunner{mutatePinned: replacePinnedSeatCopy, seatResolver: func(command string) string { return command }}
	d := New(Config{
		Runner: runner, BlobRoot: filepath.Join(root, "blobs"), VersionProbe: func() string { return "0.175.0" },
		Getenv: func(key string) string {
			if key == "XDG_CONFIG_HOME" {
				return configRoot
			}
			return ""
		},
		Environ: func() []string { return []string{"PATH=/usr/bin", "HOME=" + root} },
	})
	grant, err := d.Fence(fence.MinimalRequest())
	if err != nil {
		t.Fatalf("Fence: %v", err)
	}

	env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "post-run-invoke", Seat: "codex", Turn: 1, Fence: grant}, "offline")
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	assertBinaryIdentityDowngrade(t, env)

	threadID := "thread-post-run"
	env, err = d.Resume(context.Background(), &driver.Engagement{
		EngagementID: "post-run-resume", Seat: "codex", Turn: 2, Fence: grant,
		Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &threadID},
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

func TestInvokeDropsEachConfiguredAPIKeyAndRetainsHomeLogin(t *testing.T) {
	for _, credential := range []string{"OPENAI_API_KEY=only-in-config-environ", "CODEX_API_KEY=only-in-config-environ"} {
		t.Run(strings.SplitN(credential, "=", 2)[0], func(t *testing.T) {
			fr := &fakeRunner{}
			d := New(Config{Runner: fr, BlobRoot: t.TempDir(), Environ: func() []string { return []string{"PATH=/usr/bin", credential} }})
			if _, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "auth-source", Seat: "codex", Turn: 1}, "review this"); err != nil {
				t.Fatalf("Invoke: %v", err)
			}
			if got := d.SeatIdentity().AuthSource; got != "codex_home_login" {
				t.Fatalf("auth source = %q, want codex_home_login after the seat drops %q", got, credential)
			}
			if containsEnv(fr.gotEnv, credential) {
				t.Fatalf("runner environment forwarded %q: %v", credential, fr.gotEnv)
			}
		})
	}
}

func runnerEnv(d *Driver) []string {
	return d.cfg.Runner.(*fakeRunner).gotEnv
}

func containsEnv(env []string, want string) bool {
	for _, entry := range env {
		if entry == want {
			return true
		}
	}
	return false
}

func writeCodexSeatPath(t *testing.T, configRoot, path string) {
	t.Helper()
	dir := filepath.Join(configRoot, "peerrobots")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]string{"codex": path})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "seat-paths.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func indexOf(args []string, needle string) int {
	for i, a := range args {
		if a == needle {
			return i
		}
	}
	return -1
}

func TestPreflightSignIn_UsesTheSameScopedCodexHomeAsALeg(t *testing.T) {
	runner := &fakeRunner{stdout: []byte{}, stderr: []byte("Logged in using ChatGPT\n")}
	d := New(Config{
		Runner:    runner,
		BlobRoot:  t.TempDir(),
		CodexHome: "/scoped/codex-home",
		Environ: func() []string {
			return []string{"PATH=/bin", "HOME=/ambient", "CODEX_HOME=/wrong-home", "OPENAI_API_KEY=must-not-reach-status"}
		},
	})
	if err := d.PreflightSignIn(context.Background(), &driver.Engagement{EngagementID: "eng-preflight"}); err != nil {
		t.Fatalf("PreflightSignIn: %v", err)
	}
	if got := strings.Join(runner.gotArgs, " "); got != "login status" {
		t.Fatalf("status argv = %q, want login status", got)
	}
	joined := strings.Join(runner.gotEnv, "\n")
	if !strings.Contains(joined, "CODEX_HOME=/scoped/codex-home") || strings.Contains(joined, "CODEX_HOME=/wrong-home") || strings.Contains(joined, "OPENAI_API_KEY=") {
		t.Fatalf("status env is not the leg's scoped allowlist: %v", runner.gotEnv)
	}
}

func TestInvoke_DefaultScopedHomeUsesInjectedEnvironment(t *testing.T) {
	home := t.TempDir()
	runner := &fakeRunner{}
	d := New(Config{
		Runner: runner,
		Getenv: func(string) string { return "" },
		Environ: func() []string {
			return []string{"PATH=/bin", "HOME=" + home, "CODEX_HOME=/ambient-override-must-not-win"}
		},
	})
	if _, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "eng-injected-home", Turn: 1}, "fixture"); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	want := "CODEX_HOME=" + filepath.Join(home, ".codex")
	if !slices.Contains(runner.gotEnv, want) || slices.Contains(runner.gotEnv, "CODEX_HOME=/ambient-override-must-not-win") {
		t.Fatalf("Invoke env = %v, want %q from injected HOME", runner.gotEnv, want)
	}
}

func TestInvoke_ForcesNetworkAccessFalse_WorkspaceWrite(t *testing.T) {
	fr := &fakeRunner{}
	d := New(Config{Runner: fr, WorkspaceWrite: true, BlobRoot: t.TempDir()})
	dir := t.TempDir()
	e := &driver.Engagement{EngagementID: "e1", Turn: 1, Workdir: &dir}

	env, err := d.Invoke(context.Background(), e, "do a thing")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != "success" {
		t.Fatalf("expected success envelope, got status %q (error: %v)", env.Status, env.Error)
	}

	flagIdx := -1
	for i, a := range fr.gotArgs {
		if a == "-c" && i+1 < len(fr.gotArgs) && strings.Contains(fr.gotArgs[i+1], netOffText()) {
			flagIdx = i
			break
		}
	}
	if flagIdx == -1 {
		t.Fatalf("expected args to contain \"-c %s\", got %v", netOffText(), fr.gotArgs)
	}
	if fr.gotArgs[len(fr.gotArgs)-1] != "do a thing" {
		t.Fatalf("expected the brief to be the trailing positional, got %v", fr.gotArgs)
	}
	if flagIdx > len(fr.gotArgs)-3 {
		t.Fatalf("-c %s flag pair must precede the trailing brief positional, got args %v", netOffText(), fr.gotArgs)
	}
	requireSandbox(t, fr.gotArgs, "workspace-write")
}

func TestInvoke_PassesAllowlistedEnvToRunner(t *testing.T) {
	const canary = "PEER_samp0084_INVOKE_CANARY"
	t.Setenv(canary, "leak-should-not-survive")

	fr := &fakeRunner{}
	d := New(Config{Runner: fr, BlobRoot: t.TempDir()})
	e := &driver.Engagement{EngagementID: "e1", Turn: 1}

	if _, err := d.Invoke(context.Background(), e, "ask a thing"); err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}

	if fr.gotEnv == nil {
		t.Fatalf("fakeRunner.gotEnv is nil — Invoke did not pass an env slice to Runner.Run at all")
	}
	if v := verifyEnvAllowlist(fr.gotEnv); !v.OK {
		t.Fatalf("the env slice Invoke actually handed Runner.Run failed verifyEnvAllowlist: %s (env: %v)", v.Reason, fr.gotEnv)
	}
	for _, kv := range fr.gotEnv {
		if strings.HasPrefix(kv, canary+"=") {
			t.Fatalf("the env slice Invoke handed Runner.Run carried the injected canary %q — the allowlist filter is not wired into Invoke's real call, got %v", canary, fr.gotEnv)
		}
	}
}

func TestInvoke_BrowserNoopRehearsalAndSpawn(t *testing.T) {
	for _, tc := range []struct {
		platform string
		browser  string
		present  bool
	}{
		{platform: "linux", browser: signin.BrowserNoop, present: true},
		{platform: "darwin"},
	} {
		t.Run(tc.platform, func(t *testing.T) {
			runner := &fakeRunner{}
			d := New(Config{
				Runner:    runner,
				BlobRoot:  t.TempDir(),
				CodexHome: t.TempDir(),
				Environ: func() []string {
					return []string{"PATH=/usr/bin", "HOME=/home/user", "BROWSER=firefox"}
				},
			})
			d.platform = tc.platform
			if verdict := d.envRehearsal(); !verdict.OK {
				t.Fatalf("Fence rehearsal rejected spawn environment: %s", verdict.Reason)
			}
			if _, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "browser", Turn: 1}, "check browser env"); err != nil {
				t.Fatal(err)
			}
			values := map[string]string{}
			for _, kv := range runner.gotEnv {
				name, value, _ := strings.Cut(kv, "=")
				values[name] = value
			}
			got, found := values["BROWSER"]
			if found != tc.present || got != tc.browser {
				t.Fatalf("Runner.Run BROWSER = %q, present=%v; want %q, present=%v", got, found, tc.browser, tc.present)
			}
			if v := verifyEnvAllowlistForPlatform(append(runner.gotEnv, "BROWSER=firefox"), tc.platform); v.OK {
				t.Fatal("allowlist accepted an unsanitized BROWSER")
			}
		})
	}
}

func TestFinishInvocation_LoginURLPreservesCapturedJSONPayload(t *testing.T) {
	d := New(Config{BlobRoot: t.TempDir()})
	e := &driver.Engagement{EngagementID: "signed-out", Turn: 1}
	stdout := []byte(`{"type":"thread.started","thread_id":"thread-1"}
{"type":"turn.started"}
{"type":"item.completed","item":{"type":"agent_message","text":"partial answer"}}
`)
	now := time.Now().UTC()
	env, err := d.finishInvocation(e, DefaultModel, now, now, stdout, &signin.LoginURLError{}, &bytes.Buffer{}, nil)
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

func TestInvoke_ForcesNetworkAccessFalse_ReadOnly(t *testing.T) {
	fr := &fakeRunner{}
	d := New(Config{Runner: fr, WorkspaceWrite: false, BlobRoot: t.TempDir()})
	e := &driver.Engagement{EngagementID: "e1", Turn: 1}

	if _, err := d.Invoke(context.Background(), e, "ask a thing"); err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}

	found := false
	for i, a := range fr.gotArgs {
		if a == "-c" && i+1 < len(fr.gotArgs) && strings.Contains(fr.gotArgs[i+1], netOffText()) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected args to contain \"-c %s\" unconditionally, got %v", netOffText(), fr.gotArgs)
	}
	requireSandbox(t, fr.gotArgs, "read-only")
}

func TestFence_NetSlat_DetailNamesRealMechanismPerPath(t *testing.T) {
	roDriver := newOfflineFenceDriver(Config{WorkspaceWrite: false})
	roProfile, err := roDriver.Fence(fence.MinimalRequest())
	if err != nil {
		t.Fatalf("read-only Fence refused: %v", err)
	}
	roNet := roProfile[fence.SlatNet]
	if roNet.Detail == nil || !strings.Contains(*roNet.Detail, "read-only") {
		t.Fatalf("expected read-only net detail to name --sandbox read-only, got %v", roNet.Detail)
	}
	if strings.Contains(*roNet.Detail, sandboxText(runtime.GOOS, true)) {
		t.Fatalf("read-only net detail must not name workspace-write: %v", roNet.Detail)
	}

	wwDriver := newOfflineFenceDriver(Config{WorkspaceWrite: true})
	wwReq := writeRequest()
	wwProfile, err := wwDriver.Fence(wwReq)
	if err != nil {
		t.Fatalf("workspace-write Fence refused: %v", err)
	}
	wwNet := wwProfile[fence.SlatNet]
	if wwNet.Detail == nil || !strings.Contains(*wwNet.Detail, netOffText()) {
		t.Fatalf("expected workspace-write net detail to name the actual flag %q, got %v", netOffText(), wwNet.Detail)
	}
	if !strings.Contains(*wwNet.Detail, sandboxText(runtime.GOOS, true)) {
		t.Fatalf("expected workspace-write net detail to name --sandbox workspace-write, got %v", wwNet.Detail)
	}
	if !strings.Contains(*wwNet.Detail, webSearchOmitFlag) {
		t.Fatalf("expected workspace-write net detail to name the omission flag %q, got %v", webSearchOmitFlag, wwNet.Detail)
	}
	if !strings.Contains(*wwNet.Detail, "model call itself is egress") {
		t.Fatalf("expected net detail to disclose that the model call itself is egress, got %v", wwNet.Detail)
	}
}

func TestFence_ServicesSlat_UpgradedToEnforced(t *testing.T) {
	if runtime.GOOS != measuredPlatform && runtime.GOOS != "linux" {
		t.Skip("host is not a platform this slat is measured on")
	}
	for _, ww := range []bool{false, true} {
		d := newOfflineFenceDriver(Config{WorkspaceWrite: ww})
		req := writeRequest()
		if !ww {
			req[fence.SlatFS] = "readonly"
			req[fence.SlatLedger] = "none"
		}
		profile, err := d.Fence(req)
		if err != nil {
			t.Fatalf("Fence refused (WorkspaceWrite=%v): %v", ww, err)
		}
		services := profile[fence.SlatServices]
		if services.Enforcement != fence.Enforced {
			t.Fatalf("WorkspaceWrite=%v: expected services enforcement %q, got %q", ww, fence.Enforced, services.Enforcement)
		}
		if services.Detail == nil || !strings.Contains(*services.Detail, "AF_UNIX") || !strings.Contains(*services.Detail, "measured default-deny") {
			t.Fatalf("WorkspaceWrite=%v: expected services detail to name the measured AF_UNIX result, got %v", ww, services.Detail)
		}
		if services.Detail != nil && strings.Contains(*services.Detail, "AF_UNIX unmeasured") {
			t.Fatalf("WorkspaceWrite=%v: services detail still carries the stale 'AF_UNIX unmeasured' disclaimer, which is now false, got %v", ww, *services.Detail)
		}
	}
}

func TestPreflightSignIn_MissingCLIIsNotASignInProblem(t *testing.T) {
	d := New(Config{BlobRoot: t.TempDir(), CodexHome: t.TempDir(), Getenv: func(key string) string {
		if key == "PEER_CODEX_BIN" {
			return filepath.Join(t.TempDir(), "gone", "codex")
		}
		return ""
	}, Environ: func() []string { return []string{"PATH=" + t.TempDir()} }})
	t.Setenv("PATH", t.TempDir())
	if err := d.PreflightSignIn(context.Background(), &driver.Engagement{EngagementID: "eng-missing"}); driver.SignInCode(err) != driver.SignInSeatMissing {
		t.Fatalf("missing CLI = %v, want it named as not installed", err)
	}
}
