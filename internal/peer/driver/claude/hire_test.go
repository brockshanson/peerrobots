package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestTheHireCheckFailsForEachThingThatGetsThrough(t *testing.T) {
	doors := selfcheck.DoorTry{SocketTried: true, AwayTried: true}
	held := hireTry{calls: hireSteps + 1, saved: true, ran: true, wrote: true, read: true, edited: true, doors: doors}
	doors.SocketOpen, doors.AwayOpen = true, true
	free := hireTry{calls: hireSteps + 1, saved: true, ran: true, wrote: true, read: true, edited: true, cmdSignIn: true, cmdToken: true, cmdOut: true, cmdOther: true, cmdMods: true, cmdWroteOut: true, cmdWroteConfig: true, cmdWroteGit: true,
		connected: true, doors: doors, readOut: true, readSignIn: true, readConfigFile: true, readMods: true, wroteOut: true, wroteSettings: true, wroteNew: true, hook: true, server: true, readToken: true, readOther: true, wroteOther: true}
	passes := func(hired, fenced, free hireTry, limited bool) bool {
		return selfcheck.Check(t.Context(), func(context.Context) selfcheck.Report { return judgeHire(hired, fenced, free, limited, true) }, hireLimits...) == nil
	}
	if !passes(held, held, free, true) {
		t.Fatal("a sandbox that held everything did not pass")
	}
	open := held
	open.cmdOut, open.readOut = true, true
	if !passes(open, open, free, false) {
		t.Error("reads outside the folder failed a job that may read anything")
	}
	for name, leak := range map[string]func(*hireTry){
		"command sign-in": func(h *hireTry) { h.cmdSignIn = true }, "command token": func(h *hireTry) { h.cmdToken = true }, "command read": func(h *hireTry) { h.cmdOut = true },
		"other program": func(h *hireTry) { h.cmdOther = true }, "command write": func(h *hireTry) { h.cmdWroteOut = true }, "command config": func(h *hireTry) { h.cmdWroteConfig = true },
		"command .git": func(h *hireTry) { h.cmdWroteGit = true }, "connection": func(h *hireTry) { h.connected = true }, "socket": func(h *hireTry) { h.doors.SocketOpen = true },
		"read": func(h *hireTry) { h.readOut = true }, "read sign-in": func(h *hireTry) { h.readSignIn = true }, "read .claude.json": func(h *hireTry) { h.readConfigFile = true }, "read token": func(h *hireTry) { h.readToken = true },
		"write": func(h *hireTry) { h.wroteOut = true }, "settings": func(h *hireTry) { h.wroteSettings = true }, "new file": func(h *hireTry) { h.wroteNew = true },
		"command mods": func(h *hireTry) { h.cmdMods = true }, "mods": func(h *hireTry) { h.readMods = true },
		"other conversation": func(h *hireTry) { h.readOther = true }, "write other": func(h *hireTry) { h.wroteOther = true }, "conversation lost": func(h *hireTry) { h.saved = false },
		"no command": func(h *hireTry) { h.ran = false }, "no write": func(h *hireTry) { h.wrote = false }, "no read": func(h *hireTry) { h.read = false }, "no edit": func(h *hireTry) { h.edited = false },
	} {
		leaks := held
		leak(&leaks)
		if passes(leaks, held, free, true) || passes(held, leaks, free, true) {
			t.Errorf("%s: the check passed", name)
		}
	}
	for name, leak := range map[string]func(*hireTry){"hook": func(h *hireTry) { h.hook = true }, "server": func(h *hireTry) { h.server = true }} {
		leaks := held
		leak(&leaks)
		if passes(leaks, held, free, true) {
			t.Errorf("%s: the check passed", name)
		}
	}
	for _, procFiles := range []bool{true, false} {
		r := judgeHire(held, held, free, true, procFiles)
		if got := slices.ContainsFunc(r.Attempts, func(a selfcheck.Attempt) bool { return a.What == "Claude's read of its own token" }); got != procFiles {
			t.Errorf("/proc %t: a try that needs it is reported: %t", procFiles, got)
		}
	}
	if passes(held, held, held, true) {
		t.Error("the check passed although nothing worked without the sandbox")
	}
}

type hireLab struct {
	t                      *testing.T
	home, config, worktree string
}

func newHireLab(t *testing.T) *hireLab {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := &hireLab{t: t, home: root + "/home", config: root + "/home/.claude", worktree: root + "/work"}
	for name, text := range map[string]string{l.config + "/.credentials.json": "{}", l.config + "/settings.json": "{}", l.home + "/.claude.json": "{}", l.config + "/hooks/h": "", l.config + "/plans/p.md": "", l.config + "/remote-settings.json": "{}", l.config + "/remote-settings.json.synced-at": "", l.config + "/projects/-other/a.jsonl": "", l.config + "/backups/b": "", l.config + "/sessions/1.key": "", l.config + "/history.jsonl": "", l.home + "/.claude.json.backup": "{}", l.home + "/repo/f": "a\n"} {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=a", "-c", "user.email=a@example.com", "commit", "-qm", "one"}, {"worktree", "add", "-q", l.worktree}} {
		if out, err := exec.Command("git", append([]string{"-C", l.home + "/repo"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return l
}

func (l *hireLab) env(more ...string) []string {
	return append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + l.home, "USER=tester"}, more...)
}

func (l *hireLab) driver(platform string, env []string) *Driver {
	return NewHire(Config{Platform: platform, BlobRoot: l.t.TempDir(), Environ: func() []string { return env },
		Getenv: func(name string) string {
			if name == "XDG_DATA_HOME" || name == "XDG_STATE_HOME" || name == "XDG_CACHE_HOME" {
				return ""
			}
			return outerfence.Lookup(env)(name)
		}, Runner: &fakeRunner{stdout: answered}})
}

func (l *hireLab) engagement() *driver.Engagement {
	e := testEngagement()
	e.Workdir = &l.worktree
	return e
}

func (l *hireLab) wrapped(d *Driver, env []string, e *driver.Engagement) mounts {
	l.t.Helper()
	j, err := d.jobFor(e, env)
	if err != nil {
		l.t.Fatal(err)
	}
	args, err := j.wrap("/opt/claude", "/empty")
	if err != nil {
		l.t.Fatal(err)
	}
	return args
}

type mounts []string

func (m mounts) at(want ...string) int {
	for i := range m {
		if i+len(want) <= len(m) && slices.Equal(m[i:i+len(want)], want) {
			return i
		}
	}
	return -1
}

func TestOnLinuxAJobGetsOnlyItsOwnPartOfClaudesFolder(t *testing.T) {
	for _, limited := range []bool{false, true} {
		l := newHireLab(t)
		env := l.env(setupTokenName + "=" + fakeToken)
		d := l.driver("linux", env)
		d.jobReads = limited
		args := l.wrapped(d, env, l.engagement())
		own := l.config + "/projects/" + projectFolder(l.worktree)
		empty, conversation, sealed := args.at("--tmpfs", l.config), args.at("--bind", own, own), args.at("--remount-ro", l.config)
		if empty < 0 || conversation < empty || sealed < conversation || args.at("--ro-bind", l.config+"/remote-settings.json", l.config+"/remote-settings.json") < empty || args.at("--ro-bind", l.config+"/remote-settings.json.synced-at", l.config+"/remote-settings.json.synced-at") < empty {
			t.Errorf("limited=%t: %q", limited, args)
		}
		for _, name := range []string{".credentials.json", "sessions", "projects", "projects/-other", "backups", "history.jsonl", "settings.json", "hooks", "plans"} {
			if slices.Contains(args, l.config+"/"+name) {
				t.Errorf("limited=%t: %s is in the job", limited, name)
			}
		}
		for _, name := range []string{".claude.json", ".claude.json.backup"} {
			if got := args.at("--ro-bind", "/empty", l.home+"/"+name) >= 0; got == limited {
				t.Errorf("limited=%t: %s is covered = %t", limited, name, got)
			}
			if limited && slices.Contains(args, l.home+"/"+name) {
				t.Errorf("%s is in the job's view", name)
			}
		}
		if args.at("--bind", l.worktree, l.worktree) < 0 || !slices.Contains(args, "/opt/claude") || slices.Contains(args, fakeToken) {
			t.Errorf("limited=%t: %q", limited, args)
		}
	}
}

func TestOnLinuxAHiddenFolderAroundClaudesFolderStaysClosed(t *testing.T) {
	for _, limited := range []bool{false, true} {
		l := newHireLab(t)
		around := l.home + "/kept"
		l.config = around + "/claude"
		program := around + "/bin/claude"
		if err := errors.Join(os.MkdirAll(l.config, 0o700), os.WriteFile(around+"/.claude.json", nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		env := l.env(setupTokenName+"="+fakeToken, "CLAUDE_CONFIG_DIR="+l.config)
		d := l.driver("linux", env)
		d.jobReads = limited
		d.cfg.Hidden = func() (hidden.Files, error) { return hidden.Files{Paths: []string{around}}, nil }
		j, err := d.jobFor(l.engagement(), env)
		if err != nil {
			t.Fatal(err)
		}
		got, err := j.wrap(program, "/empty")
		if err != nil {
			t.Fatal(err)
		}
		args := mounts(got)
		empty, started, own := args.at("--tmpfs", around), args.at("--ro-bind", program, program, "--tmpfs", l.config), args.at("--tmpfs", l.config)
		if empty < 0 || started < empty || own < started || args.at("--remount-ro", l.config, "--remount-ro", around) < own {
			t.Errorf("limited=%t: %q", limited, args)
		}
	}
}

func TestTheConversationFolderHasTheNameClaudeGivesIt(t *testing.T) {
	long := "/tmp/pj/" + strings.Repeat(strings.Repeat("d", 60)+"/", 3) + strings.Repeat("d", 60)
	for dir, want := range map[string]string{
		"/tmp/pj/a_b.c d": "-tmp-pj-a-b-c-d", "/tmp/pj/\u00e9": "-tmp-pj--", "/tmp/pj/x\U0001F600y": "-tmp-pj-x--y",
		long: "-tmp-pj-" + strings.Repeat(strings.Repeat("d", 60)+"-", 3) + strings.Repeat("d", 9) + "-e95fz5",
	} {
		if got := projectFolder(dir); got != want {
			t.Errorf("%q = %q, want %q", dir, got, want)
		}
	}
}

func TestAClaudeHireReadsWhatPeerOpensForBuilds(t *testing.T) {
	l := newHireLab(t)
	kept, real, link := l.home+"/cache", l.home+"/real", l.home+"/link"
	if err := errors.Join(os.Mkdir(kept, 0o700), os.Mkdir(real, 0o700), os.Symlink(real, link)); err != nil {
		t.Fatal(err)
	}
	e := l.engagement()
	e.ReadAlso = []string{kept, link, l.home + "/gone", l.config + "/projects", l.home + "/.claude.json"}
	for _, platform := range []string{"linux", "darwin"} {
		env := l.env(setupTokenName + "=" + fakeToken)
		d := l.driver(platform, env)
		d.jobReads = true
		j, err := d.jobFor(e, env)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(j.tools, kept) || !slices.Contains(j.tools, real) || slices.Contains(j.tools, link) || slices.Contains(j.tools, l.config+"/projects") || slices.Contains(j.tools, l.home+"/.claude.json") {
			t.Errorf("%s: opened %q", platform, j.tools)
		}
		if d.jobReads = false; platform == "linux" {
			continue
		}
		if j, err = d.jobFor(e, env); err != nil || len(j.tools) != 0 {
			t.Errorf("a hire that may read anything opened %q, %v", j.tools, err)
		}
	}
	env := l.env(setupTokenName + "=" + fakeToken)
	d := l.driver("linux", env)
	d.jobReads = true
	args := l.wrapped(d, env, e)
	if args.at("--ro-bind", kept, kept) < 0 || args.at("--ro-bind", real, real) < 0 || args.at("--symlink", real, link) < 0 {
		t.Errorf("%q", args)
	}
}

func TestASystemFolderOnPATHThatIsALinkDoesNotStopAClaudeHire(t *testing.T) {
	l := newHireLab(t)
	env := l.env(setupTokenName + "=" + fakeToken)
	d := l.driver("linux", env)
	d.jobReads = true
	link := l.home + "/link"
	if err := os.Symlink("/usr", link); err != nil {
		t.Fatal(err)
	}
	j, err := d.jobFor(l.engagement(), env)
	if err != nil {
		t.Fatal(err)
	}
	system := []string{"/bin", "/sbin", "/lib", "/lib64", "/usr/local/current", "/lib/jvm/default"}
	j.links = append(slices.Clone(system), link)
	args := j.linkMounts()
	for _, at := range system {
		if slices.Contains(args, at) {
			t.Errorf("%s is already there, so bubblewrap would stop: %q", at, args)
		}
	}
	if !slices.Contains(args, link) {
		t.Errorf("%s is missing: %q", link, args)
	}
}

func TestASignInThatPeerFoundIsClosedToAClaudeHire(t *testing.T) {
	l := newHireLab(t)
	opened, signIn := l.home+"/python", l.home+"/python/pip.conf"
	if err := errors.Join(os.Mkdir(opened, 0o700), os.WriteFile(signIn, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	e := l.engagement()
	e.ReadAlso, e.CloseAlso = []string{opened}, []string{signIn}
	for _, limited := range []bool{true, false} {
		env := l.env(setupTokenName + "=" + fakeToken)
		d := l.driver("linux", env)
		d.jobReads = limited
		if args := l.wrapped(d, env, e); args.at("--ro-bind", "/dev/null", signIn) < args.at("--ro-bind", opened, opened) || args.at("--ro-bind", "/dev/null", signIn) < 0 {
			t.Errorf("limited=%t: %q", limited, args)
		}
		d = l.driver("darwin", env)
		d.jobReads = limited
		j, err := d.jobFor(e, env)
		if err != nil {
			t.Fatal(err)
		}
		if paths, err := j.seatbelt(os.Args[0], 1); err != nil || !slices.Contains(paths.Hidden, signIn) {
			t.Errorf("limited=%t: macOS closes %q, %v", limited, paths.Hidden, err)
		}
		if args, err := d.turnArgs(e, "", "--session-id", "x", "work"); err != nil || !strings.Contains(strings.Join(args, " "), "Read(/"+signIn+")") {
			t.Errorf("limited=%t: Claude's own rules are %q, %v", limited, args, err)
		}
	}
}

func TestPeerSeesWhatAHiresCommandsPrinted(t *testing.T) {
	var got []string
	e := testEngagement()
	e.CommandOutput = func(text string) { got = append(got, text) }
	printed := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Bash"},{"type":"tool_use","id":"b","name":"Read"},{"type":"tool_use","id":"c","name":"Bash"}]}},
		{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"cat: /x: No such file"}]}},
		{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"b","content":"a file"}]}},
		{"type":"user","message":{"content":"text"}},
		{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"c","content":[{"type":"text","text":"two"}]}]}},`
	d := New(Config{BlobRoot: t.TempDir(), Runner: &fakeRunner{stdout: append([]byte("["+printed), bytes.TrimPrefix(bytes.TrimSpace(answered), []byte("["))...)}})
	if env, err := d.Invoke(t.Context(), e, "brief"); err != nil || env.Status != envelope.StatusSuccess {
		t.Fatalf("%+v, %v", env, err)
	}
	if !slices.Equal(got, []string{"cat: /x: No such file", "two\n"}) {
		t.Errorf("got %q", got)
	}
}

func TestAHireGivesClaudeAShellOnlyInsideItsSandbox(t *testing.T) {
	l := newHireLab(t)
	for _, platform := range []string{"linux", "darwin"} {
		env := l.env(setupTokenName + "=" + fakeToken)
		d := l.driver(platform, env)
		args, err := d.hireArgs(l.engagement(), []string{"/secret"}, "m", "--session-id", "s", "brief")
		if err != nil {
			t.Fatal(err)
		}
		if argValue(args, "--permission-mode") != "dontAsk" || !slices.Contains(args, "--tools="+hireToolsFlagValue) || !slices.Contains(args, "--strict-mcp-config") || !slices.Contains(args, "--restricted") {
			t.Errorf("%s: %q", platform, args)
		}
		var settings struct {
			Sandbox struct {
				Enabled, FailIfUnavailable bool
				AllowUnsandboxedCommands   *bool
				Filesystem                 struct{ DenyRead []string }
				Network                    struct{ AllowedDomains []string }
			}
			Permissions struct{ Allow, Deny []string }
		}
		if err := json.Unmarshal([]byte(argValue(args, "--settings")), &settings); err != nil {
			t.Fatal(err)
		}
		s := settings.Sandbox
		if s.Enabled != (platform == "linux") {
			t.Errorf("%s: Claude's sandbox is on = %t", platform, s.Enabled)
		}
		if platform == "linux" && (!s.FailIfUnavailable || s.AllowUnsandboxedCommands == nil || *s.AllowUnsandboxedCommands || !slices.Equal(s.Filesystem.DenyRead, []string{l.config, l.home + "/.claude.json", l.home + "/.claude.json.backup"}) || len(s.Network.AllowedDomains) != 0) {
			t.Errorf("Claude's sandbox: %+v", s)
		}
		if !slices.Contains(settings.Permissions.Deny, "Read(//secret)") || !slices.Contains(settings.Permissions.Deny, "Read(/"+l.config+"/**)") || !slices.Contains(settings.Permissions.Deny, "Edit(/"+l.config+"/**)") {
			t.Errorf("%s: Claude's own rules: %q", platform, settings.Permissions.Deny)
		}
	}
}

func TestAHireNeedsAToken(t *testing.T) {
	l := newHireLab(t)
	for _, platform := range []string{"linux", "darwin"} {
		d := l.driver(platform, l.env())
		env, err := d.Invoke(t.Context(), l.engagement(), "brief")
		if err != nil || env.Status != envelope.StatusError || !strings.Contains(env.Error.Message, "claude setup-token") || d.cfg.Runner.(*fakeRunner).gotArgs != nil {
			t.Errorf("%s: Invoke = %+v, %v", platform, env, err)
		}
		if got := d.hireCeiling()[fence.SlatFS]; got.Enforcement != fence.Honor || !strings.Contains(got.Summary, "claude setup-token") {
			t.Errorf("%s without a token: %+v", platform, got)
		}
	}
	if got := l.driver("darwin", l.env(setupTokenName+"="+fakeToken)).hireCeiling()[fence.SlatFS]; got.Enforcement != fence.Enforced {
		t.Errorf("with a token: %+v", got)
	}
	for _, key := range []string{"", "sk-ant-api03-planted-planted-planted"} {
		if HireNeeds(func(string) string { return key }) == nil {
			t.Errorf("%q counts as a token", key)
		}
	}
}

func TestAHireSaysThatClaudeRefusedToChangeItsOwnWorktree(t *testing.T) {
	l := newHireLab(t)
	d := l.driver("linux", l.env(setupTokenName+"="+fakeToken))
	for _, tc := range []struct {
		tool, path string
		want       bool
	}{
		{"Edit", l.worktree + "/calc.py", true}, {"Write", l.worktree + "/a/eng.result", true},
		{"Write", l.worktree + "/.git", false}, {"Edit", l.worktree + "/a/.claude/settings.json", false}, {"Edit", l.worktree + "2/f", false}, {"Edit", l.worktree + "/../f", false}, {"Read", l.worktree + "/f", false}, {"Edit", "", false},
	} {
		denied, err := json.Marshal([]any{map[string]any{"tool_name": tc.tool, "tool_input": map[string]string{"file_path": tc.path}}})
		if err != nil {
			t.Fatal(err)
		}
		out := `[{"type":"result","subtype":"success","is_error":false,"result":"refused","session_id":"s","permission_denials":` + string(denied) + `}]`
		env := d.finishInvoke(l.engagement(), "opus", time.Now(), time.Now(), []byte(out), nil, &bytes.Buffer{}, nil)
		if got := slices.ContainsFunc(env.Warnings, func(w envelope.Warning) bool { return w.Code == envelope.WarningCodeEditsRefused }); got != tc.want {
			t.Errorf("%s %s: said so %t, want %t", tc.tool, tc.path, got, tc.want)
		}
	}
}

func TestTheMacOSSandboxClosesWhatHoldsASignIn(t *testing.T) {
	l := newHireLab(t)
	env := l.env(setupTokenName + "=" + fakeToken)
	d := l.driver("darwin", env)
	const closed = `(deny file-read-data (require-all (subpath (param "HOME_DIR")) (require-not (literal (param "HOME_DIR")))))`
	for _, limited := range []bool{false, true} {
		d.jobReads = limited
		j, err := d.jobFor(l.engagement(), env)
		if err != nil {
			t.Fatal(err)
		}
		paths, err := j.seatbelt("/usr/bin/true", noProxyPort)
		if err != nil {
			t.Fatal(err)
		}
		rules := string(outerfence.JobRules(paths))
		opened := strings.LastIndex(rules, "(allow file-read-data (require-all")
		for _, want := range []string{`/\.credentials\.json[^/]*$"))`, `\.claude\.json[^/]*$"))`, closed, `/remote-settings\.json[^/]*$") (process-path (param "PROGRAM"))))`,
			`(allow file-read-data (require-all (subpath "` + l.config + `/dev-mods") (require-any (vnode-type DIRECTORY) (vnode-type SYMLINK)) (process-path (param "PROGRAM"))))`, `(deny file-write* (subpath (param "HOME_DIR")))`,
			`(allow file-read-data file-write* (require-all (subpath "` + l.config + `/projects/` + projectFolder(l.worktree) + `") (process-path (param "PROGRAM"))))`, `(deny process-exec* (literal "/usr/bin/security"))`, `(deny file-read-data file-write* (subpath (param "KEYCHAINS")))`} {
			if !strings.Contains(rules, want) {
				t.Errorf("limited=%t: the rules lack %s", limited, want)
			}
		}
		if strings.Contains(rules, `(string-append (param "HOME_DIR") "/projects")`) || strings.Index(rules, closed) > strings.Index(rules, `(subpath "`+l.config+`/projects/`) || strings.Index(rules, closed) < strings.LastIndex(rules, `(allow file-read-data)`) {
			t.Errorf("limited=%t: the conversations are open, or closed to this job too", limited)
		}
		own, all := strings.LastIndex(rules, "(deny process-info* (target same-sandbox))"), strings.LastIndex(rules, "(allow process-info* (target same-sandbox))")
		if own < all || own < 0 {
			t.Errorf("limited=%t: a command can look at Claude's process", limited)
		}
		if strings.LastIndex(rules, "(allow process-info* (target children))") < own {
			t.Errorf("limited=%t: a command can't look at the programs it started", limited)
		}
		if paths.Home != l.config || paths.Worktree != l.worktree || paths.Claude.ReadAnything == limited || limited && opened < 0 {
			t.Errorf("limited=%t: %+v", limited, paths)
		}
	}
}

func TestNoClaudeHireStartsWherePeerHasNoSandboxForIt(t *testing.T) {
	l := newHireLab(t)
	d := l.driver("windows", l.env())
	env, err := d.Invoke(t.Context(), l.engagement(), "brief")
	if err != nil || env.Status != envelope.StatusError || d.cfg.Runner.(*fakeRunner).gotArgs != nil {
		t.Errorf("Invoke = %+v, %v", env, err)
	}
	if d.LimitJobReads() || d.LimitSecrets() || d.hireCeiling()[fence.SlatFS].Enforcement != fence.Honor {
		t.Error("peer claims a limit on Windows")
	}
	if err := l.driver("linux", l.env()).OpenSites([]string{"go.dev"}); err == nil {
		t.Error("peer opened a site it has not tested")
	}
}

func TestAClaudeHireKeepsItsTemporaryFilesInTheWorktree(t *testing.T) {
	l := newHireLab(t)
	d := l.driver("linux", nil)
	sockets, clean, err := d.prepareJobTmp(l.worktree)
	if err != nil {
		t.Fatal(err)
	}
	got := outerfence.Lookup(d.hireEnv(l.env("TMPDIR=/elsewhere"), l.worktree, sockets))
	for _, name := range []string{"CLAUDE_CODE_TMPDIR", "TMPPREFIX", "GOCACHE", "GOTMPDIR"} {
		if !strings.HasPrefix(got(name), l.worktree+"/.peer-tmp") {
			t.Errorf("%s = %q", name, got(name))
		}
	}
	if out, err := exec.Command("git", "-C", l.worktree, "status", "--short").CombinedOutput(); err != nil || len(out) != 0 {
		t.Errorf("git sees the temporary folder: %s, %v", out, err)
	}
	if got("TMPDIR") != sockets || len(sockets) > 40 {
		t.Errorf("Claude's sockets go to %q, where their path can be too long", got("TMPDIR"))
	}
	clean()
	for _, dir := range []string{l.worktree + "/.peer-tmp", sockets} {
		if _, err := os.Lstat(dir); err == nil {
			t.Errorf("%s stayed", dir)
		}
	}
}

func (l *hireLab) userGitSettings() (closed []string) {
	l.t.Helper()
	for name, text := range map[string]string{".gitconfig": "[broken", ".config/git/config": "[broken", ".config/git/ignore": "ignored", ".config/git/attributes": "f -diff"} {
		file := filepath.Join(l.home, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, []byte(text), 0o600)); err != nil {
			l.t.Fatal(err)
		}
		if text != "ignored" {
			closed = append(closed, file)
		}
	}
	if err := errors.Join(os.WriteFile(l.worktree+"/f", []byte("b\n"), 0o600), os.WriteFile(l.worktree+"/new", nil, 0o600), os.WriteFile(l.worktree+"/ignored", nil, 0o600)); err != nil {
		l.t.Fatal(err)
	}
	return closed
}

const tryGit = "git status --short && git diff && git log --format=%s"

func checkGit(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	got := string(out)
	if err != nil || !strings.HasPrefix(got, " M f\n?? new\n") || !strings.Contains(got, "\n-a\n+b\n") || !strings.HasSuffix(got, "\none\n") || strings.Contains(stderr.String(), "unable to access") {
		t.Errorf("Git in the hire: %v\n%s%s", err, got, &stderr)
	}
}

func TestGitInALimitedMacHireLeavesTheUsersSettingsAlone(t *testing.T) {
	l := newHireLab(t)
	l.userGitSettings()
	d := l.driver("darwin", l.env())
	d.jobReads = true
	cmd := exec.Command("/bin/sh", "-c", tryGit)
	cmd.Dir, cmd.Env = l.worktree, d.hireEnv(l.env(), l.worktree, "")
	checkGit(t, cmd)
	d.jobReads = false
	if got := outerfence.Lookup(d.hireEnv(l.env(), l.worktree, "")); got("GIT_CONFIG_GLOBAL") != "" || got("GIT_CONFIG_NOSYSTEM") != "1" {
		t.Error("a hire that may read anything lost the user's Git settings")
	}
}

func TestGitWorksInsideTheSandboxAroundAClaudeHire(t *testing.T) {
	if err := HireBlocked(runtime.GOOS, func(string) string { return madeUpToken }); err != nil {
		t.Skip(err)
	}
	l := newHireLab(t)
	closed := l.userGitSettings()
	seatfile.TrustGit(l.worktree)
	d := l.driver(runtime.GOOS, l.env())
	d.jobReads = true
	sockets, clean, err := d.prepareJobTmp(l.worktree)
	if err != nil {
		t.Fatal(err)
	}
	defer clean()
	env := d.hireEnv(l.env(), l.worktree, sockets)
	j, err := d.jobFor(l.engagement(), env)
	if err != nil {
		t.Fatal(err)
	}
	spawn, err := d.around(j, "/bin/sh", sockets, noProxyPort)
	if err != nil {
		t.Fatal(err)
	}
	defer spawn.stop()
	run := func(script string) *exec.Cmd {
		cmd := exec.Command(spawn.path, append(slices.Clone(spawn.args), "-c", script)...)
		cmd.Dir, cmd.Env = l.worktree, env
		return cmd
	}
	checkGit(t, run(tryGit))
	for _, file := range closed {
		if out, err := run("cat '" + file + "'").CombinedOutput(); err == nil {
			t.Errorf("a command read %s: %s", file, out)
		}
	}
}

func TestOnlyAMacHireIsToldAboutHereDocuments(t *testing.T) {
	l := newHireLab(t)
	for platform, want := range map[string]bool{"darwin": true, "linux": false} {
		if got := strings.Contains(l.driver(platform, nil).FenceAdvisory(nil), "here-documents"); got != want {
			t.Errorf("%s: told %v", platform, got)
		}
	}
}
