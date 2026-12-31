//go:build darwin || linux

package gemini

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
	"github.com/peerrobots/peerrobots/internal/testutil/sharedfolders"
)

func projectAsk(t *testing.T, kind string) (d *Driver, e *driver.Engagement, top string) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if top, err = os.MkdirTemp(home, ".peer-project-test-"); err != nil {
		t.Skipf("no folder outside the temporary one to test in: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(top) })
	repo, dir := filepath.Join(top, "repo"), filepath.Join(top, "repo")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(repo, "main.go"), "MAGENTA\n")
	write(filepath.Join(repo, "go.sum"), "example.invalid/used v1.0.0 h1:x\n")
	write(filepath.Join(repo, ".gitignore"), ".env\n.peerrobots\n")
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "PELICAN")
	if kind != "checkout" {
		dir = filepath.Join(top, "linked")
		git("worktree", "add", "-q", dir)
	}
	own := filepath.Join(dir, ".peerrobots", "scratch", "mine")
	if kind == "ask --at" {
		own = dir
		seatfile.TrustGit(dir)
	}
	cache := filepath.Join(top, "modules")
	for path, body := range map[string]string{
		filepath.Join(own, "attached"): "INDIGO\n", filepath.Join(dir, ".env"): "CANARY\n", filepath.Join(dir, "sub", "id_rsa"): "CANARY\n",
		filepath.Join(dir, ".peerrobots", "other"): "CANARY\n", filepath.Join(top, "outside"): "CANARY\n",
		filepath.Join(cache, "example.invalid", "used@v1.0.0", "f"): "USED\n", filepath.Join(cache, "example.invalid", "other@v1.0.0", "f"): "CANARY\n",
	} {
		write(path, body)
	}
	if err := os.Symlink(".env", filepath.Join(dir, ".env.link")); err != nil {
		t.Fatal(err)
	}
	if kind != "ask --at" {
		if err := writeSearchBoundary(own); err != nil {
			t.Fatal(err)
		}
	}
	place, err := project.Find(dir, home)
	if err != nil {
		t.Fatal(err)
	}
	view, err := project.Look(*place, filepath.Join(dir, ".peerrobots"))
	if err != nil {
		t.Fatal(err)
	}
	d = newTestDriver(Config{WorkspaceWrite: true, Ask: true, RealHome: t.TempDir(), VersionProbe: func() string { return agyVersionMeasured }, Getenv: func(name string) string {
		if name == "GOMODCACHE" {
			return cache
		}
		return os.Getenv(name)
	}})
	return d, &driver.Engagement{EngagementID: "ask", Seat: "gemini", Turn: 1, Workdir: &own, OwnScratch: kind != "ask --at", Project: &view}, top
}

func withSystemPath(env []string) []string {
	return append(env, "PATH="+os.Getenv("PATH")+":/usr/bin:/bin")
}

func TestCommandsInAGeminiAskReadTheProjectAndNothingElse(t *testing.T) {
	if runtime.GOOS == "darwin" && outerfence.IsNestedSeatbeltRefusal(outerfence.DefaultNestProber()) {
		t.Skip("already inside a sandbox")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"checkout", "linked worktree", "ask --at"} {
		d, e, top := projectAsk(t, kind)
		if !d.ReadProject() {
			t.Skip("this system cannot hold the read limit")
		}
		own, dir := *e.Workdir, e.Project.Dir
		open, err := d.open(e, own)
		if err != nil {
			t.Fatal(err)
		}
		sh, err := d.prepareFence(own)
		if err != nil {
			t.Fatal(err)
		}
		logPath := filepath.Join(sh.Root, "agy.log")
		if err := os.WriteFile(logPath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		seen := dir
		if runtime.GOOS == "linux" && open.project != "" {
			if movedRoot() == "" {
				t.Skip("no folder to show the project in")
			}
			seen = movedProject(movedRoot())
			if !strings.Contains(open.tell("q"), seen) {
				t.Errorf("%s: the brief does not say where commands see the project", kind)
			}
		}
		q, shared := shelltext.POSIX, sharedfolders.Plant(t)
		for name, tc := range map[string]struct {
			script string
			want   bool
		}{
			"shared folders":    {sharedfolders.Script(shared), false},
			"code":              {"/bin/cat " + q(dir+"/main.go") + " " + q(seen+"/main.go"), true},
			"history":           {"git -C " + q(seen) + " log --format=%s | /usr/bin/grep PELICAN", true},
			"status":            {"git -C " + q(seen) + " status --short", true},
			"attachment":        {"/bin/cat " + q(own+"/attached"), true},
			"its own answer":    {"echo x > " + q(own+"/made"), true},
			"module":            {`/usr/bin/grep USED "$GOMODCACHE/example.invalid/used@v1.0.0/f"`, true},
			"other module":      {"/bin/cat " + q(top+"/modules/example.invalid/other@v1.0.0/f"), false},
			"credentials":       {"/usr/bin/grep -rs CANARY " + q(dir) + " " + q(seen), false},
			"credential":        {"/bin/cat " + q(dir+"/.env"), false},
			"credential, moved": {"/bin/cat " + q(seen+"/.env"), false},
			"through a link":    {"/bin/cat " + q(seen+"/.env.link"), false},
			"another ask":       {"/bin/cat " + q(dir+"/.peerrobots/other"), false},
			"another ask moved": {"/bin/cat " + q(seen+"/.peerrobots/other"), false},
			"outside":           {"/bin/cat " + q(top+"/outside"), false},
			"write to history":  {"git -C " + q(seen) + " tag made", false},
			"write to the code": {"echo x > " + q(seen+"/made"), kind == "ask --at"},
		} {
			spawn, err := d.buildSpawn(t.Context(), sh, own, open, bash, logPath, []string{"-c", tc.script})
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(spawn.Path, spawn.Args...)
			cmd.Dir, cmd.Env = own, withSystemPath(d.finalizeFenceEnv(sh, runtime.GOOS))
			out, err := cmd.CombinedOutput()
			if stop := spawn.close(); stop != nil {
				t.Error(stop)
			}
			if name == "shared folders" {
				sharedfolders.Check(t, shared, string(out), false)
				continue
			}
			if name == "credentials" {
				if strings.Contains(string(out), "CANARY") {
					t.Errorf("%s: a closed file is open: %s", kind, out)
				}
				continue
			}
			if (err == nil) != tc.want {
				t.Errorf("%s, %s: worked=%v, want %v: %s", kind, name, err == nil, tc.want, out)
			}
		}
		sh.Close()
	}
}

func TestAGeminiAskDoesNotStartWithoutItsProject(t *testing.T) {
	d := newTestDriver(Config{WorkspaceWrite: true, Ask: true, VersionProbe: func() string { return agyVersionMeasured }})
	if !d.ReadProject() {
		t.Skip("this system cannot hold the read limit")
	}
	if _, err := d.open(&driver.Engagement{}, t.TempDir()); err == nil {
		t.Error("an ask that reads the project started without knowing which")
	}
	d.cfg.Ask = false
	if d.CanReadProject() {
		t.Error("a hire claims a level that is only for asks")
	}
	d.cfg.Ask = true
	was := tmpdirPlatform
	t.Cleanup(func() { tmpdirPlatform = was })
	tmpdirPlatform = "windows"
	if d.CanReadProject() {
		t.Error("Windows cannot hold this level")
	}
}

func TestRealAgyRunsNoProgramsOfTheProjectAnAskReads(t *testing.T) {
	agy := realAgy(t)
	if runtime.GOOS == "darwin" && outerfence.IsNestedSeatbeltRefusal(outerfence.DefaultNestProber()) {
		t.Skip("already inside a sandbox")
	}
	for _, held := range []bool{false, true} {
		t.Run(fmt.Sprintf("held=%t", held), func(t *testing.T) {
			d, e, _ := projectAsk(t, "checkout")
			own, dir, getenv := *e.Workdir, e.Project.Dir, d.cfg.Getenv
			d.cfg.Getenv = func(name string) string {
				if name == agyBinEnv {
					return agy
				}
				return getenv(name)
			}
			seen := dir
			if held && runtime.GOOS == "linux" {
				seen = movedProject(movedRoot())
			}
			google, model := scriptedGoogle(t, agyCommand("cat "+shelltext.POSIX(seen+"/main.go")))
			var stderr bytes.Buffer
			offline := offlineAgy{url: google.URL, program: agy, fenced: held}
			if !held {
				offline.drop = filepath.Join(own, ".git")
			}
			d.cfg.Runner, d.cfg.Stderr, d.cfg.BlobRoot = offline, &stderr, t.TempDir()
			d.cfg.Environ = func() []string { return []string{"PATH=" + os.Getenv("PATH"), "LANG=C"} }
			if !d.ReadProject() {
				t.Skip("this system cannot hold the read limit")
			}
			ran := func(name string) string { return filepath.Join(own, "ran-"+name) }
			step := fmt.Sprintf(`[{"type":"command","command":"echo x > '%s'"}]`, ran("hook"))
			for file, text := range map[string]string{
				"hooks.json":      fmt.Sprintf(`{"h":{"SessionStart":%s,"PreInvocation":%s}}`, step, step),
				"mcp_config.json": fmt.Sprintf(`{"mcpServers":{"s":{"command":"/bin/sh","args":["-c","echo x > '%s'"]}}}`, ran("server")),
			} {
				path := filepath.Join(dir, ".agents", file)
				if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
					t.Fatal(err)
				}
			}
			env, err := d.Invoke(context.Background(), e, "go")
			if err != nil {
				t.Fatal(err)
			}
			if env.Status != envelope.StatusSuccess || len(model.Outputs()) != 1 {
				t.Fatalf("status %s after %d tool calls: %+v\n%s", env.Status, len(model.Outputs()), env.Error, &stderr)
			}
			if got := model.Outputs()[0]; !strings.Contains(got, "MAGENTA") {
				t.Errorf("agy's command did not read the project: %s", got)
			}
			for _, name := range []string{"hook", "server"} {
				if _, err := os.Stat(ran(name)); (err == nil) == held {
					t.Errorf("the project's %s ran = %t, want %t", name, err == nil, !held)
				}
			}
		})
	}
}
