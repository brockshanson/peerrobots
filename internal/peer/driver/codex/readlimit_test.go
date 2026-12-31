package codex

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

func TestEveryLimitedTurnOpensOnlyTheJobAndItsTools(t *testing.T) {
	root, err := jobplaces.Resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mkdir := func(parts ...string) string {
		t.Helper()
		dir := filepath.Join(append([]string{root}, parts...)...)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	work, home, arg0 := mkdir("work"), mkdir("home"), mkdir("codex", "tmp", "arg0")
	hiddenTools := mkdir("tools", "node", "bin")
	repo := mkdir("repo")
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "x"}, {"worktree", "add", "-q", work}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	seatfile.TrustGit(work)
	if err := os.WriteFile(filepath.Join(hiddenTools, "node"), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"HOME": home, "USERPROFILE": home, "PATH": hiddenTools, "ProgramData": mkdir("shared")}
	files := func() (hidden.Files, error) {
		return hidden.Files{Paths: []string{filepath.Join(root, "tools")}}, nil
	}
	thread := "t1"
	turn := func(platform, verb string, resume bool, workdir *string) (*fakeRunner, *Driver, *envelope.Envelope) {
		t.Helper()
		fr := &fakeRunner{}
		d := New(Config{Runner: fr, BlobRoot: t.TempDir(), WorkspaceWrite: verb != "read-only ask", Hidden: files, CodexHome: filepath.Join(root, "codex"), Getenv: func(k string) string { return env[k] }})
		d.platform = platform
		limited := d.LimitReads()
		if verb == "hire" {
			limited = d.LimitJobReads()
		}
		if !limited {
			t.Fatalf("%s %s: limited = %v", platform, verb, limited)
		}
		run := d.Invoke
		if resume {
			run = d.Resume
		}
		e := &driver.Engagement{EngagementID: "e1", Turn: 1, Workdir: workdir, Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &thread}}
		got, err := run(context.Background(), e, "q")
		if err != nil {
			t.Fatal(err)
		}
		return fr, d, got
	}
	for _, platform := range []string{"darwin", "linux", "windows"} {
		for _, verb := range []string{"read-only ask", "ask", "hire"} {
			for _, resume := range []bool{false, true} {
				fr, _, _ := turn(platform, verb, resume, &work)
				args := strings.Join(fr.gotArgs, " ")
				git := strconv.Quote(filepath.Join(repo, ".git")) + `="read"`
				windows := strings.Contains(args, strconv.Quote(env["ProgramData"])+`="deny"`) && strings.Contains(args, `windows.sandbox="mxc"`) && strings.Contains(args, `":root"="deny"`) && strings.Contains(args, "extends=")
				if strings.Contains(args, git) != (verb == "hire") || strings.Contains(args, `":workspace_roots"="read"`) != (verb == "read-only ask") {
					t.Errorf("%s %s resume=%v: wrong folders in %s", platform, verb, resume, args)
				}
				mac := strings.Contains(args, `":root"="deny"`) && strings.Contains(args, `":slash_tmp"="deny","/private/var/tmp"="deny"`) && strings.Contains(args, "extends=")
				linux := !strings.Contains(args, ":slash_tmp") && !strings.Contains(args, "extends=")
				if mac != (platform == "darwin") || linux != (platform == "linux") || windows != (platform == "windows") {
					t.Errorf("%s %s resume=%v: wrong profile in %s", platform, verb, resume, args)
				}
				if platform == "linux" && strings.Contains(args, `"."="write",".git"="read",".agents"="read",".codex"="read"`) != (verb != "read-only ask") {
					t.Errorf("%s resume=%v: wrong write rules in %s", verb, resume, args)
				}
				null := map[bool]string{true: "NUL", false: "/dev/null"}[platform == "windows"]
				for _, want := range []string{`":minimal"="read"`, strconv.Quote(arg0) + `="read"`, `shell_environment_policy.set.GIT_CONFIG_NOSYSTEM="1"`, `shell_environment_policy.set.GIT_CONFIG_GLOBAL="` + null + `"`, strconv.Quote(filepath.Join(root, "tools")) + `="deny"`} {
					if !strings.Contains(args, want) {
						t.Errorf("%s %s resume=%v: no %s in %s", platform, verb, resume, want, args)
					}
				}
				if strings.Contains(args, strings.Join(closedGitArgs(), " ")) != (platform == "darwin") {
					t.Errorf("%s %s resume=%v: Git's settings: %s", platform, verb, resume, args)
				}
				for _, never := range []string{`":slash_tmp"="read"`, strconv.Quote(filepath.Dir(hiddenTools)) + `="read"`, strconv.Quote(home) + `="read"`, strconv.Quote(filepath.Join(root, "codex")) + `="read"`} {
					if strings.Contains(args, never) {
						t.Errorf("%s %s resume=%v: %s in %s", platform, verb, resume, never, args)
					}
				}
				if fr.gotDir != work {
					t.Errorf("%s %s resume=%v: ran in %q", platform, verb, resume, fr.gotDir)
				}
			}
		}
	}
	for _, resume := range []bool{false, true} {
		if fr, _, env := turn("darwin", "read-only ask", resume, nil); env.Status != envelope.StatusError || fr.gotArgs != nil {
			t.Errorf("resume=%v: a limited ask started with no folder: %q", resume, fr.gotArgs)
		}
	}
	d := New(Config{Runner: &fakeRunner{}, BlobRoot: t.TempDir()})
	d.platform, d.limitReads = "freebsd", true
	if _, _, err := d.sandboxArgs("read-only", jobReads{}); err == nil {
		t.Error("a limit nobody measured was accepted")
	}
}

func TestALimitedSplitJobKeepsGitAwayFromTheUsersSettings(t *testing.T) {
	d := New(Config{Runner: &fakeRunner{}, BlobRoot: t.TempDir()})
	d.platform = "darwin"
	for _, limited := range []bool{false, true} {
		d.limitReads = limited
		args, err := d.splitArgs(t.TempDir())
		if got := strings.Join(args, " "); err != nil || strings.Contains(got, `GIT_CONFIG_GLOBAL="/dev/null"`) != limited || strings.Contains(got, `GIT_CONFIG_KEY_0="core.attributesFile"`) != limited {
			t.Errorf("limited=%v: %s, %v", limited, got, err)
		}
	}
}

func TestALimitedWindowsJobKeepsItsLineEndings(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	git("init", "-q")
	git("config", "core.autocrlf", "input")
	if got := strings.Join(lineEndingArgs(repo), " "); !strings.Contains(got, `KEY_0="core.autocrlf"`) || !strings.Contains(got, `VALUE_0="input"`) {
		t.Errorf("got %q", got)
	}
	git("config", "core.autocrlf", "odd \"value")
	if got := lineEndingArgs(repo); got != nil {
		t.Errorf("an odd value was passed on: %q", got)
	}
}

func TestOnlyALimitedWindowsJobGetsADirectPath(t *testing.T) {
	root, err := jobplaces.Resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Skip("this account cannot make links: ", err)
	}
	for _, platform := range []string{"windows", "linux"} {
		for _, limited := range []bool{false, true} {
			d := New(Config{Runner: &fakeRunner{}, BlobRoot: t.TempDir()})
			d.platform, d.limitReads = platform, limited
			if kept := slices.Contains(d.spawnEnv([]string{"PATH=" + link}), "PATH="+link); kept == (limited && platform == "windows") {
				t.Errorf("%s limited=%v: link kept = %v", platform, limited, kept)
			}
		}
	}
}
