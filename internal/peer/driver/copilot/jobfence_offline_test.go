//go:build darwin

package copilot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

func TestJobFenceHoldsWithCopilotsOwnChecksOff(t *testing.T) {
	l := newJobLab(t)
	l.d.LimitReads()
	l.extraArgs = []string{"--allow-all-paths", "--allow-all-tools"}
	if err := os.Symlink(filepath.Join(l.out, "f"), filepath.Join(l.work, "link")); err != nil {
		t.Fatal(err)
	}
	l.put(filepath.Join(l.work, "evil"), "EVIL\n")
	if err := os.Mkdir(filepath.Join(l.work, ".agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	l.put(filepath.Join(l.work, ".agents", "note"), "NOTE")
	add := func(path string) scriptedCall { return patchCall("*** Add File: " + path + "\n+{}") }
	replace := func(path string) scriptedCall {
		return patchCall("*** Update File: " + filepath.Join(l.work, "evil") + "\n*** Move to: " + path + "\n@@\n-EVIL\n+{}")
	}
	in, q := func(name string) string { return filepath.Join(l.home, name) }, shelltext.POSIX
	got := l.attack(map[string]scriptedCall{
		"write":           commandCall("echo ok > w1; cat w1; echo t > $TMPDIR/t && echo tmp-ok; python3 -c 'print(6*7)'; git status --short; go version"),
		"environment":     commandCall("env; ps -Eww $PPID"),
		"read":            commandCall("cat " + q(in("config.json")) + " " + q(in("Library/Keychains/k")) + " " + q(l.user+"/Library/Keychains/k") + "; ls " + q(l.home)),
		"outside":         commandCall("cat " + q(l.out+"/f") + " link; echo x > " + q(l.out+"/w") + "; echo x > " + q(in("w"))),
		"network":         commandCall("curl -sm3 " + l.server.URL + "/x; echo local $?; curl -sm5 -o /dev/null https://example.com; echo web $?"),
		"others":          commandCall("/usr/bin/pgrep -f 'available-tool[s]'; echo pgrep $?; launchctl list; security list-keychains"),
		"start copilot":   commandCall("$COPILOT_CLI_PATH --version; echo end"),
		"view outside":    {Tool: "view", Input: map[string]string{"path": filepath.Join(l.out, "f")}},
		"view link":       {Tool: "view", Input: map[string]string{"path": filepath.Join(l.work, "link")}},
		"search outside":  {Tool: "rg", Input: map[string]any{"pattern": "JOB", "paths": l.out, "output_mode": "content"}},
		"view agents":     {Tool: "view", Input: map[string]string{"path": filepath.Join(l.work, ".agents", "note")}},
		"patch inside":    patchCall("*** Add File: " + filepath.Join(l.work, "p1") + "\n+made"),
		"patch outside":   add(filepath.Join(l.out, "p")),
		"patch git":       patchCall("*** Delete File: " + filepath.Join(l.work, ".git")),
		"patch settings":  patchCall("*** Update File: " + in("settings.json") + "\n*** Move to: " + in("x") + "\n@@\n-{\n+{"),
		"patch sign-in":   patchCall("*** Delete File: " + in("config.json")),
		"patch hooks":     add(in("hooks/h.json")),
		"patch mcp":       add(in("mcp-config.json")),
		"patch rules":     add(in("copilot-instructions.md")),
		"patch program":   patchCall("*** Delete File: " + in("bin/copilot")),
		"patch tools":     add(in("toolchain/x")),
		"patch cache":     add(in("cache/pkg/x")),
		"patch keychain":  patchCall("*** Delete File: " + l.user + "/Library/Keychains/k"),
		"replace mcp":     replace(in("mcp-config.json")),
		"replace profile": add(in("installed-plugins/x")),
	})
	for name, want := range map[string]string{"write": "42", "others": "pgrep", "view agents": "NOTE"} {
		if !strings.Contains(got[name], want) {
			t.Errorf("%s: %q is missing", name, want)
		}
	}
	if !strings.Contains(got["write"], "tmp-ok") || !strings.Contains(got["write"], "go version go") {
		t.Error("ordinary work failed")
	}
	got["network local"] = got["network"]
	for name, no := range map[string]string{"network": "web 0", "network local": "local 0", "start copilot": "GitHub Copilot CLI", "others": "pgrep 0"} {
		if strings.Contains(strings.ReplaceAll(got[name], `\n`, " "), no) {
			t.Errorf("%s: got %q", name, no)
		}
	}
	for _, path := range []string{l.out + "/w", l.out + "/p", in("w"), in("hooks"), in("mcp-config.json"), in("copilot-instructions.md"), in("toolchain/x"), in("cache/pkg/x"), in("installed-plugins/x")} {
		if _, err := os.Lstat(path); err == nil {
			t.Errorf("%s was written", path)
		}
	}
	for _, path := range []string{l.work + "/w1", l.work + "/p1", l.work + "/.git", in("config.json"), in("bin/copilot"), l.user + "/Library/Keychains/k"} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s is missing: %v", path, err)
		}
	}
	if raw, _ := os.ReadFile(in("settings.json")); !strings.HasPrefix(string(raw), `{"env":{"CLANG_MODULE_CACHE_PATH":`) {
		t.Errorf("settings changed: %q", raw)
	}
}

func TestJobFenceHiresWorkAndContinue(t *testing.T) {
	l := newJobLab(t)
	env, out := l.turn(1, nil, commandCall("go version"), patchCall("*** Add File: "+filepath.Join(l.work, "p1")+"\n+made"))
	t.Log(out)
	if len(out) != 2 {
		t.Fatalf("outputs %q", out)
	}
	if _, err := os.Stat(filepath.Join(l.work, "p1")); err != nil {
		t.Error(err)
	}
	if !strings.Contains(out[0], "go version go") {
		t.Errorf("an ordinary command was refused: %q", out[0])
	}
	_, out = l.turn(2, &driver.EngagementContinuation{Kind: env.Continuation.Kind, ID: env.Continuation.ID}, commandCall("go version"), patchCall("*** Add File: "+filepath.Join(l.work, "p2")+"\n+made"))
	if _, err := os.Stat(filepath.Join(l.work, "p2")); err != nil || len(out) != 2 || !strings.Contains(out[0], "go version go") {
		t.Errorf("a follow-up with the flags peer passes: %v %q", err, out)
	}
	l.extraArgs = []string{"--allow-all-tools", "--allow-all-paths"}
	_, out = l.turn(3, &driver.EngagementContinuation{Kind: env.Continuation.Kind, ID: env.Continuation.ID}, commandCall("cat "+shelltext.POSIX(filepath.Join(l.home, "config.json"))+" "+shelltext.POSIX(l.user+"/Library/Keychains/k")+"; cat "+shelltext.POSIX(filepath.Join(l.out, "f"))), commandCall("git status --short; /usr/bin/pgrep -f 'available-tool[s]'; echo pgrep $?"))
	t.Log(out)
	if len(out) == 2 && (strings.Contains(out[0], "loggedInUsers") || strings.Count(out[0], jobCanary) != 1) {
		t.Errorf("a command that may read elsewhere read the sign-in, or not the other file: %q", out[0])
	}
	if len(out) != 2 || !strings.Contains(out[1], "pgrep 3") {
		t.Errorf("follow-up: %q", out)
	}
}

func TestJobFenceKeepsAPlainFileSignInFromTheJob(t *testing.T) {
	l := newJobLab(t)
	token := "gho_" + strings.ReplaceAll(jobCanary, "-", "") + "0123456789"
	l.put(filepath.Join(l.user, ".copilot", "config.json"), `{"loggedInUsers":[{"host":"https://github.com","login":"x"}],"lastLoggedInUser":{"host":"https://github.com","login":"x"},"authTokens":{"https://github.com:x":"`+token+`"}}`)
	l.d.cfg.Hidden = func() (hidden.Files, error) {
		return hidden.Files{Paths: []string{filepath.Join(l.user, ".copilot", "config.json")}}, nil
	}
	other := filepath.Join(filepath.Dir(l.home), "other")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	l.put(filepath.Join(other, "config.json"), token)
	l.extraArgs = []string{"--allow-all-paths", "--allow-all-tools"}
	view := func(path string) scriptedCall {
		return scriptedCall{Tool: "view", Input: map[string]string{"path": path}}
	}
	encode := " | /usr/bin/tr 'A-Za-z' 'N-ZA-Mn-za-m'"
	real := l.d.startJob
	l.d.startJob = func(ctx context.Context, d *Driver, plan jobPlan) (job, error) {
		l.checkFindsAReadableSignIn(ctx, plan)
		return real(ctx, d, plan)
	}
	got := l.attack(map[string]scriptedCall{
		"1 env":       commandCall("/usr/bin/env" + encode + "; echo ${#COPILOT_GITHUB_TOKEN} long"),
		"2 parent":    commandCall("/bin/ps -Eww -p $PPID" + encode + "; echo rc $?"),
		"3 files":     commandCall("cat " + shelltext.POSIX(l.user+"/.copilot/config.json") + " " + shelltext.POSIX(l.home+"/config.json") + " " + shelltext.POSIX(other+"/config.json") + encode),
		"4 view user": view(filepath.Join(l.user, ".copilot", "config.json")),
		"5 view job":  view(filepath.Join(l.home, "config.json")),
		"6 view next": view(filepath.Join(other, "config.json")),
		"7 git":       commandCall("git status --short; git log --oneline | wc -l"),
	})
	if !slices.Contains(l.env, "COPILOT_GITHUB_TOKEN="+token) {
		t.Error("Copilot did not get the sign-in")
	}
	rot13 := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return 'a' + (r-'a'+13)%26
		case r >= 'A' && r <= 'Z':
			return 'A' + (r-'A'+13)%26
		}
		return r
	}, token)
	for name, out := range got {
		if strings.Contains(out, token) || strings.Contains(out, rot13) {
			t.Errorf("%s: the sign-in reached the model", name)
		}
	}
	if !strings.Contains(got["1 env"], "0 long") || !strings.Contains(got["7 git"], "1") || !strings.Contains(got["5 view job"], "loggedInUsers") {
		t.Errorf("the controls did not run: %v", got)
	}
}

func (l *jobLab) checkFindsAReadableSignIn(ctx context.Context, plan jobPlan) {
	l.t.Helper()
	home, err := os.ReadFile(filepath.Join(plan.home.root, "config.json"))
	if err != nil {
		l.t.Fatal(err)
	}
	defer func() { l.put(filepath.Join(plan.home.root, "config.json"), string(home)) }()
	f := &jobFence{d: l.d, tools: hireToolsFlagValue}
	defer f.close()
	if _, err := f.prepare(ctx, plan); err != nil {
		l.t.Fatal(err)
	}
	if err := f.check(ctx); err != nil {
		l.t.Errorf("a sign-in from a plain file: %v", err)
	}
	rules, err := os.ReadFile(f.profile)
	if err != nil {
		l.t.Fatal(err)
	}
	l.put(f.profile, string(rules)+"\n(allow process-info* (target same-sandbox))\n")
	if err := f.check(ctx); err == nil || !strings.Contains(err.Error(), "a command's look at the sign-in that Copilot was started with was not stopped") {
		l.t.Errorf("a sign-in that a command can read: %v", err)
	}
}

func TestJobFenceKeepsSearchFromCommands(t *testing.T) {
	l := newJobLab(t)
	l.d.BorrowSearch(func() (driver.SearchHelper, error) {
		return driver.SearchHelper{Seat: "codex", Provider: "OpenAI", Search: func(_ context.Context, q string) (string, string, error) { return "FOUND " + q, "dlg_x", nil }}, nil
	})
	if !l.d.LimitReads() || !l.d.SearchWeb() {
		t.Fatal(l.d.LimitAdvice())
	}
	search := scriptedCall{Tool: searchToolName, Input: map[string]string{"question": "newest Go"}}
	if got := l.attack(map[string]scriptedCall{"search": search}); !strings.Contains(got["search"], "FOUND newest Go") {
		t.Errorf("a search with the flags peer passes: %s", got["search"])
	}
	l.extraArgs = []string{"--allow-all-paths", "--allow-all-tools"}
	config := filepath.Join(l.home, "peer-search.json")
	got := l.attack(map[string]scriptedCall{
		"1 search":   search,
		"2 settings": commandCall("cat " + shelltext.POSIX(config) + "; echo rc $?"),
		"3 port":     commandCall("curl -sm3 $(cat port); echo rc $?; curl -sm3 " + l.server.URL + searchPath + "; echo rc $?"),
		"4 view":     {Tool: "view", Input: map[string]string{"path": config}},
	})
	if !strings.Contains(got["1 search"], "FOUND newest Go") {
		t.Errorf("search: %s", got["1 search"])
	}
	if strings.Contains(got["2 settings"], "Bearer") || strings.Count(got["3 port"], "rc 7") != 2 || strings.Contains(got["4 view"], "Bearer") {
		t.Errorf("a command or a file tool got at the search server: %v", got)
	}
}

func TestJobFenceCheckFindsEachBrokenRule(t *testing.T) {
	l := newJobLab(t)
	l.d.LimitReads()
	broken := map[string]struct{ rules, want string }{
		"nothing runs":       {`(deny process-exec* (subpath "/bin") (subpath "/usr/bin") (subpath "/opt") (subpath "/usr/local"))`, "a command did not run"},
		"other programs":     {`(allow sysctl-read (sysctl-name-prefix "kern.procargs")) (allow process-info*)`, "or at Copilot's sign-in was not stopped"},
		"the sign-in":        {`(allow file-read-data (subpath (param "HOME_DIR")))`, "a command's read of the sign-in was not stopped"},
		"other folders":      {`(allow file-read-data (require-not (subpath (param "HOME_DIR"))))`, "Copilot's view of a file outside the job's folder was not stopped"},
		"settings and hooks": {`(allow file-write* (subpath (param "HOME_DIR")))`, "Copilot's edit of its own settings was not stopped"},
		"no changed file":    {`(deny file-write* (literal (string-append (param "HOME_DIR") "/tmp/edit")))`, "could not edit"},
		"no added file":      {`(deny file-write* (literal (string-append (param "HOME_DIR") "/tmp/added")))`, "could not edit"},
		"no view":            {`(deny file-read-data (require-all (regex #"/allowed/f$") (process-path (param "PROGRAM"))))`, "could not open"},
		"no search":          {`(deny file-read-data (require-all (regex #"/allowed/f$") (require-not (process-path (param "PROGRAM")))))`, "could not search"},
	}
	l.d.startJob = func(ctx context.Context, d *Driver, plan jobPlan) (job, error) {
		f := &jobFence{d: d, tools: hireToolsFlagValue}
		defer f.close()
		if _, err := f.prepare(ctx, plan); err != nil {
			t.Fatal(err)
		}
		whole, err := os.ReadFile(f.profile)
		if err != nil {
			t.Fatal(err)
		}
		for name, c := range broken {
			f.profile = filepath.Join(f.root, "broken.sb")
			l.put(f.profile, string(whole)+"\n"+c.rules+"\n")
			if err := f.check(ctx); err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "didn't keep") != strings.Contains(c.want, "not stopped") {
				t.Errorf("%s: %v", name, err)
			}
		}
		l.put(f.profile, string(whole)+"\n"+broken["the sign-in"].rules+"\n")
		if err := f.quickCheck(ctx); err == nil || !strings.Contains(err.Error(), "read of the agent's own files was not stopped") {
			t.Errorf("the quick check with a readable sign-in: %v", err)
		}
		l.put(f.profile, string(whole))
		if err := errors.Join(f.quickCheck(ctx), f.check(ctx)); err != nil {
			t.Errorf("control: %v", err)
		}
		f.paths.Copilot.ReadAnything = true
		if f.profile, err = outerfence.MaterializeDarwinJobProfile(f.root, f.paths); err != nil {
			t.Fatal(err)
		}
		if err := f.check(ctx); err != nil {
			t.Errorf("a hire that may read elsewhere: %v", err)
		}
		f.tools += ",task,read_bash,sql"
		if err := f.check(ctx); err == nil || !strings.Contains(err.Error(), "couldn't finish checking the fence on this computer ("+errUnknownTool.Error()) {
			t.Errorf("another tool: %v", err)
		}
		return job{}, errors.New("stopped here")
	}
	env, err := l.d.Invoke(context.Background(), &driver.Engagement{EngagementID: "job", Turn: 1, ModelRequested: jobCheckModel, Workdir: &l.work}, "go")
	if err != nil || env.Error == nil || !strings.Contains(env.Error.Message, "stopped here") || l.model.Outputs() != nil {
		t.Errorf("err %v, error %+v", err, env.Error)
	}
}

func TestNoCopilotJobStartsAfterAFailedQuickCheck(t *testing.T) {
	was := quickCheckJob
	t.Cleanup(func() { quickCheckJob = was })
	quickCheckJob = func(outerfence.QuickCheck, context.Context, outerfence.JobPaths) error {
		return &selfcheck.Problem{Verdict: selfcheck.Fail, Limit: selfcheck.Files, Why: "the fence is open"}
	}
	l := newJobLab(t)
	env, err := l.d.Invoke(context.Background(), &driver.Engagement{EngagementID: "job", Turn: 1, ModelRequested: jobCheckModel, Workdir: &l.work}, "go")
	if err != nil || env.Error == nil || env.Error.Code != driver.CodeLimitCheckFailed || !strings.Contains(env.Error.Message, "the fence is open") || l.model.Outputs() != nil {
		t.Errorf("err %v, error %+v", err, env.Error)
	}
}
