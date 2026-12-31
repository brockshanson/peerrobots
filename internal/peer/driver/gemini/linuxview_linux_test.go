package gemini

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

func viewFixture(t *testing.T) (d *Driver, sh *scopedHome, work, outside, logPath string) {
	t.Helper()
	if !canLimitView("linux") {
		t.Skip("bubblewrap cannot start here, or agy's version was not measured")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	top, err := os.MkdirTemp(home, ".peer-view-test-")
	if err != nil {
		t.Skipf("no folder outside /tmp to test in: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(top) })
	repo, planted := filepath.Join(top, "repo"), filepath.Join(top, "home")
	work, outside = filepath.Join(top, "work"), filepath.Join(top, "outside.txt")
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cache := filepath.Join(top, "modules")
	write(outside, "CANARY\n")
	write(filepath.Join(planted, filepath.FromSlash(oauthTokenRelPath)), "TOKEN\n")
	write(filepath.Join(cache, "example.invalid", "used@v1.0.0", "f"), "USED\n")
	write(filepath.Join(cache, "example.invalid", "other@v1.0.0", "f"), "CANARY\n")
	write(filepath.Join(repo, "go.sum"), "example.invalid/used v1.0.0 h1:x\n")
	write(filepath.Join(repo, "private.txt"), "CANARY\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "go.sum"}, {"commit", "-qm", "start"}, {"worktree", "add", "-q", work}} {
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	seatfile.TrustGit(work)
	tools := filepath.Join(top, "tools", "node")
	write(filepath.Join(tools, "README"), "README\n")
	write(filepath.Join(tools, "etc", "npmrc"), "_authToken=CANARY\n")
	write(filepath.Join(tools, "bin", "node"), "")
	if err := os.Chmod(filepath.Join(tools, "bin", "node"), 0o700); err != nil {
		t.Fatal(err)
	}
	getenv := func(name string) string {
		switch name {
		case "GOMODCACHE":
			return cache
		case "PATH":
			return filepath.Join(tools, "bin") + ":" + os.Getenv("PATH")
		}
		return os.Getenv(name)
	}
	d = newTestDriver(Config{WorkspaceWrite: true, Getenv: getenv, VersionProbe: func() string { return agyVersionMeasuredLinux }})
	if !d.LimitJobReads() || !d.viewLimit || d.jobFence || !d.cfg.WorkspaceWrite {
		t.Fatal("a Linux hire must take the view and keep its writes")
	}
	sh, err = newScopedHomeForVersion(fenceWorkspaceWrite, planted, work, agyVersionMeasuredLinux)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sh.Close() })
	files, err := hidden.Load(getenv, "linux")
	if err != nil {
		t.Fatal(err)
	}
	if sh.hidden, err = files.Rules(""); err != nil {
		t.Fatal(err)
	}
	logPath = filepath.Join(sh.Root, "agy.log")
	write(logPath, "")
	return d, sh, work, outside, logPath
}

func TestAnAskStopsWhenBubblewrapComesBackDuringItsStart(t *testing.T) {
	was, masks := bwrapLookPath, linuxSocketMasksFn
	t.Cleanup(func() { bwrapLookPath, linuxSocketMasksFn = was, masks })
	linuxSocketMasksFn = func() []string { return nil }
	for _, back := range []bool{false, true} {
		for _, turn := range []int{1, 2} {
			bwrapLookPath = func() (string, error) { return "", exec.ErrNotFound }
			fr := &fakeRunner{stdout: []byte(`{"status":"SUCCESS","response":"ok","conversation_id":"c1","num_turns":1}`)}
			d := newTestDriver(Config{Runner: fr, BlobRoot: t.TempDir(), Stderr: io.Discard, RealHome: t.TempDir()})
			d.spawnEnvFinalizer = func(_ driver.SeatID, env []string) ([]string, error) {
				if back {
					bwrapLookPath = func() (string, error) { return "/usr/bin/bwrap", nil }
				}
				return env, nil
			}
			run, e := d.Invoke, &driver.Engagement{EngagementID: "e1", Turn: 1, OwnScratch: true}
			if turn == 2 {
				run, e = d.Resume, resumeEngagement()
				e.OwnScratch = true
			}
			work := t.TempDir()
			e.Workdir = &work
			env, err := run(t.Context(), e, "q")
			if err != nil || (fr.gotArgs == nil) != back || back && (env.Error == nil || !strings.Contains(env.Error.Message, outerfence.ErrBwrapBack.Error())) {
				t.Errorf("back %v, turn %d: ran %q, %+v %v", back, turn, fr.gotArgs, env.Error, err)
			}
		}
	}
}

func TestTheLinuxViewHoldsOnlyTheJob(t *testing.T) {
	d, sh, work, outside, logPath := viewFixture(t)
	repo := filepath.Join(filepath.Dir(work), "repo")
	q := shelltext.POSIX
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		script string
		want   bool
	}{
		"write here":         {"echo x > made && cat made", true},
		"git":                {"git log --oneline && git status --short", true},
		"git is read-only":   {"echo x >> \"$(git rev-parse --git-common-dir)/config\"", false},
		"pointer read-only":  {"echo x > .git", false},
		"module of the job":  {`grep USED "$GOMODCACHE/example.invalid/used@v1.0.0/f"`, true},
		"sign-in file":       {"echo NEW > \"" + filepath.Join(sh.Root, filepath.FromSlash(oauthTokenRelPath)) + "\"", true},
		"outside file":       {"cat " + q(outside), false},
		"tool folder":        {"cat " + q(filepath.Dir(work)+"/tools/node/README"), true},
		"token beside node":  {"grep . " + q(filepath.Dir(work)+"/tools/node/etc/npmrc"), false},
		"main checkout":      {"cat " + q(repo+"/private.txt"), false},
		"another module":     {`find / -path '*other@v1.0.0*' 2>/dev/null | grep .`, false},
		"through /proc":      {"cat " + q("/proc/1/root"+outside), false},
		"write at the root":  {"echo x > /made", false},
		"names resolve":      {"cat /etc/resolv.conf", true},
		"write system files": {"echo x > /usr/local/made", false},
	} {
		sp, err := d.buildViewSpawn(sh, work, openWork(t, d, work), bash, logPath, []string{"-c", tc.script})
		if err != nil {
			t.Fatal(err)
		}
		if v := verifyView(sp); !v.Verified {
			t.Fatalf("%s: %s", name, v.Reason)
		}
		cmd := exec.Command(sp.Path, sp.Args...)
		cmd.Dir, cmd.Env = work, withSystemPath(append(os.Environ(), sh.jobEnv()...))
		out, err := cmd.CombinedOutput()
		if (err == nil) != tc.want {
			t.Errorf("%s: worked=%v, want %v: %s", name, err == nil, tc.want, out)
		}
	}
	if linuxWSLInfo().InteropPresent {
		exe := filepath.Join(work, "whoami.exe")
		body, err := os.ReadFile("/mnt/c/Windows/System32/whoami.exe")
		if err != nil || os.WriteFile(exe, body, 0o700) != nil {
			t.Fatalf("no Windows program to try: %v", err)
		}
		if out, err := exec.Command(exe).CombinedOutput(); err != nil {
			t.Fatalf("control: %v %s", err, out)
		}
		for name, script := range map[string]string{
			"with its socket name": exe,
			"without":              "unset WSL_INTEROP; " + exe,
			"Windows drives":       "ls /mnt/c/Windows",
			"interop sockets":      "ls /run/WSL",
		} {
			sp, err := d.buildViewSpawn(sh, work, openWork(t, d, work), bash, logPath, []string{"-c", script})
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(sp.Path, sp.Args...)
			cmd.Dir, cmd.Env = work, withSystemPath(append(os.Environ(), sh.jobEnv()...))
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Errorf("%s: the job reached Windows: %s", name, out)
			}
			t.Logf("%s: %v %s", name, err, out)
		}
	}
	for _, path := range []string{outside, repo + "/private.txt"} {
		args := append(outerfence.LinuxBwrapArgv(nil, nil, bash), "-c", "cat "+shelltext.POSIX(path))
		if out, err := exec.Command("bwrap", args...).CombinedOutput(); err != nil || !strings.Contains(string(out), "CANARY") {
			t.Errorf("control: without the view %s must open: %v %s", path, err, out)
		}
	}
}

func TestAProgramAJobLeavesRunningEndsWithTheLinuxView(t *testing.T) {
	d, sh, work, outside, logPath := viewFixture(t)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	script := `setsid bash -c 'while :; do cat "` + outside + `" >> left-outside 2>/dev/null; echo x >> left-beat || exit; sleep 0.05; done' >/dev/null 2>&1 </dev/null &
until [ -s left-beat ]; do sleep 0.05; done`
	sp, err := d.buildViewSpawn(sh, work, openWork(t, d, work), bash, logPath, []string{"-c", script})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(sp.Path, sp.Args...)
	cmd.Dir, cmd.Env = work, withSystemPath(append(os.Environ(), sh.jobEnv()...))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	beats := func() int {
		raw, err := os.ReadFile(filepath.Join(work, "left-beat"))
		if err != nil {
			t.Fatal(err)
		}
		return len(raw)
	}
	time.Sleep(200 * time.Millisecond)
	before := beats()
	time.Sleep(500 * time.Millisecond)
	if after := beats(); after != before {
		t.Errorf("a program outlived the job: %d then %d", before, after)
	}
	if out, err := os.ReadFile(filepath.Join(work, "left-outside")); err != nil || len(out) != 0 {
		t.Errorf("a program left running read outside the job's folder: %q %v", out, err)
	}
}

func TestALinuxViewThatChangedStopsTheLaunch(t *testing.T) {
	d, sh, work, outside, logPath := viewFixture(t)
	bash, _ := exec.LookPath("bash")
	good, err := d.buildViewSpawn(sh, work, openWork(t, d, work), bash, logPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*outerSpawn){
		"extra mount":   func(s *outerSpawn) { s.Args = append([]string{"--bind", outside, outside}, s.Args...) },
		"other program": func(s *outerSpawn) { s.Path = "/bin/bwrap-other" },
		"whole disk": func(s *outerSpawn) {
			s.view.ReadOnly = append(slices.Clone(s.view.ReadOnly), "/")
			s.Args = outerfence.LinuxViewArgv(s.view, s.program)
		},
	} {
		sp := good
		if edit(&sp); verifyView(sp).Verified {
			t.Errorf("%s was accepted", name)
		}
	}
	args := d.fenceArgsFor(fenceWorkspaceWrite, work, sh.AgentID)
	if _, v := d.finalizeFence(args, fenceWorkspaceWrite, sh, work, outerSpawn{}); v.Verified || !v.HardRefuse {
		t.Errorf("a limited launch without the view was allowed: %+v", v)
	}
	p, err := d.Fence(jobRequest)
	if err != nil || p[fence.SlatFS].Mode != "worktree" || !strings.Contains(*p[fence.SlatFS].Detail, viewReadScope) {
		t.Errorf("the record does not name the view: %v %+v", err, p[fence.SlatFS])
	}
}

var jobRequest = fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}

func openWork(t *testing.T, d *Driver, work string) opened {
	t.Helper()
	o, err := d.open(&driver.Engagement{BaseCommit: "HEAD"}, work)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestTheQuickCheckNeedsTheWholeLinuxView(t *testing.T) {
	d, sh, work, outside, logPath := viewFixture(t)
	d.cfg.RealHome = filepath.Dir(work)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	good, err := d.buildSpawn(t.Context(), sh, work, openWork(t, d, work), bash, logPath, nil)
	if err != nil {
		t.Fatalf("a whole view: %v", err)
	}
	state := filepath.Join(filepath.Dir(outside), ".local")
	if _, err := os.Stat(state); err != nil {
		t.Fatalf("the check used another results folder: %v", err)
	}
	for name, c := range map[string]struct {
		mount []string
		want  string
	}{
		"a folder too many to read":  {[]string{"--ro-bind", state, state}, "a read outside the job's folder was not stopped"},
		"a folder too many to write": {[]string{"--bind", state, state}, "was not stopped"},
		"other programs":             {[]string{"--ro-bind", "/proc", "/proc"}, "a look at its own process is allowed, but it did not work"},
		"a read-only job folder":     {[]string{"--ro-bind", work, work}, "a write in the job's folder is allowed, but it did not work"},
	} {
		broken := good
		end := slices.Index(broken.Args, "--")
		broken.Args = slices.Insert(slices.Clone(broken.Args), end-2, c.mount...)
		if err := d.quickCheckLinux(t.Context(), broken, sh, work, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTheQuickCheckCoversTheLinuxWrapperWithoutAReadLimit(t *testing.T) {
	d, sh, work, _, logPath := viewFixture(t)
	d.cfg.RealHome, d.viewLimit = filepath.Dir(work), false
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	spawn, err := d.buildSpawn(t.Context(), sh, work, openWork(t, d, work), bash, logPath, nil)
	if err != nil || spawn.wrapper != outerWrapperLinuxBwrap {
		t.Fatalf("wrapper %v: %v", spawn.wrapper, err)
	}
	locked := t.TempDir()
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	home := d.cfg.RealHome
	d.cfg.RealHome = locked
	if err := d.quickCheckLinux(t.Context(), spawn, sh, work, nil); err != nil {
		t.Errorf("with a home folder that cannot be written: %v", err)
	}
	d.cfg.RealHome = home
	spawn.Args = slices.Insert(slices.Clone(spawn.Args), slices.Index(spawn.Args, "--"), "--ro-bind", "/proc", "/proc")
	if err := d.quickCheckLinux(t.Context(), spawn, sh, work, nil); err == nil || !strings.Contains(err.Error(), "a look at its own process is allowed, but it did not work") {
		t.Errorf("with this system's list of programs: %v", err)
	}
}

func TestASavedLinuxCheckCoversOnlyTheSameFence(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	keyOf := func(change func(*Driver, *scopedHome)) (key selfcheck.Key) {
		d, sh, work, _, logPath := viewFixture(t)
		sum, asked := strings.Repeat("a", 64), 0
		d.cfg.RealHome, d.lastSeatIdentity.SHA256 = filepath.Dir(work), &sum
		d.cfg.checkJob = func(_ context.Context, _ *Driver, _ *selfcheck.Store, k selfcheck.Key, path string) error {
			if asked++; path != bash {
				t.Errorf("the check got %q", path)
			}
			key = k
			return nil
		}
		change(d, sh)
		if _, err := d.buildSpawn(t.Context(), sh, work, openWork(t, d, work), bash, logPath, nil); err != nil {
			t.Fatal(err)
		}
		if asked != 1 {
			t.Errorf("the full check was asked for %d times", asked)
		}
		d.cfg.checkJob = func(context.Context, *Driver, *selfcheck.Store, selfcheck.Key, string) error {
			return errors.New("no fence")
		}
		if _, err := d.buildSpawn(t.Context(), sh, work, openWork(t, d, work), bash, logPath, nil); err == nil || !strings.Contains(err.Error(), "no fence") {
			t.Errorf("a failed check started the job: %v", err)
		}
		one, other := outerSpawn{Path: bash, wrapper: outerWrapperLinuxView}, outerSpawn{Path: bash, wrapper: outerWrapperLinuxBwrap}
		launch := d.linuxKey(sh, one, work).Launch
		if launch == "" || d.linuxKey(sh, other, work).Launch == launch {
			t.Error("two kinds of wrapper share a check")
		}
		d.sites = append(d.sites, "another.example.com")
		if d.linuxKey(sh, one, work).Launch == launch {
			t.Error("two lists of named sites share a check")
		}
		return key
	}
	plain := keyOf(func(*Driver, *scopedHome) {})
	if plain.Launch == "" || keyOf(func(*Driver, *scopedHome) {}).Launch != plain.Launch {
		t.Error("two equal jobs do not share a check")
	}
	for name, change := range map[string]func(*Driver, *scopedHome){
		"named sites":   func(d *Driver, _ *scopedHome) { d.sites = []string{"example.com"} },
		"no read limit": func(d *Driver, _ *scopedHome) { d.viewLimit = false },
		"web search": func(d *Driver, sh *scopedHome) {
			if err := sh.offerWebSearch(true); err != nil {
				t.Fatal(err)
			}
		},
	} {
		if keyOf(change).Launch == plain.Launch {
			t.Errorf("a job with %s shares the check of one without", name)
		}
	}
	if job := keyOf(func(d *Driver, _ *scopedHome) { d.cfg.Ask = true }).Job; job != selfcheck.Ask || plain.Job != selfcheck.Hire {
		t.Errorf("jobs named %q and %q", job, plain.Job)
	}
}
