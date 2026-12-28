package copilot

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/docmatrix"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func writeNPMCopilot(t *testing.T, native ...string) (shim string) {
	t.Helper()
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"copilot.cmd": "@ECHO off\r\n\"%_prog%\"  \"%dp0%\\node_modules\\@github\\copilot\\npm-loader.js\" %*\r\n",
		"node.exe":    "node",
		"node_modules/@github/copilot/npm-loader.js": "loader",
	}
	for _, path := range native {
		files[path] = "MZ native"
	}
	for path, body := range files {
		full := filepath.Join(prefix, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(prefix, "copilot.cmd")
}

func TestNativeCopilotStartsTheProgramBehindTheNPMShim(t *testing.T) {
	const nested = "node_modules/@github/copilot/node_modules/@github/copilot-win32-x64/copilot.exe"
	const hoisted = "node_modules/@github/copilot-win32-x64/copilot.exe"
	for _, layout := range []string{nested, hoisted} {
		shim := writeNPMCopilot(t, layout)
		got, err := nativeCopilot("windows", shim, "amd64")
		if want := filepath.Join(filepath.Dir(shim), filepath.FromSlash(layout)); err != nil || got != want {
			t.Errorf("nativeCopilot = %q, %v; want %q", got, err, want)
		}
		if _, err := nativeCopilot("windows", shim, "arm64"); err == nil || !strings.Contains(err.Error(), "only on amd64") {
			t.Errorf("unmeasured architecture = %v, want a refusal that says so", err)
		}
		if got, err := nativeCopilot("linux", shim, "amd64"); err != nil || got != shim {
			t.Errorf("off Windows a file named copilot.cmd = %q, %v; want it unchanged", got, err)
		}
	}
	if got, err := nativeCopilot("windows", "/opt/copilot", "amd64"); err != nil || got != "/opt/copilot" {
		t.Errorf("a native path = %q, %v; want it unchanged", got, err)
	}
	other := filepath.Join(t.TempDir(), "copilot.cmd")
	if err := os.WriteFile(other, []byte("@echo off\r\nsomething.exe %*\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := nativeCopilot("windows", other, "amd64"); err == nil {
		t.Error("a batch file that is not npm's shim was accepted")
	}
}

func TestWindowsHomeHoldsAnExeThatResumeFinds(t *testing.T) {
	shim := writeNPMCopilot(t, "node_modules/@github/copilot-win32-x64/copilot.exe")
	source := filepath.Join(filepath.Dir(shim), "node_modules", "@github", "copilot-win32-x64", "copilot.exe")
	d := testDriver(t, &fakeRunner{})
	d.cfg.Platform, d.cfg.Binary = "windows", source
	old := symlinkFn
	symlinkFn = func(string, string) error { return os.ErrPermission }
	t.Cleanup(func() { symlinkFn = old })
	home, err := d.prepareHome("eng-win")
	if err != nil {
		t.Fatal(err)
	}
	linked, err := os.Stat(home.copilotPath)
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(home.copilotPath) != "copilot.exe" || !os.SameFile(linked, original) {
		t.Fatalf("scoped program = %s, want a hard link named copilot.exe rather than another 200 MB copy", home.copilotPath)
	}
	config, err := os.Stat(filepath.Join(home.root, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	real, err := os.Stat(filepath.Join(d.cfg.RealHome, ".copilot", "config.json"))
	if err != nil || os.SameFile(config, real) {
		t.Fatalf("login config shares the user's file (err=%v): Copilot writes to its own copy", err)
	}
	reopened, err := d.openHome("eng-win")
	if err != nil || reopened.copilotPath != home.copilotPath {
		t.Fatalf("openHome = %+v, %v", reopened, err)
	}
}

func TestWindowsCredentialIsMatchedByNameForTheLastLogin(t *testing.T) {
	target := WindowsCredentialTarget([]byte(`{"host":"https://github.com","login":"octo"}`))
	if target != "https://github.com:octo:github.copilot-cli" {
		t.Fatalf("target = %q", target)
	}
	heading := "Currently stored credentials for " + target + ":\n"
	if WindowsCredentialListed(heading+"* NONE *", target) || !WindowsCredentialListed(heading+"Target: LegacyGeneric:target="+target, target) {
		t.Fatal("the heading alone must not count as a stored credential")
	}
	for _, raw := range []string{"", "null", `{"host":"https://github.com"}`, `"octo"`} {
		if got := WindowsCredentialTarget([]byte(raw)); got != "" || WindowsCredentialListed("", got) {
			t.Errorf("target for %q = %q, want none", raw, got)
		}
	}
	if err := findWindowsCredentialMetadata(context.Background(), nil, ""); err == nil {
		t.Error("a login that names no user was accepted")
	}
}

func TestScopedProfileHidesTheRealWindowsHome(t *testing.T) {
	if got := scopedProfile(`UserProfile=C:\work`, "scoped"); got != "UserProfile=scoped" {
		t.Errorf("profile entry = %q", got)
	}
	if got := scopedProfile("TERM=xterm", "scoped"); got != "TERM=xterm" {
		t.Errorf("unrelated entry = %q", got)
	}
}

func TestAskDropsOnlyTheGoCachesFromTheAllowlist(t *testing.T) {
	for _, name := range append([]string{"TERM", "LANG"}, envallow.PlatformNames...) {
		if envallow.Has(workspaceForcedEnv, name) {
			t.Errorf("%s is dropped from every ask, though the allowlist admits it", name)
		}
	}
	if !envallow.Has(workspaceForcedEnv, "GOCACHE") || !envallow.Has(workspaceForcedEnv, "GOTMPDIR") {
		t.Error("an ask would inherit the user's Go caches")
	}
}

func TestWindowsDocRowMatchesFence(t *testing.T) {
	row, err := docmatrix.WindowsRow("copilot")
	if err != nil {
		t.Fatal(err)
	}
	granted, err := New(Config{Platform: "windows", VersionProbe: func() string { return copilotVersionMeasured }}).Fence(fence.MinimalRequest())
	if err != nil {
		t.Fatal(err)
	}
	for _, slat := range docmatrix.Slats {
		if got, doc := string(granted[fence.Slat(slat)].Enforcement), row[slat]; got != doc {
			t.Errorf("copilot %s on windows: Fence() says %q, docs/windows/support.md says %q", slat, got, doc)
		}
	}
}

func TestWindowsRefusesASeatThatMovedAfterItsLimitsWereChecked(t *testing.T) {
	root := t.TempDir()
	checked, moved := filepath.Join(root, "checked.exe"), filepath.Join(root, "moved.exe")
	for _, path := range []string{checked, moved} {
		if err := os.WriteFile(path, nativeFixtureBytes("copilot"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runner := &fakeRunner{}
	d := testDriver(t, runner)
	d.cfg.Platform, d.cfg.Binary = "windows", checked
	d.cfg.VersionProbe = func() string { return copilotVersionMeasured }
	if _, err := d.Fence(fence.MinimalRequest()); err != nil {
		t.Fatal(err)
	}
	if err := d.verifyFenceSource(); err != nil {
		t.Fatalf("the checked program was refused: %v", err)
	}
	d.cfg.Binary = moved
	env, err := d.Invoke(context.Background(), engagement(), "hi")
	if err != nil || env.Error == nil || env.Error.Code != "seat_unavailable" || runner.name != "" {
		t.Fatalf("a different copilot.exe ran: %+v, %v, ran %q", env, err, runner.name)
	}
	if err := d.refuseMovedSeat(d.lastSeatPath); err != nil {
		t.Errorf("refused the checked path: %v", err)
	}
}

func TestAWindowsAskIsNotGivenTheUsersTemporaryFolder(t *testing.T) {
	d := New(Config{Platform: "windows", Environ: func() []string { return []string{`Temp=C:\user\temp`, `TMP=C:\user\temp`} }})
	if !d.LimitReads() {
		t.Fatal("a Windows ask cannot limit reads")
	}
	home, work := &scopedHome{root: t.TempDir()}, t.TempDir()
	if err := d.writeSandboxPolicy(home, "", &driver.Engagement{Workdir: &work}); err != nil {
		t.Fatal(err)
	}
	_, env := d.turnEnv(home, "")
	for _, name := range []string{"TEMP", "TMP"} {
		if !slices.Contains(env, name+"="+home.tmpDir()) {
			t.Errorf("%s does not name the ask's own folder: %v", name, env)
		}
	}
	if strings.Contains(strings.Join(env, "\n"), `C:\user\temp`) {
		t.Errorf("Copilot's sandbox opens what these name: %v", env)
	}
	if info, err := os.Stat(home.tmpDir()); err != nil || !info.IsDir() {
		t.Errorf("the ask has no temporary folder: %v", err)
	}
}
