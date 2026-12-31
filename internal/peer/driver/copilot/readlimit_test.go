package copilot

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/project"
)

func TestALimitedTurnOpensOnlyTheJobAndItsTools(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the programs are Unix ones")
	}
	prev := linuxSandboxStarts
	t.Cleanup(func() { linuxSandboxStarts = prev })
	linuxSandboxStarts = func() bool { return true }
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	install := t.TempDir()
	if err := os.Mkdir(filepath.Join(install, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(install, "bin", "go"), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	install, _ = filepath.EvalSymlinks(install)
	environ := func() []string { return []string{"HOME=" + t.TempDir(), "PATH=" + filepath.Join(install, "bin")} }
	for _, platform := range []string{"darwin", "linux"} {
		ask := New(Config{Platform: platform, Environ: environ})
		if ask.sandboxed() || !ask.LimitReads() || !ask.sandboxed() || ask.LimitJobReads() {
			t.Fatalf("%s: an ask without hidden files must get the sandbox only from the limit", platform)
		}
		home, want := scopedHomeIn(t.TempDir()), []string{work}
		if platform == "linux" {
			want = append(want, home.toolDir)
		}
		if err := ask.writeSandboxPolicy(home, "", &driver.Engagement{}); err == nil {
			t.Errorf("%s: a limited ask with no folder was accepted", platform)
		}
		if err := ask.writeSandboxPolicy(home, "", &driver.Engagement{Workdir: &work}); err != nil {
			t.Fatal(err)
		}
		if _, readonly := deniedIn(t, home.root); !slices.Equal(readonly, want) {
			t.Errorf("%s: a limited ask opens %v, want only %v", platform, readonly, want)
		}
		hire := New(Config{Platform: platform, WorkspaceWrite: true, Environ: environ})
		if !hire.LimitJobReads() {
			t.Fatalf("%s: a hire cannot be limited", platform)
		}
		home = &scopedHome{root: t.TempDir()}
		if err := hire.writeSandboxPolicy(home, work, &driver.Engagement{}); err != nil {
			t.Fatal(err)
		}
		denied, readonly := deniedIn(t, home.root)
		if !slices.Contains(readonly, install) || slices.Contains(readonly, "/") {
			t.Errorf("%s: a hire opens %v, want go's folder %s and not everything", platform, readonly, install)
		}
		if !slices.Equal(denied, sharedSettings(platform)) {
			t.Errorf("%s: denied %v, want this machine's shared settings", platform, denied)
		}
	}
	if (&Driver{cfg: Config{Platform: "freebsd"}}).LimitReads() {
		t.Error("a limit nobody measured was accepted")
	}
}

func TestAnAskThatReadsTheProjectClosesWhatIsAroundItsOwnFolder(t *testing.T) {
	prev := linuxSandboxStarts
	t.Cleanup(func() { linuxSandboxStarts = prev })
	linuxSandboxStarts = func() bool { return true }
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	in := func(rel string) string { return filepath.Join(dir, filepath.FromSlash(rel)) }
	for _, d := range []string{"src", ".peerrobots/scratch/mine", ".peerrobots/scratch/mine2", ".peerrobots/registry"} {
		if err := os.MkdirAll(in(d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	own := in(".peerrobots/scratch/mine")
	view := &project.View{Place: project.Place{Dir: dir}, Hide: []string{in(".env"), in(".peerrobots")}}
	for _, platform := range []string{"darwin", "linux"} {
		d := New(Config{Platform: platform, Environ: func() []string { return nil }})
		if !d.ReadProject() || d.ReadsOnlyOwnFolder() {
			t.Fatalf("%s: an ask cannot read the project", platform)
		}
		home := scopedHomeIn(t.TempDir())
		if err := d.writeSandboxPolicy(home, "", &driver.Engagement{Workdir: &own}); err == nil {
			t.Errorf("%s: an ask started without its project", platform)
		}
		if err := d.writeSandboxPolicy(home, "", &driver.Engagement{Workdir: &own, Project: view}); err != nil {
			t.Fatal(err)
		}
		denied, readonly := deniedIn(t, home.root)
		want := []string{in(".env"), in(".peerrobots/registry"), in(".peerrobots/scratch/mine2")}
		opened := []string{own, dir}
		if platform == "linux" {
			opened = append(opened, home.toolDir)
		}
		if !slices.Equal(readonly, opened) || !slices.Equal(denied, append(want, sharedSettings(platform)...)) {
			t.Errorf("%s: readonly %v, denied %v", platform, readonly, denied)
		}
		d.ResetLimits()
		if d.projectReads || d.limitReads {
			t.Errorf("%s: a reset kept the limit", platform)
		}
	}
	if New(Config{Platform: "darwin", WorkspaceWrite: true}).ReadProject() || New(Config{Platform: "windows"}).ReadProject() || !New(Config{Platform: "windows"}).ReadsOnlyOwnFolder() {
		t.Error("a hire or a Windows ask claims the project level")
	}
}

func scopedHomeIn(root string) *scopedHome {
	return &scopedHome{root: root, binDir: filepath.Join(root, "bin"), toolDir: filepath.Join(root, "toolchain")}
}

func TestSearchOnLinuxFindsAShellAndNothingElse(t *testing.T) {
	prev := linuxSandboxStarts
	t.Cleanup(func() { linuxSandboxStarts = prev })
	linuxSandboxStarts = func() bool { return true }
	d := New(Config{Platform: "linux", Environ: func() []string { return nil }})
	home, work := scopedHomeIn(t.TempDir()), t.TempDir()
	if path, _ := d.turnEnv(home, ""); path != home.binDir {
		t.Errorf("an ask without a sandbox was given %q", path)
	}
	d.LimitReads()
	for turn := range 2 {
		if err := d.writeSandboxPolicy(home, "", &driver.Engagement{Workdir: &work}); err != nil {
			t.Fatalf("turn %d: %v", turn+1, err)
		}
	}
	if path, _ := d.turnEnv(home, ""); path != home.binDir+string(os.PathListSeparator)+home.toolDir {
		t.Errorf("path %q", path)
	}
	if _, readonly := deniedIn(t, home.root); !slices.Contains(readonly, home.toolDir) {
		t.Errorf("the sandbox does not open the folder with the shell: %v", readonly)
	}
	entries, err := os.ReadDir(home.toolDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "sh" {
		t.Errorf("the folder on the path holds %v, %v", entries, err)
	}
	if target, err := os.Readlink(filepath.Join(home.toolDir, "sh")); err != nil || target != "/bin/sh" {
		t.Errorf("sh is %q, %v", target, err)
	}
}

func TestALimitedAskGetsATemporaryFolderOfItsOwn(t *testing.T) {
	d := New(Config{Platform: "darwin", Environ: func() []string { return []string{"TMPDIR=/user/tmp"} }})
	d.LimitReads()
	home, work := &scopedHome{root: t.TempDir()}, t.TempDir()
	if err := d.writeSandboxPolicy(home, "", &driver.Engagement{Workdir: &work}); err != nil {
		t.Fatal(err)
	}
	if _, env := d.turnEnv(home, ""); !slices.Contains(env, "TMPDIR="+home.tmpDir()) || slices.Contains(env, "TMPDIR=/user/tmp") {
		t.Errorf("the ask was given the user's temporary folder: %v", env)
	}
	if info, err := os.Stat(home.tmpDir()); err != nil || !info.IsDir() {
		t.Errorf("the ask has no temporary folder: %v", err)
	}
}

func TestCopilotIsToldWhereTheProjectIs(t *testing.T) {
	t.Run("the default", func(t *testing.T) { copilotIsTold(t, (*Driver).ReadProject) })
	t.Run("read: anything", func(t *testing.T) { copilotIsTold(t, (*Driver).OpenProject) })
	if New(Config{Platform: "darwin", WorkspaceWrite: true}).OpenProject() || New(Config{Platform: "windows"}).OpenProject() {
		t.Error("a hire or a Windows ask opens a project")
	}
}

func copilotIsTold(t *testing.T, open func(*Driver) bool) {
	r := &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
	d := testDriver(t, r)
	d.cfg.Platform = "darwin"
	if err := os.MkdirAll(filepath.Join(d.cfg.RealHome, "Library", "Keychains"), 0o700); err != nil {
		t.Fatal(err)
	}
	if !open(d) {
		t.Fatal("the project was refused")
	}
	e, work := engagement(), t.TempDir()
	e.Workdir, e.Project = &work, &project.View{Place: project.Place{Dir: t.TempDir()}}
	if env, err := d.Invoke(context.Background(), e, "reply OK"); err != nil || env.Error != nil {
		t.Fatalf("%v %+v", err, env.Error)
	}
	if !slices.Contains(r.args, "--add-dir="+e.Project.Dir) {
		t.Errorf("its search tool refuses the project: %q", r.args)
	}
}

func TestOnlyAHireLetsCopilotAddTheFolderItStartsIn(t *testing.T) {
	for _, write := range []bool{false, true} {
		raw, err := sandboxSettings("/scoped", offline, write, false, nil)
		if err != nil || strings.Contains(string(raw), `"addCurrentWorkingDirectory":true`) != write {
			t.Errorf("write=%v: Copilot opens the whole checkout around that folder: %s %v", write, raw, err)
		}
	}
}

func TestALimitedTurnTellsGitToSkipTheSystemConfig(t *testing.T) {
	home := &scopedHome{root: "/scoped", binDir: "/scoped/bin", toolDir: "/scoped/toolchain", cacheDir: "/scoped/cache"}
	for _, hire := range []bool{false, true} {
		for _, limited := range []bool{false, true} {
			d := New(Config{Platform: "darwin", WorkspaceWrite: hire, Environ: func() []string { return []string{"GIT_CONFIG_NOSYSTEM=0"} }})
			d.limitReads = limited
			path, env := d.turnEnv(home, "/work")
			var got []string
			for _, kv := range env {
				if strings.HasPrefix(kv, "GIT_") {
					got = append(got, kv)
				}
			}
			if limited != slices.Equal(got, []string{"GIT_CONFIG_NOSYSTEM=1"}) || !limited && got != nil {
				t.Errorf("hire=%v limited=%v: %v", hire, limited, got)
			}
			if v := verifySpawnEnvForPlatform(env, home.root, path, hire, "/work", "darwin"); !v.OK {
				t.Errorf("hire=%v limited=%v: %s", hire, limited, v.Reason)
			}
		}
	}
}

func TestSharedSettingsKeepTheCertificatesOpen(t *testing.T) {
	if got := sharedSettings("linux"); got != nil {
		t.Errorf("linux: %v", got)
	}
	got := sharedSettings("darwin")
	for _, p := range got {
		if strings.HasPrefix(p, "/opt/homebrew/etc/openssl@") || p == "/opt/homebrew/etc" || p == "/opt/homebrew/etc/ca-certificates" {
			t.Errorf("%s is refused, and Homebrew's node needs what it holds", p)
		}
	}
	if _, err := os.Stat("/Library/Application Support"); err == nil && !slices.Contains(got, "/Library/Application Support") {
		t.Errorf("shared app settings stay open: %v", got)
	}
}

func TestAHireFindsItsGoModules(t *testing.T) {
	modules, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := &scopedHome{root: "/scoped", binDir: "/scoped/bin", toolDir: "/scoped/toolchain", cacheDir: "/scoped/cache"}
	base := []string{"GOMODCACHE=" + modules, "GOCACHE=/elsewhere"}
	env := hireSpawnEnv(base, home, "/work")
	if !slices.Contains(env, "GOMODCACHE="+modules) || slices.Contains(env, "GOCACHE=/elsewhere") {
		t.Errorf("hire environment %q", env)
	}
	for _, kv := range spawnEnv(base, "/scoped", "/scoped/bin") {
		if strings.HasPrefix(kv, "GO") {
			t.Errorf("an ask was given %s", kv)
		}
	}
	raw, err := sandboxSettings("/scoped", offline, false, false, nil)
	if err != nil || !strings.Contains(string(raw), `"allowDevToolAccess":false`) {
		t.Errorf("Copilot still opens tool folders on its own: %s %v", raw, err)
	}
}

func TestAHireLoadsNoCompiledCodeThatACommandCouldWrite(t *testing.T) {
	home := &scopedHome{root: "/scoped", binDir: "/scoped/bin", toolDir: "/scoped/toolchain", cacheDir: "/scoped/cache"}
	var got []string
	for _, kv := range hireSpawnEnv([]string{"NODE_DISABLE_COMPILE_CACHE=", "NODE_COMPILE_CACHE=/work/cache"}, home, "/work") {
		if strings.Contains(kv, "COMPILE_CACHE") {
			got = append(got, kv)
		}
	}
	if !slices.Equal(got, []string{"NODE_DISABLE_COMPILE_CACHE=1"}) {
		t.Errorf("compiled-code cache settings: %q", got)
	}
}
