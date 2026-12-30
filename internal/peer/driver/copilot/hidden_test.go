package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

func hide(paths ...string) hidden.Source {
	return func() (hidden.Files, error) { return hidden.Files{Paths: paths}, nil }
}

func deniedIn(t *testing.T, root string) (denied, readonly []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Sandbox struct {
			Enabled    bool
			UserPolicy struct {
				Filesystem struct{ DeniedPaths, ReadonlyPaths []string }
			}
		}
	}
	if err := json.Unmarshal(raw, &got); err != nil || !got.Sandbox.Enabled {
		t.Fatalf("%s: %v", raw, err)
	}
	return got.Sandbox.UserPolicy.Filesystem.DeniedPaths, got.Sandbox.UserPolicy.Filesystem.ReadonlyPaths
}

func TestSandboxPolicyHidesTheFiles(t *testing.T) {
	for _, write := range []bool{false, true} {
		home := &scopedHome{root: t.TempDir()}
		copied := filepath.Join(home.root, "config.json")
		if err := os.WriteFile(copied, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		d := New(Config{Platform: "darwin", WorkspaceWrite: write, Hidden: hide("/h/.ssh")})
		if err := d.writeSandboxPolicy(home, t.TempDir(), &driver.Engagement{}); err != nil {
			t.Fatal(err)
		}
		denied, readonly := deniedIn(t, home.root)
		if !slices.Equal(denied, []string{"/h/.ssh", copied}) || slices.Contains(readonly, "/") == write {
			t.Errorf("write=%v: denied %v, readonly %v", write, denied, readonly)
		}
	}
}

func TestOnLinuxCopilotCoversTheFolderOfASignInThatIsReplaced(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the paths are Unix ones")
	}
	user, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(user, ".claude")
	if err := errors.Join(os.MkdirAll(folder, 0o700), os.WriteFile(filepath.Join(folder, ".credentials.json"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	prev := linuxSandboxStarts
	t.Cleanup(func() { linuxSandboxStarts = prev })
	linuxSandboxStarts = func() bool { return true }
	for _, platform := range []string{"linux", "darwin"} {
		d := New(Config{Platform: platform, WorkspaceWrite: true, Hidden: func() (hidden.Files, error) {
			return hidden.Load(func(k string) string { return map[string]string{"HOME": user}[k] }, platform)
		}})
		home := &scopedHome{root: t.TempDir()}
		if err := d.writeSandboxPolicy(home, t.TempDir(), &driver.Engagement{}); err != nil {
			t.Fatal(err)
		}
		denied, _ := deniedIn(t, home.root)
		if want := platform == "linux"; slices.Contains(denied, folder) != want || d.HidesWithMounts() != want {
			t.Errorf("%s: denied %q, mounts %v", platform, denied, d.HidesWithMounts())
		}
	}
}

func TestAskUsesTheSandboxOnlyWhereItCanStart(t *testing.T) {
	prev := linuxSandboxStarts
	t.Cleanup(func() { linuxSandboxStarts = prev })
	for _, tc := range []struct {
		platform string
		starts   bool
		want     bool
	}{{"darwin", false, true}, {"linux", true, true}, {"linux", false, false}, {"windows", false, true}} {
		linuxSandboxStarts = func() bool { return tc.starts }
		d := New(Config{Platform: tc.platform, Hidden: hide("/h/.ssh")})
		args := d.invocationArgs("q", "", nil, "--session-id=x", "", "u", "l")
		if d.HidesFiles() != tc.want || slices.Contains(args, "--sandbox") != tc.want || args[len(args)-1] != "--session-id=x" {
			t.Errorf("%+v: hides %v, args %q", tc, d.HidesFiles(), args)
		}
	}
}

func TestALinuxAskStopsWhenBubblewrapComesBackDuringItsStart(t *testing.T) {
	prev := linuxSandboxStarts
	t.Cleanup(func() { linuxSandboxStarts = prev })
	for back, want := range map[bool]envelope.Status{false: envelope.StatusSuccess, true: envelope.StatusError} {
		asked := 0
		linuxSandboxStarts = func() bool { asked++; return back && asked > 1 }
		r := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
		d := testDriver(t, r)
		d.cfg.Platform, d.cfg.Hidden = "linux", hide()
		env, err := d.Invoke(t.Context(), engagement(), "q")
		if err != nil || env.Status != want || (r.args == nil) != back || asked != 2 {
			t.Errorf("back %v: %s %+v, asked %d times, ran %q, %v", back, env.Status, env.Error, asked, r.args, err)
		}
	}
	linuxSandboxStarts = func() bool { return true }
	r := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
	open := testDriver(t, r)
	open.cfg.Platform = "linux"
	if !open.CanReadProject() {
		t.Error("the sandbox starts, so it can limit reads")
	}
	if env, err := open.Invoke(t.Context(), engagement(), "q"); err != nil || env.Status != envelope.StatusSuccess || r.args == nil {
		t.Errorf("an ask with no limits to hold was refused: %+v, %v", env.Error, err)
	}
}

func TestALinuxAskSaysWhenItHasNoSandbox(t *testing.T) {
	prev := linuxSandboxStarts
	t.Cleanup(func() { linuxSandboxStarts = prev })
	for name, tc := range map[string]struct {
		resume, back, hides bool
		want                int
	}{
		"ask":                       {hides: true, want: 1},
		"follow-up":                 {hides: true, resume: true, want: 1},
		"refused before it started": {hides: true, back: true},
		"nothing asked for one":     {},
	} {
		t.Run(name, func(t *testing.T) {
			asked := 0
			linuxSandboxStarts = func() bool { asked++; return tc.back && asked > 1 }
			var stderr strings.Builder
			d := testDriver(t, &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")})
			d.cfg.Platform, d.cfg.Stderr = "linux", &stderr
			if tc.hides {
				d.cfg.Hidden = hide()
			}
			env, err := d.Invoke(t.Context(), engagement(), "q")
			if tc.resume && err == nil {
				stderr.Reset()
				next := engagement()
				next.Turn, next.Continuation = 1, &driver.EngagementContinuation{Kind: "session", ID: env.Continuation.ID}
				env, err = d.Resume(t.Context(), next, "more")
			}
			if err != nil || (env.Status == envelope.StatusSuccess) == tc.back {
				t.Fatalf("%+v, %v", env, err)
			}
			told := 0
			for _, w := range env.Warnings {
				if w.Code == envelope.WarningCodeNoSandbox && strings.Contains(w.Message, "no sandbox") && strings.Contains(w.Message, "credential files") {
					told++
				}
			}
			if printed := strings.Count(stderr.String(), "peer: warning: "+noSandbox); told != tc.want || printed != tc.want {
				t.Errorf("result says it %d times, screen %d, want %d: %+v %s", told, printed, tc.want, env.Warnings, stderr.String())
			}
		})
	}
}

func TestWindowsAskOpensItsFolderAndCopilotsPackages(t *testing.T) {
	local, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	packages, work := filepath.Join(local, "copilot", "pkg"), filepath.Join(local, "work")
	for _, dir := range []string{packages, work} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	d := New(Config{Platform: "windows", Hidden: hide("/h/.ssh"), Environ: func() []string { return []string{"LOCALAPPDATA=" + local} }})
	home := &scopedHome{root: t.TempDir()}
	if err := d.writeSandboxPolicy(home, "", &driver.Engagement{Workdir: &work}); err != nil {
		t.Fatal(err)
	}
	denied, readonly := deniedIn(t, home.root)
	if !slices.Equal(readonly, []string{work, packages}) || !slices.Equal(denied, []string{"/h/.ssh"}) {
		t.Errorf("readonly %v, denied %v", readonly, denied)
	}
	d.cfg.Environ = func() []string { return []string{"SYSTEMROOT=" + local} }
	home.binDir = filepath.Join(home.root, "bin")
	shell := filepath.Join(local, "System32", "WindowsPowerShell", "v1.0")
	if path, env := d.turnEnv(home, ""); path != home.binDir+string(os.PathListSeparator)+shell || !slices.Contains(env, "PATH="+path) {
		t.Errorf("search has no PowerShell to start rg with: %q", env)
	}
	hire := New(Config{Platform: "windows", WorkspaceWrite: true, Hidden: hide("/h/.ssh")})
	if hire.HidesFiles() || hire.LimitReads() || hire.LimitJobReads() {
		t.Error("a Windows hire claims a limit; its sandbox lets DNS lookups out, so hires stay refused")
	}
	if _, err := hire.buildHireSpawnAt(home, work, "copilot.exe", nil); err == nil {
		t.Error("a Windows hire was given a launch")
	}
	if spawn, err := d.buildHireSpawnAt(home, "", "copilot.exe", []string{"--sandbox"}); err != nil || spawn.path != "copilot.exe" || !slices.Equal(spawn.args, []string{"--sandbox"}) {
		t.Errorf("a Windows ask launch: %+v, %v", spawn, err)
	}
}

func TestLinuxAskRunsInsideBubblewrap(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "bwrap"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	d := New(Config{Platform: "linux", Hidden: hide("/h/.ssh")})
	spawn, err := d.buildHireSpawnAtWithWSLInfo(&scopedHome{root: "/scoped"}, "", "/bin/copilot", []string{"--sandbox"}, wsl.Info{})
	if err != nil {
		t.Skipf("no bwrap lookup on this platform: %v", err)
	}
	for _, want := range []string{"--unshare-pid", "/scoped", "/bin/copilot"} {
		if !slices.Contains(spawn.args, want) {
			t.Errorf("wrapper lacks %s: %q", want, spawn.args)
		}
	}
	if binds := slices.Index(spawn.args, "--bind"); spawn.args[binds+1] != "/scoped" || slices.Contains(spawn.args[binds+1:], "--bind") {
		t.Errorf("an ask may write outside its own home: %q", spawn.args)
	}
}

func TestAskDoesNotStartWithoutAList(t *testing.T) {
	r := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
	d := testDriver(t, r)
	d.cfg.Platform = "darwin"
	d.cfg.Hidden = func() (hidden.Files, error) { return hidden.Files{}, errors.New("bad policy") }
	env, err := d.Invoke(context.Background(), engagement(), "q")
	if err != nil {
		t.Fatal(err)
	}
	if env.Status != envelope.StatusError || r.args != nil {
		t.Fatalf("started: %+v %q", env.Error, r.args)
	}
}
