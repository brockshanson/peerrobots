package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/testutil/elftest"
	"github.com/peerrobots/peerrobots/internal/testutil/oddfolder"
)

func init() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		os.Exit(0)
	}
}

func limitedHire(platform, version string) *Driver {
	d := NewHire(Config{Platform: platform, VersionProbe: func() string { return "GitHub Copilot CLI " + version + "." },
		Environ: func() []string { return []string{"PATH=/usr/bin", "HOME=/h"} }})
	d.LimitSecrets()
	return d
}

func TestSecretsLimitIsClaimedForAMacHireOfAnyVersion(t *testing.T) {
	req := fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}
	for _, version := range []string{copilotVersionMeasured, "9.9.9"} {
		d := limitedHire("darwin", version)
		p, err := d.Fence(req)
		if err != nil {
			t.Fatal(err)
		}
		for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatNet, fence.SlatServices, fence.SlatSecrets} {
			if p[slat].Enforcement != fence.Enforced || !strings.Contains(p[slat].How, "peer's own macOS sandbox") {
				t.Errorf("%s %s: %+v", version, slat, p[slat])
			}
		}
		if d.UntestedVersionWarning() != "" {
			t.Errorf("%s: %s", version, d.UntestedVersionWarning())
		}
		d.ResetLimits()
		if p, err = d.Fence(req); err != nil || p[fence.SlatSecrets].Enforcement == fence.Enforced || d.jobFence() {
			t.Errorf("%s: the limit stayed after a reset: %+v %v", version, p[fence.SlatSecrets], err)
		}
	}
	ask := New(Config{Platform: "darwin"})
	if ask.LimitSecrets(); ask.UseOwnFence() || limitedHire("linux", copilotVersionMeasured).UseOwnFence() {
		t.Error("a launch without a job fence says that it has one")
	}
	if ask.jobFence() || limitedHire("linux", copilotVersionMeasured).jobFence() {
		t.Error("the job fence is for hires on macOS only")
	}
}

func TestJobStartsOnlyThroughTheFence(t *testing.T) {
	for name, failure := range map[string]error{"holds": nil, "fails": errors.New("the check failed")} {
		r := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
		d := testDriver(t, r)
		d.cfg.WorkspaceWrite, d.cfg.Platform = true, "darwin"
		d.cfg.NestProber = func() outerfence.NestProbeResult { return outerfence.NestProbeResult{} }
		if err := os.MkdirAll(filepath.Join(d.cfg.RealHome, "Library", "Keychains"), 0o700); err != nil {
			t.Fatal(err)
		}
		d.LimitSecrets()
		var plan jobPlan
		stopped := false
		d.startJob = func(_ context.Context, _ *Driver, p jobPlan) (job, error) {
			plan = p
			return job{path: "/fence", args: append([]string{"in-fence"}, p.args...), env: []string{"FENCED=1"}, stop: func() { stopped = true }}, failure
		}
		work := t.TempDir()
		env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "job", Turn: 1, Workdir: &work}, "go")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(plan.args, "--no-sandbox") || slices.Contains(plan.args, "--sandbox") {
			t.Errorf("%s: arguments %q", name, plan.args)
		}
		if failure != nil {
			d.ResetLimits()
			if !d.UseOwnFence() {
				t.Fatal("a Mac hire has no fence of its own")
			}
			byDefault, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "job", Turn: 1, Workdir: &work}, "go")
			if err != nil || byDefault.Error == nil || !strings.Contains(byDefault.Error.Message, "secrets: anything") || strings.Contains(env.Error.Message, "secrets: anything") {
				t.Errorf("the setting that turns the default off: %+v, then %+v %v", env.Error, byDefault.Error, err)
			}
			if r.name != "" || env.Error == nil || !env.Error.ProviderNotStarted || !strings.Contains(env.Error.Message, "the check failed") {
				t.Errorf("a job started after a failed check: %q %+v", r.name, env.Error)
			}
			continue
		}
		if r.name != "/fence" || r.args[0] != "in-fence" || !slices.Equal(r.env, []string{"FENCED=1"}) || !stopped {
			t.Errorf("ran %q %q env %q stopped %v", r.name, r.args, r.env, stopped)
		}
	}
}

func TestJobRefusesAPlainFileSignInItCannotMove(t *testing.T) {
	for _, tokens := range []string{`{"h:x":{"token":"planted"}}`, `{"h:x":""}`, `{"h:x:a":"one","h:x:b":"two"}`} {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "config.json"), []byte(`{"loggedInUsers":[{}],"lastLoggedInUser":{"host":"h","login":"x"},"authTokens":`+tokens+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := startJob(context.Background(), limitedHire("darwin", copilotVersionMeasured), jobPlan{home: &scopedHome{root: root}})
		if err == nil || !strings.Contains(err.Error(), "plain file") {
			t.Errorf("%s: err = %v", tokens, err)
		}
	}
}

func TestAPlainFileSignInMovesToTheEnvironment(t *testing.T) {
	id := loginIdentity{LastLoggedInUser: json.RawMessage(`{"host":"https://acme.ghe.com","login":"x"}`),
		AuthTokens: map[string]json.RawMessage{"https://acme.ghe.com:x": json.RawMessage(`"planted"`), "https://acme.ghe.com:x:a": json.RawMessage(`"planted"`)}}
	env, err := id.moveTokenToEnv()
	if want := []string{"COPILOT_GITHUB_TOKEN=planted", "COPILOT_GH_HOST=acme.ghe.com"}; err != nil || !slices.Equal(env, want) || id.hasStoredToken() {
		t.Errorf("env %q, left %v, err %v", env, id.AuthTokens, err)
	}
}

func TestTheFencesGitDropsTheSignIn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fence exists only on macOS")
	}
	ours, theirs := t.TempDir(), filepath.Join(t.TempDir(), "it's theirs")
	if err := os.Mkdir(theirs, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(theirs, "git"), []byte("#!/bin/sh\necho \"[$COPILOT_GITHUB_TOKEN] $2\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeGitWithoutToken(ours, t.TempDir()+":"+theirs); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(ours, "git"), "log", "a b")
	cmd.Env = []string{"PATH=" + theirs + ":" + ours, "COPILOT_GITHUB_TOKEN=planted"}
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "[] a b\n" {
		t.Errorf("git saw %q, %v", out, err)
	}
}

func TestJobFenceRulesKeepCopilotsHomeClosed(t *testing.T) {
	dir := t.TempDir()
	p := outerfence.JobPaths{Worktree: "/w", Home: "/h", Keychains: "/k", Program: "/p", Copilot: &outerfence.CopilotJob{}}
	path, err := outerfence.MaterializeDarwinJobProfile(dir, p)
	if err != nil {
		t.Fatal(err)
	}
	closed, _ := os.ReadFile(path)
	p.Copilot.ReadAnything = true
	if path, err = outerfence.MaterializeDarwinJobProfile(dir, p); err != nil {
		t.Fatal(err)
	}
	open, _ := os.ReadFile(path)
	if strings.Contains(string(closed), "(allow file-read-data)\n") || !strings.Contains(string(open), "(allow file-read-data)\n") {
		t.Error("the read rules do not follow the read limit")
	}
}

func TestJobDoesNotStartWhenTheRealCheckFails(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	r := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
	d := testDriver(t, r)
	d.cfg.WorkspaceWrite, d.cfg.Platform, d.cfg.Binary = true, "darwin", filepath.Join(t.TempDir(), "copilot")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.cfg.Binary, program, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(d.cfg.RealHome, "Library", "Keychains"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.cfg.RealHome, ".copilot", "config.json"), []byte(`{"loggedInUsers":[{"host":"h","login":"x"}],"lastLoggedInUser":{"host":"h","login":"x"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	d.LimitSecrets()
	work := t.TempDir()
	env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "job", Turn: 1, Workdir: &work}, "go")
	if err != nil || env.Error == nil || !strings.Contains(env.Error.Message, "the check ended early") || r.name != "" {
		t.Errorf("err %v, error %+v, ran %q", err, env.Error, r.name)
	}
}

func TestAFencedHireGetsItsOwnSearchPort(t *testing.T) {
	d := limitedHire("darwin", copilotVersionMeasured)
	d.BorrowSearch(func() (driver.SearchHelper, error) { return driver.SearchHelper{Seat: "codex"}, nil })
	d.cfg.Hidden = nil
	root, work := t.TempDir(), t.TempDir()
	home := &scopedHome{root: root}
	if err := os.MkdirAll(filepath.Join(root, "Library", "Keychains"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, web := range []bool{true, false} {
		d.web = nil
		if web && !d.SearchWeb() {
			t.Fatal(d.LimitAdvice())
		}
		run, stop, err := d.startSearch(context.Background(), home)
		if err != nil {
			t.Fatal(err)
		}
		if network, _, err := d.startSites(run); err != nil || network["allowOutbound"] != false {
			t.Errorf("a fenced hire was given Copilot's own network: %v %v", network, err)
		}
		f := &jobFence{d: d, root: t.TempDir()}
		if err := f.fence(jobPlan{home: home, worktree: work}, os.Args[0]); err != nil {
			t.Fatal(err)
		}
		config, _ := os.ReadFile(searchConfig(home))
		if port := fmt.Sprintf("http://127.0.0.1:%d/mcp", f.paths.ProxyPort); web != strings.Contains(string(config), port) || web == (f.paths.ProxyPort == noProxyPort) || f.paths.SitesPort != 0 {
			t.Errorf("web=%v: ports %d and %d, settings %s", web, f.paths.ProxyPort, f.paths.SitesPort, config)
		}
		stop()
		if home.searchPort != 0 {
			t.Error("the next turn kept the port")
		}
	}
}

func TestTheCheckNeedsNoAllowAllMode(t *testing.T) {
	if len(checkApprovals) == 0 {
		t.Fatal("the check approves nothing")
	}
	for _, flag := range checkApprovals {
		if strings.Contains(flag, "allow-all") || strings.Contains(flag, "yolo") {
			t.Errorf("a company policy can turn off %s, and then no hire starts", flag)
		}
	}
}

type npmCopilot struct{ entry, native, node string }

func (c npmCopilot) write(t *testing.T, path, text string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, nativeFixtureBytes(text), 0o700)); err != nil {
		t.Fatal(err)
	}
}

func newNPMCopilot(t *testing.T, platform string) npmCopilot {
	t.Helper()
	packages := filepath.Join(t.TempDir(), "node_modules", "@github")
	c := npmCopilot{filepath.Join(packages, "copilot", "npm-loader.js"), filepath.Join(packages, "copilot-"+platform+"-x64", "copilot"), filepath.Join(t.TempDir(), nativeFixtureExecutable("node"))}
	if err := errors.Join(os.MkdirAll(filepath.Dir(c.entry), 0o700), os.WriteFile(c.entry, []byte("#!/usr/bin/env node\n"), 0o700)); err != nil {
		t.Fatal(err)
	}
	c.write(t, c.node, "node")
	return c
}

func TestAnUpdateBehindTheSameNPMStartFileIsADifferentInstall(t *testing.T) {
	npm := newNPMCopilot(t, "linux")
	install := func(version string) string {
		t.Helper()
		pinned, err := driver.PinCopilotExecutable(npm.entry, npm.node, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = pinned.Close() }()
		sum, err := installedCopy(pinned, "linux", version)
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	if install("1.0.121") == install("1.0.122") {
		t.Error("a new version whose program peer cannot find would not be checked")
	}
	npm.write(t, npm.native, "old")
	old := install("1.0.121")
	if install("1.0.121") != old {
		t.Error("an unchanged install would be checked at every job")
	}
	npm.write(t, npm.native, "new")
	if install("1.0.121") == old {
		t.Error("a new program behind the same start file would not be checked")
	}
}

func TestNPMCopilotRunsWithoutNode(t *testing.T) {
	for _, hire := range []bool{false, true} {
		npm := newNPMCopilot(t, "darwin")
		npm.write(t, npm.native, "copilot")
		t.Setenv("PATH", t.TempDir())
		d := testDriver(t, &fakeRunner{})
		d.cfg.Binary, d.cfg.Platform = npm.entry, "darwin"
		program, err := d.resolveBinary()
		if err != nil {
			t.Fatal(err)
		}
		pinned, err := driver.PinCopilotExecutable(program, "", nil)
		if err != nil || pinned.NodeSHA256() != "" {
			t.Fatalf("hire=%v: peer would run %q with Node.js, %v", hire, program, err)
		}
		defer func() { _ = pinned.Close() }()
		want := []string{promptFlag + "go", "-s"}
		name, args := pinned.Command(want)
		if hire {
			f := &jobFence{d: d}
			if name, args, err = f.nativeProgram(jobPlan{pinned: pinned, args: args}); err != nil || f.install != pinned.EntrySHA256() {
				t.Fatalf("install %q, %v", f.install, err)
			}
		}
		if name != pinned.Program() || !slices.Equal(args, want) {
			t.Errorf("hire=%v: %s %q, want the pinned program with %q", hire, name, args, want)
		}
	}
}

func TestLinuxStillStartsNPMsCopilotWithNode(t *testing.T) {
	npm := newNPMCopilot(t, "linux")
	npm.write(t, npm.native, "copilot")
	if got, err := nativeCopilot("linux", npm.entry, "amd64"); err != nil || got != npm.entry {
		t.Errorf("program = %q, %v; want npm's script", got, err)
	}
}

func TestLinuxStartsNPMsCopilotItselfWhenNodeNeedsItsFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Linux Node is not a program that Windows finds on PATH")
	}
	npm, node := newNPMCopilot(t, "linux"), elftest.Needing(t, "libpeer-node.so.1", "$ORIGIN")
	if err := os.WriteFile(filepath.Join(filepath.Dir(node), "libpeer-node.so.1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(node))
	if got, err := nativeCopilot("linux", npm.entry, "amd64"); err != nil || got != npm.entry {
		t.Errorf("without npm's program package: %q, %v; want npm's script", got, err)
	}
	npm.write(t, npm.native, "copilot")
	want, err := filepath.EvalSymlinks(npm.native)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := nativeCopilot("linux", npm.entry, "amd64"); err != nil || got != want {
		t.Errorf("program = %q, %v; want %q", got, err, want)
	}
}

func TestAHireNoticesAnUpdatedNPMCopilot(t *testing.T) {
	npm := newNPMCopilot(t, "darwin")
	installs := map[string]bool{}
	for _, text := range []string{"old", "new"} {
		npm.write(t, npm.native, text)
		program, err := nativeCopilot("darwin", npm.entry, "arm64")
		if err != nil {
			t.Fatal(err)
		}
		pinned, err := driver.PinCopilotExecutable(program, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = pinned.Close() }()
		f := &jobFence{}
		if _, _, err := f.nativeProgram(jobPlan{pinned: pinned}); err != nil {
			t.Fatal(err)
		}
		installs[f.install] = true
	}
	if len(installs) != 2 {
		t.Error("the hire would reuse the old program's check")
	}
}

func TestAJobRefusesACopilotThatNeedsNode(t *testing.T) {
	npm := newNPMCopilot(t, "darwin")
	pinned, err := driver.PinCopilotExecutable(npm.entry, npm.node, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pinned.Close() }()
	_, args := pinned.Command([]string{"-s"})
	if _, _, err := (&jobFence{}).nativeProgram(jobPlan{pinned: pinned, args: args}); !errors.Is(err, driver.ErrNoNPMCopilot) {
		t.Errorf("err = %v, want a refusal that names the missing package", err)
	}
}

func TestAnAskNoticesAnUpdatedNPMCopilot(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Copilot's own sandbox starts without other tools only on macOS")
	}
	npm := newNPMCopilot(t, "darwin")
	t.Setenv("PATH", filepath.Dir(npm.node))
	var checked []string
	for _, program := range []string{"old", "new"} {
		npm.write(t, npm.native, program)
		d := testDriver(t, &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")})
		d.cfg.Binary, d.cfg.Platform = npm.entry, "darwin"
		d.cfg.VersionProbe = func() string { return copilotVersionMeasured }
		d.LimitReads()
		d.checkSandbox = func(_ context.Context, _ *Driver, plan sandboxPlan) error {
			checked = append(checked, plan.sha)
			return nil
		}
		if err := os.MkdirAll(filepath.Join(d.cfg.RealHome, "Library", "Keychains"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Fence(fence.MinimalRequest()); err != nil {
			t.Fatal(err)
		}
		e, work := engagement(), t.TempDir()
		e.Workdir = &work
		if env, err := d.Invoke(context.Background(), e, "reply OK"); err != nil || len(checked) == 0 {
			t.Fatalf("no check ran: %+v, %v", env.Error, err)
		}
	}
	if len(checked) != 2 || checked[0] == checked[1] {
		t.Errorf("the ask would reuse the old program's check: %q", checked)
	}
}

func TestASecondTryOfATurnIsSignedInToo(t *testing.T) {
	seen := []bool{}
	d := testDriver(t, nil)
	d.cfg.Runner = &fakeRunner{stdout: fixture(t, "resume-turn2-1.0.121.jsonl"), atRun: func() {
		raw, _ := os.ReadFile(filepath.Join(d.homes[engagement().EngagementID].root, "config.json"))
		seen = append(seen, strings.Contains(string(raw), `"authTokens"`))
	}}
	for range 2 {
		if _, err := d.Invoke(t.Context(), engagement(), "go"); err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != 2 || !seen[0] || !seen[1] {
		t.Errorf("signed in at each try: %v", seen)
	}
}

func TestTheCheckWorksInAFolderWithAnOddName(t *testing.T) {
	dir := oddfolder.New(t)
	secret, made, script := filepath.Join(dir, "config.json"), filepath.Join(dir, "made"), filepath.Join(dir, "check.sh")
	oddfolder.Read(t, readCommand("cat", secret), secret)
	oddfolder.Marks(t, markCommand(made), made)
	if err := os.WriteFile(script, []byte("echo started"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := oddfolder.Run(t, runCommand(script)); got != "started\n" {
		t.Errorf("the script did not start: %q", got)
	}
}
