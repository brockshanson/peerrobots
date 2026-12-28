package driver

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

func requireDriverSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}
}

func TestPinNativeSeatExecutableRefusesShimsAndRunsTheVerifiedCopy(t *testing.T) {
	dir := t.TempDir()
	native := filepath.Join(dir, "native-seat")
	data := []byte("\x7fELFnative seat fixture")
	if err := os.WriteFile(native, data, 0o755); err != nil {
		t.Fatal(err)
	}
	pinned, err := PinNativeSeatExecutable("fixture", native, nil)
	if err != nil {
		t.Fatalf("pin native seat: %v", err)
	}
	t.Cleanup(func() {
		if err := pinned.Close(); err != nil {
			t.Errorf("close pinned seat: %v", err)
		}
	})
	if pinned.Path() == native || pinned.Source() != resolvedFixturePath(t, native) || len(pinned.SHA256()) != 64 {
		t.Fatalf("pinned seat = path:%q source:%q sha:%q", pinned.Path(), pinned.Source(), pinned.SHA256())
	}
	if err := pinned.Verify(); err != nil {
		t.Fatalf("verify pinned native seat: %v", err)
	}

	for name, body := range map[string][]byte{
		"shell-wrapper": []byte("#!/bin/sh\nexec native-seat \"$@\"\n"),
		"seat.cmd":      []byte("@echo off\r\n"),
		"seat.ps1":      []byte("$basedir = Split-Path $MyInvocation.MyCommand.Definition -Parent\r\n"),
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, body, 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := PinNativeSeatExecutable("fixture", path, nil)
		var refusal *SeatBinaryError
		if !errors.As(err, &refusal) || refusal.Reason != SeatBinaryShim {
			t.Fatalf("pin %s error = %v, want typed shim refusal", name, err)
		}
	}
	_, err = PinNativeSeatExecutable("fixture", filepath.Join(dir, "missing-seat"), nil)
	var missing *SeatBinaryError
	if !errors.As(err, &missing) || missing.Reason != SeatBinaryUnresolved {
		t.Fatalf("pin missing seat error = %v, want typed unresolved refusal", err)
	}
}

func TestAnUpdateDuringAJobDoesNotChangeWhatRuns(t *testing.T) {
	native := filepath.Join(t.TempDir(), "native-seat")
	old, updated := []byte("\x7fELFold version"), []byte("\x7fELFnew version")
	for name, update := range map[string]func() error{
		"rewritten in place": func() error { return os.WriteFile(native, updated, 0o755) },
		"replaced": func() error {
			next := native + ".new"
			return errors.Join(os.WriteFile(next, updated, 0o755), os.Rename(next, native))
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(native, old, 0o755); err != nil {
				t.Fatal(err)
			}
			pinned, err := PinNativeSeatExecutable("fixture", native, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = pinned.Close() })
			if err := errors.Join(update(), pinned.Verify()); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(pinned.Path()); err != nil || string(got) != string(old) {
				t.Errorf("the job would run %q, %v", got, err)
			}
		})
	}
}

func TestRefuseWindowsSideSeatBinaryOnlyOnWSL(t *testing.T) {
	for _, tc := range []struct {
		name    string
		path    string
		wsl     bool
		refused bool
	}{
		{"Linux path on WSL", "/usr/local/bin/codex", true, false},
		{"Windows mount on ordinary Linux", "/mnt/c/Users/user/bin/codex", false, false},
		{"Windows mount on WSL", "/mnt/c/Users/user/bin/codex", true, true},
		{"exe on ordinary Linux", "/opt/seats/codex.exe", false, false},
		{"exe on WSL", "/opt/seats/codex.EXE", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := RefuseWindowsSideSeatBinary("fixture", tc.path, wsl.Info{Detected: tc.wsl})
			var refusal *SeatBinaryError
			if errors.As(err, &refusal) != tc.refused {
				t.Fatalf("RefuseWindowsSideSeatBinary(%q, WSL=%t) = %v, refused=%t", tc.path, tc.wsl, err, tc.refused)
			}
			if tc.refused && (refusal.Reason != SeatBinaryWindowsSide || !strings.Contains(refusal.Error(), "install the Linux build inside the distro")) {
				t.Fatalf("refusal = %+v, want windows-side reason and Linux-build fix", refusal)
			}
		})
	}
}

func TestResolvedSeatBinaryRefusesWindowsTargetAfterSymlinksOnWSL(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "seat-target.exe")
	if err := os.WriteFile(target, []byte("MZ Windows fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "seat")
	requireDriverSymlink(t, target, link)
	resolvedTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	wslInfo := wsl.Info{Detected: true}
	for name, resolve := range map[string]func() error{
		"shared resolver": func() error {
			_, err := resolveSeatBinary("fixture", link, nil, wslInfo)
			return err
		},
		"codex resolver": func() error {
			_, err := resolveCodexSeatExecutable(link, nil, wslInfo)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := resolve()
			var refusal *SeatBinaryError
			if !errors.As(err, &refusal) || refusal.Reason != SeatBinaryWindowsSide || refusal.Path != resolvedTarget {
				t.Fatalf("resolved Windows symlink error = %#v, want target %q rejected as %q", err, resolvedTarget, SeatBinaryWindowsSide)
			}
		})
	}
}

func TestResolveCodexNPMNativeRefusesWindowsBinaryAfterLauncher(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	packageRoot := filepath.Join(root, "package")
	_, triple, err := codexNPMPlatform(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skip(err)
	}
	launcher := filepath.Join(packageRoot, "bin", "codex.js")
	layoutRoot := filepath.Join(packageRoot, "vendor", triple)
	for _, dir := range []string{filepath.Dir(launcher), filepath.Join(layoutRoot, "bin"), filepath.Join(layoutRoot, "codex-resources"), filepath.Join(layoutRoot, "codex-path")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(packageRoot, "package.json"), []byte(`{"name":"@openai/codex","bin":{"codex":"bin/codex.js"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launcher, []byte("#!/no/such/node\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	native := filepath.Join(layoutRoot, "bin", codexNativeName(runtime.GOOS))
	for path, body := range map[string][]byte{
		native: []byte("MZ Windows fixture"),
		filepath.Join(layoutRoot, "codex-resources", "bwrap"):              []byte("fixture bwrap"),
		filepath.Join(layoutRoot, "codex-path", "rg"+filepath.Ext(native)): []byte("fixture rg"),
		filepath.Join(layoutRoot, "codex-package.json"):                    []byte(`{"name":"fixture"}`),
	} {
		if err := os.WriteFile(path, body, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_, err = resolveCodexSeatExecutable(launcher, nil, wsl.Info{Detected: true})
	var refusal *SeatBinaryError
	if !errors.As(err, &refusal) || refusal.Reason != SeatBinaryWindowsSide || refusal.Path != native {
		t.Fatalf("Codex npm native error = %#v, want native Windows-side refusal at %q", err, native)
	}
}

func TestRefuseWindowsPEHeaderOnWSLEvenWithoutExeSuffix(t *testing.T) {
	path := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(path, []byte("MZ Windows fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RefuseWindowsSideSeatBinary("codex", path, wsl.Info{Detected: true}); err == nil {
		t.Fatal("MZ executable without .exe suffix was accepted on WSL")
	}
	if err := RefuseWindowsSideSeatBinary("codex", path, wsl.Info{}); err != nil {
		t.Fatalf("MZ executable was rejected outside WSL: %v", err)
	}
}

func TestVerifyPinnedSeatIdentityFailsClosedForMissingOrChangedFenceDigest(t *testing.T) {
	dir := t.TempDir()
	native := filepath.Join(dir, "native-seat")
	if err := os.WriteFile(native, []byte("\x7fELFidentity fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	pinned, err := PinNativeSeatExecutable("fixture", native, nil)
	if err != nil {
		t.Fatalf("pin native seat: %v", err)
	}
	t.Cleanup(func() {
		if err := pinned.Close(); err != nil {
			t.Errorf("close pinned seat: %v", err)
		}
	})

	for _, tc := range []struct {
		name      string
		fenceSHA  string
		pinnedSHA string
		wantError bool
	}{
		{name: "same digest", fenceSHA: pinned.SHA256(), pinnedSHA: pinned.SHA256()},
		{name: "missing fence digest", pinnedSHA: pinned.SHA256(), wantError: true},
		{name: "changed bytes", fenceSHA: pinned.SHA256(), pinnedSHA: strings.Repeat("0", 64), wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := VerifyPinnedSeatIdentity("fixture", native, tc.pinnedSHA, native, tc.fenceSHA)
			if !tc.wantError {
				if err != nil {
					t.Fatalf("VerifyPinnedSeatIdentity: %v", err)
				}
				return
			}
			var refusal *SeatBinaryError
			if !errors.As(err, &refusal) || refusal.Reason != SeatBinaryChanged {
				t.Fatalf("VerifyPinnedSeatIdentity error = %v, want typed changed-since-fence refusal", err)
			}
		})
	}
}

func TestDowngradeBinaryIdentityFenceRemovesEveryClaim(t *testing.T) {
	complete := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		complete[slat] = fence.SlatProfile{Mode: string(slat), Enforcement: fence.Enforced}
	}

	for _, tc := range []struct {
		name string
		eng  *Engagement
		env  *envelope.Envelope
	}{
		{
			name: "complete preflight grant",
			eng:  &Engagement{Fence: complete},
			env:  &envelope.Envelope{},
		},
		{
			name: "incomplete grant becomes degenerate",
			eng:  &Engagement{Fence: fence.Profile{fence.SlatFS: complete[fence.SlatFS]}},
			env:  &envelope.Envelope{Fence: fence.Profile{fence.SlatFS: complete[fence.SlatFS]}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := DowngradeBinaryIdentityFence(tc.eng, tc.env, "fixture", errors.New("staged bytes changed"))
			if got.FenceDowngrade == nil || got.FenceDowngrade.Reason != envelope.FenceDowngradeReasonBinaryIdentityChanged {
				t.Fatalf("FenceDowngrade = %#v, want binary identity change", got.FenceDowngrade)
			}
			for _, slat := range fence.AllSlats {
				profile, ok := got.Fence[slat]
				if !ok || profile.Enforcement != fence.Honor {
					t.Fatalf("Fence[%s] = %#v, want an honor claim", slat, profile)
				}
				if tc.name == "incomplete grant becomes degenerate" && profile.Mode != fence.ModeUnknown {
					t.Fatalf("Fence[%s].Mode = %q, want %q for a degenerate grant", slat, profile.Mode, fence.ModeUnknown)
				}
			}
		})
	}
}

func TestPinCopilotExecutablePinsNodeAndDetectsPackageEntryChange(t *testing.T) {
	dir := t.TempDir()
	entry := filepath.Join(dir, "copilot")
	if err := os.WriteFile(entry, []byte("#!/usr/bin/env node\nrequire('./package-tree')\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	node := filepath.Join(dir, "node")
	if err := os.WriteFile(node, []byte("\x7fELFnode fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	pinned, err := PinCopilotExecutable(entry, node, nil)
	if err != nil {
		t.Fatalf("pin Copilot node entry: %v", err)
	}
	t.Cleanup(func() {
		if err := pinned.Close(); err != nil {
			t.Errorf("close pinned Copilot node: %v", err)
		}
	})
	name, args := pinned.Command([]string{"--json"})
	if name == node || len(args) != 2 || args[0] != resolvedFixturePath(t, entry) || args[1] != "--json" || len(pinned.EntrySHA256()) != 64 || len(pinned.NodeSHA256()) != 64 {
		t.Fatalf("pinned Copilot command = %q %q, entry sha=%q node sha=%q", name, args, pinned.EntrySHA256(), pinned.NodeSHA256())
	}
	if err := pinned.Verify(); err != nil {
		t.Fatalf("verify pinned Copilot command: %v", err)
	}
	if err := os.WriteFile(entry, []byte("#!/usr/bin/env node\nrequire('./replacement')\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := pinned.Verify(); err == nil || !strings.Contains(err.Error(), "package entry SHA-256 changed") {
		t.Fatalf("verify after package-entry replacement = %v, want hash mismatch", err)
	}
}

func TestPinnedSeatCloseRemovesFrozenStagingDirectories(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	native := filepath.Join(t.TempDir(), "native-seat")
	if err := os.WriteFile(native, []byte("\x7fELFnative seat fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	pinned, err := PinNativeSeatExecutable("fixture", native, nil)
	if err != nil {
		t.Fatalf("pin native seat: %v", err)
	}
	t.Cleanup(func() { _ = pinned.Close() })

	if err := pinned.Close(); err != nil {
		t.Fatalf("close pinned seat: %v", err)
	}
	remaining, err := filepath.Glob(filepath.Join(tmp, frozenSeatPrefix+"*"))
	if err != nil {
		t.Fatalf("glob frozen seat staging directories: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("Close left frozen seat staging directories: %v", remaining)
	}
}

func TestPinNativeSeatExecutable_PinsTheWholeMacOSAppBundle(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "seat.app")
	native := filepath.Join(bundle, "Contents", "MacOS", "seat")
	for path, body := range map[string]string{
		native: "\x7fELFnative seat fixture",
		filepath.Join(bundle, "Contents", "Info.plist"):                      "plist",
		filepath.Join(bundle, "Contents", "_CodeSignature", "CodeResources"): "seal",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	root, rel, ok := macOSAppBundle(native, "darwin")
	if !ok || root != bundle || rel != "Contents/MacOS/seat" {
		t.Fatalf("macOSAppBundle = %q, %q, %v", root, rel, ok)
	}
	if _, _, ok := macOSAppBundle(native, "linux"); ok {
		t.Fatal("a bundle layout must not change how Linux pins a seat")
	}
	if runtime.GOOS != "darwin" {
		return
	}
	var refused *SeatBinaryError
	if _, err := PinNativeSeatExecutable("fixture", native, nil); !errors.As(err, &refused) || refused.Reason != SeatBinaryPinFailed {
		t.Fatalf("a bundle whose seal does not verify = %v, want a pin refusal", err)
	}
	signFixtureApp(t, bundle, native)
	pinned, err := PinNativeSeatExecutable("fixture", native, nil)
	if err != nil {
		t.Fatalf("pin app bundle: %v", err)
	}
	t.Cleanup(func() { _ = pinned.Close() })
	want, err := sha256File(native)
	if err != nil {
		t.Fatal(err)
	}
	if pinned.SHA256() != want || pinned.Source() != resolvedFixturePath(t, native) {
		t.Fatalf("pinned identity = %q %q, want the inner executable's", pinned.SHA256(), pinned.Source())
	}
	contents := filepath.Dir(filepath.Dir(pinned.Path()))
	for _, sibling := range []string{"Info.plist", filepath.Join("_CodeSignature", "CodeResources")} {
		if _, err := os.Stat(filepath.Join(contents, sibling)); err != nil {
			t.Fatalf("the pinned copy lost a file its signature covers: %v", err)
		}
	}
	if out, err := exec.Command(pinned.Path(), "-test.run=^$").CombinedOutput(); err != nil {
		t.Fatalf("the pinned app does not run: %v: %s", err, out)
	}
	pinned.tree.Files["seat.app/Contents/Info.plist"] = "changed"
	if err := pinned.Verify(); err == nil {
		t.Fatal("a changed bundle file must fail verification, not only a changed executable")
	}
}

func signFixtureApp(t *testing.T, bundle, native string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(native, blob, 0o755); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleExecutable</key><string>seat</string><key>CFBundleIdentifier</key><string>test.peer.seat</string></dict></plist>`
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(bundle, "Contents", "_CodeSignature")); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", bundle).CombinedOutput(); err != nil {
		t.Fatalf("sign fixture app: %v: %s", err, out)
	}
}

func TestPinNativeSeatExecutable_UnsignedBundleKeepsTheSingleFilePin(t *testing.T) {
	native := filepath.Join(t.TempDir(), "seat.app", "Contents", "MacOS", "seat")
	if _, _, ok := macOSAppBundle(native, "darwin"); ok {
		t.Fatal("a directory with no code signature is not a signed app bundle")
	}
}

func TestPinNativeSeatExecutableSweepsDeadFrozenCopies(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	if runtime.GOOS == "windows" {
		t.Setenv("TMP", tmp)
		t.Setenv("TEMP", tmp)
	}
	staleDir := filepath.Join(tmp, frozenSeatPrefix+"dead")
	if err := os.Mkdir(staleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(staleDir, "native-seat")
	if err := os.WriteFile(stale, []byte("\x7fELFstale native seat"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleDir, "peer-owner.pid"), []byte("4242"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := agyfreeze.Freeze(stale); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		agyfreeze.SweepStale(tmp, frozenSeatPrefix, func(int) bool { return false })
	})
	originalPIDAlive := seatPinPIDAlive
	seatPinPIDAlive = func(int) bool { return false }
	t.Cleanup(func() { seatPinPIDAlive = originalPIDAlive })

	native := filepath.Join(t.TempDir(), "native-seat")
	if err := os.WriteFile(native, []byte("\x7fELFnative seat fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	pinned, err := PinNativeSeatExecutable("fixture", native, nil)
	if err != nil {
		t.Fatalf("pin native seat after stale copy: %v", err)
	}
	t.Cleanup(func() { _ = pinned.Close() })
	if _, err := os.Stat(staleDir); !os.IsNotExist(err) {
		t.Fatalf("dead frozen seat copy survived the next pin: %v", err)
	}
}

func TestCodexNPMPlatformsUseLiteralWrapperTriples(t *testing.T) {
	cases := []struct {
		goos, goarch string
		packageName  string
		triple       string
	}{
		{"linux", "amd64", "@openai/codex-linux-x64", "x86_64-unknown-linux-musl"},
		{"linux", "arm64", "@openai/codex-linux-arm64", "aarch64-unknown-linux-musl"},
		{"darwin", "amd64", "@openai/codex-darwin-x64", "x86_64-apple-darwin"},
		{"darwin", "arm64", "@openai/codex-darwin-arm64", "aarch64-apple-darwin"},
		{"windows", "amd64", "@openai/codex-win32-x64", "x86_64-pc-windows-msvc"},
		{"windows", "arm64", "@openai/codex-win32-arm64", "aarch64-pc-windows-msvc"},
	}
	for _, tc := range cases {
		t.Run(tc.goos+"/"+tc.goarch, func(t *testing.T) {
			gotPackage, gotTriple, err := codexNPMPlatform(tc.goos, tc.goarch)
			if err != nil || gotPackage != tc.packageName || gotTriple != tc.triple {
				t.Fatalf("codexNPMPlatform(%s, %s) = (%q, %q, %v), want (%q, %q, nil)", tc.goos, tc.goarch, gotPackage, gotTriple, err, tc.packageName, tc.triple)
			}

			packageRoot := filepath.Join(t.TempDir(), "node_modules", "@openai", "codex")
			layoutRoot := filepath.Join(packageRoot, "node_modules", filepath.FromSlash(tc.packageName), "vendor", tc.triple)
			writeCodexNativeLayout(t, layoutRoot, codexNativeName(tc.goos))
			platformRoot := filepath.Dir(filepath.Dir(layoutRoot))
			if err := os.WriteFile(filepath.Join(platformRoot, "package.json"), []byte(`{"name":"fixture-platform"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			resolved, err := resolveCodexNPMNative("fixture-wrapper", packageRoot, tc.goos, tc.goarch)
			if err != nil {
				t.Fatalf("resolveCodexNPMNative: %v", err)
			}
			if resolved.LayoutRoot != layoutRoot || resolved.LayoutExecutable != filepath.ToSlash(filepath.Join("bin", codexNativeName(tc.goos))) {
				t.Fatalf("resolved layout = %+v, want root %q", resolved, layoutRoot)
			}
		})
	}
}

func TestResolveAndPinCodexWindowsNPMShimsUseTheNativeLayout(t *testing.T) {
	for name, contents := range map[string]string{
		"codex.cmd": "@ECHO off\r\n\"%_prog%\" \"%dp0%\\node_modules\\@openai\\codex\\bin\\codex.js\" %*\r\n",
		"codex.ps1": "#!/usr/bin/env pwsh\n& \"$basedir/node_modules/@openai/codex/bin/codex.js\" $args\n",
		"codex":     "#!/bin/sh\nexec node \"$basedir/node_modules/@openai/codex/bin/codex.js\" \"$@\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			actualPrefix := filepath.Join(root, "nvm", "v24.10.0")
			packageRoot := filepath.Join(actualPrefix, "node_modules", "@openai", "codex")
			layoutRoot := filepath.Join(packageRoot, "node_modules", "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc")
			writeCodexNativeLayout(t, layoutRoot, "codex.exe")
			for path, body := range map[string]string{
				filepath.Join(layoutRoot, "bin", "codex-code-mode-host.exe"):                    "MZ code-mode-host fixture",
				filepath.Join(layoutRoot, "codex-resources", "codex-command-runner.exe"):        "MZ command-runner fixture",
				filepath.Join(layoutRoot, "codex-resources", "codex-windows-sandbox-setup.exe"): "MZ sandbox-setup fixture",
				filepath.Join(layoutRoot, "codex-resources", "voice", "fixture.dat"):            "voice fixture",
			} {
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			platformRoot := filepath.Dir(filepath.Dir(layoutRoot))
			if err := os.WriteFile(filepath.Join(platformRoot, "package.json"), []byte(`{"name":"@openai/codex-win32-x64"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(packageRoot, "package.json"), []byte(`{"name":"@openai/codex","bin":{"codex":"bin/codex.js"}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			entry := filepath.Join(packageRoot, "bin", "codex.js")
			if err := os.MkdirAll(filepath.Dir(entry), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(entry, []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			shim := filepath.Join(actualPrefix, name)
			if err := os.WriteFile(shim, []byte(contents), 0o755); err != nil {
				t.Fatal(err)
			}

			alias := filepath.Join(root, "nodejs")
			requireDriverSymlink(t, actualPrefix, alias)
			command := filepath.Join(alias, name)
			resolved, err := resolveCodexSeatExecutableForPlatform(command, nil, wsl.Info{}, "windows", "amd64")
			if err != nil {
				t.Fatalf("resolve npm shim: %v", err)
			}
			native := filepath.Join(layoutRoot, "bin", "codex.exe")
			if resolved.Path != resolvedFixturePath(t, native) || resolved.LayoutRoot != resolvedFixturePath(t, layoutRoot) || resolved.LayoutExecutable != "bin/codex.exe" || resolved.ManagedPackageRoot != resolvedFixturePath(t, packageRoot) {
				t.Fatalf("resolved npm shim = %+v", resolved)
			}

			pinned, err := pinCodexSeatExecutableForPlatform(command, nil, wsl.Info{}, "windows", "amd64")
			if err != nil {
				t.Fatalf("pin npm shim native layout: %v", err)
			}
			t.Cleanup(func() {
				if err := pinned.Close(); err != nil {
					t.Errorf("close pinned Codex layout: %v", err)
				}
			})
			if pinned.Source() != resolvedFixturePath(t, native) || filepath.Base(pinned.Path()) != "codex.exe" || len(pinned.SHA256()) != 64 {
				t.Fatalf("pinned npm shim = path:%q source:%q sha:%q", pinned.Path(), pinned.Source(), pinned.SHA256())
			}
			if err := pinned.Verify(); err != nil {
				t.Fatalf("verify pinned npm shim layout: %v", err)
			}
			stagedRoot := filepath.Dir(filepath.Dir(pinned.Path()))
			for _, helper := range []string{
				filepath.Join("bin", "codex-code-mode-host.exe"),
				filepath.Join("codex-resources", "codex-command-runner.exe"),
				filepath.Join("codex-resources", "codex-windows-sandbox-setup.exe"),
				filepath.Join("codex-resources", "voice", "fixture.dat"),
			} {
				if _, err := os.Stat(filepath.Join(stagedRoot, helper)); err != nil {
					t.Fatalf("staged Windows helper %s: %v", helper, err)
				}
			}
			if err := VerifyPinnedSeatIdentity("codex", pinned.Source(), pinned.SHA256(), resolvedFixturePath(t, native), pinned.SHA256()); err != nil {
				t.Fatalf("verify Fence identity for npm shim native path: %v", err)
			}
			spawnEnv := pinned.SpawnEnv(nil, []string{"npm_config_user_agent=npm/11.0.0 node/v24"})
			expectedPackageRoot := resolvedFixturePath(t, packageRoot)
			if gotPackageRoot, ok := pinnedEnvValue(spawnEnv, "CODEX_MANAGED_PACKAGE_ROOT"); !ok || gotPackageRoot != expectedPackageRoot {
				t.Fatalf("managed package root = %q, present=%v", gotPackageRoot, ok)
			}
			if marker, ok := pinnedEnvValue(spawnEnv, codexManagedByNPM); !ok || marker != "1" {
				t.Fatalf("npm marker = %q, present=%v", marker, ok)
			}
		})
	}
}

func TestResolveCodexWindowsScriptsRefusesUnrelatedShims(t *testing.T) {
	for name, contents := range map[string]string{
		"other.cmd": "@ECHO off\r\necho not-codex\r\n",
		"other.ps1": "Write-Output not-codex\r\n",
		"other":     "#!/bin/sh\necho not-codex\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(path, []byte(contents), 0o755); err != nil {
				t.Fatal(err)
			}
			_, err := resolveCodexSeatExecutableForPlatform(path, nil, wsl.Info{}, "windows", "amd64")
			var refusal *SeatBinaryError
			if !errors.As(err, &refusal) || refusal.Reason != SeatBinaryShim {
				t.Fatalf("resolve unrelated Windows shim = %v, want typed shim refusal", err)
			}
		})
	}
}

func TestResolveCodexNPMNativeFindsHoistedPlatformPackage(t *testing.T) {
	project := t.TempDir()
	packageRoot := filepath.Join(project, "node_modules", "@openai", "codex")
	platformPackage := "@openai/codex-linux-x64"
	triple := "x86_64-unknown-linux-musl"
	layoutRoot := filepath.Join(project, "node_modules", filepath.FromSlash(platformPackage), "vendor", triple)
	writeCodexNativeLayout(t, layoutRoot, "codex")
	platformRoot := filepath.Dir(filepath.Dir(layoutRoot))
	if err := os.WriteFile(filepath.Join(platformRoot, "package.json"), []byte(`{"name":"fixture-platform"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	resolved, err := resolveCodexNPMNative("fixture-wrapper", packageRoot, "linux", "amd64")
	if err != nil {
		t.Fatalf("resolve hoisted Codex package: %v", err)
	}
	if resolved.LayoutRoot != layoutRoot {
		t.Fatalf("hoisted layout root = %q, want %q", resolved.LayoutRoot, layoutRoot)
	}
}

func TestCodexPackageRootRequiresTheDeclaredCodexBinEntry(t *testing.T) {
	root := t.TempDir()
	for path, body := range map[string]string{
		filepath.Join(root, "package.json"):    `{"name":"@openai/codex","bin":{"codex":"bin/codex.js"}}`,
		filepath.Join(root, "bin", "codex.js"): "#!/no/such/node\n",
		filepath.Join(root, "bin", "other.js"): "#!/no/such/node\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if got, ok := codexPackageRoot(filepath.Join(root, "bin", "codex.js")); !ok || got != resolvedFixturePath(t, root) {
		t.Fatalf("codex package root = %q, %v", got, ok)
	}
	if got, ok := codexPackageRoot(filepath.Join(root, "bin", "other.js")); ok || got != "" {
		t.Fatalf("non-bin script package root = %q, %v; want refusal", got, ok)
	}
}

func TestCodexPackageRootCanonicalizesSymlinkedWrapperBeforeDeclaredEntryComparison(t *testing.T) {
	root := t.TempDir()
	actual := filepath.Join(root, "actual")
	for path, body := range map[string]string{
		filepath.Join(actual, "package.json"):    `{"name":"@openai/codex","bin":{"codex":"bin/codex.js"}}`,
		filepath.Join(actual, "bin", "codex.js"): "#!/no/such/node\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(root, "alias")
	requireDriverSymlink(t, actual, alias)
	wrapper := filepath.Join(alias, "bin", "codex.js")
	if got, ok := codexPackageRoot(wrapper); !ok || got != resolvedFixturePath(t, actual) {
		t.Fatalf("codex package root through symlink = %q, %v; want %q, true", got, ok, resolvedFixturePath(t, actual))
	}
}

func TestNativeCodexLayoutRefusesSiblingLayoutWithoutMarker(t *testing.T) {
	root := t.TempDir()
	native := filepath.Join(root, "bin", "codex")
	for path, body := range map[string]string{
		native: "\x7fELFnative fixture",
		filepath.Join(root, "codex-resources", "bwrap"): "bwrap",
		filepath.Join(root, "codex-path", "rg"):         "rg",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := nativeCodexLayout(native, "linux"); err == nil {
		t.Fatal("nativeCodexLayout accepted a partial sibling layout with no codex-package.json")
	}
}

func TestValidateCodexLayout_WindowsUsesRGSuffixFromThePlatform(t *testing.T) {
	root := t.TempDir()
	native := filepath.Join(root, "bin", "codex-0.5")
	for path, body := range map[string]string{
		native: "MZ native fixture",
		filepath.Join(root, "codex-resources", "bwrap"): "bwrap",
		filepath.Join(root, "codex-path", "rg.exe"):     "rg",
		filepath.Join(root, "codex-package.json"):       `{}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := validateCodexLayout(root, native, "windows"); err != nil {
		t.Fatalf("validateCodexLayout() = %v, want the Windows rg.exe sidecar independent of a dot in %q", err, native)
	}
}

func TestPinnedCodexSpawnEnvRecreatesTheWrapperManagerMarker(t *testing.T) {
	pinned := PinnedExecutable{managedPackageRoot: "/fixture/package"}
	for _, tc := range []struct {
		name, userAgent, want string
	}{
		{"npm default", "npm/11.0.0 node/v24", codexManagedByNPM},
		{"bun", "bun/1.2.0 npm/?", codexManagedByBun},
		{"pnpm", "pnpm/10.0.0 npm/?", codexManagedByPNPM},
		{"vite plus", "vite-plus/0.7.0 npm/?", codexManagedByVitePlus},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := pinned.SpawnEnv([]string{
				"PATH=/bin",
				"CODEX_MANAGED_BY_NPM=stale", "CODEX_MANAGED_BY_BUN=stale",
				"CODEX_MANAGED_BY_PNPM=stale", "CODEX_MANAGED_BY_VITE_PLUS=stale",
			}, []string{"npm_config_user_agent=" + tc.userAgent})
			if got, ok := pinnedEnvValue(env, "CODEX_MANAGED_PACKAGE_ROOT"); !ok || got != "/fixture/package" {
				t.Fatalf("managed package root = %q, present=%v", got, ok)
			}
			for _, marker := range []string{codexManagedByNPM, codexManagedByBun, codexManagedByPNPM, codexManagedByVitePlus} {
				got, present := pinnedEnvValue(env, marker)
				if marker == tc.want {
					if !present || got != "1" {
						t.Fatalf("%s = %q, present=%v; want 1", marker, got, present)
					}
				} else if present {
					t.Fatalf("unexpected manager marker %s=%q", marker, got)
				}
			}
			if _, present := pinnedEnvValue(env, "npm_config_user_agent"); present {
				t.Fatal("native child retained npm_config_user_agent after wrapper recreation")
			}
		})
	}
}

func writeCodexNativeLayout(t *testing.T, root, nativeName string) {
	t.Helper()
	for path, body := range map[string]string{
		filepath.Join(root, "bin", nativeName):                           "\x7fELFnative fixture",
		filepath.Join(root, "codex-resources", "bwrap"):                  "bwrap",
		filepath.Join(root, "codex-path", "rg"+filepath.Ext(nativeName)): "rg",
		filepath.Join(root, "codex-package.json"):                        `{"name":"fixture"}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func pinnedEnvValue(env []string, want string) (string, bool) {
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if ok && name == want {
			return value, true
		}
	}
	return "", false
}

func resolvedFixturePath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolve fixture path %s: %v", path, err)
	}
	return resolved
}

func TestTheInstallCoversTheFilesBesideCodex(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	native := filepath.Join(root, "bin", codexNativeName(runtime.GOOS))
	helper := filepath.Join(root, "codex-resources", "bwrap")
	for path, body := range map[string]string{
		native: "\x7fELFcodex", helper: "old", filepath.Join(root, "codex-package.json"): "{}",
		filepath.Join(root, "codex-path", "rg"+filepath.Ext(native)): "rg",
	} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(body), 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	read := func() (program, install string) {
		t.Helper()
		pinned, err := pinCodexSeatExecutableForPlatform(native, nil, wsl.Info{}, runtime.GOOS, runtime.GOARCH)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = pinned.Close() }()
		return pinned.SHA256(), pinned.InstallSHA256()
	}
	program, old := read()
	if _, again := read(); again != old {
		t.Error("an unchanged Codex would be checked at every job")
	}
	if err := os.WriteFile(helper, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if after, install := read(); after != program || install == old {
		t.Errorf("a new sandbox helper beside the same Codex: program %v, install changed %v", after == program, install != old)
	}
}
