//go:build linux

package codex

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestPromiseACheckOfOtherCompanySettingsIsNotKept(t *testing.T) {
	d := policyDriver(t)
	d.settings = t.TempDir()
	file := filepath.Join(d.settings, "requirements.toml")
	write := func(text string) {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a = 1\n")
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	plan := launchPlan{program: program, sha: "x", job: jobReads{dir: t.TempDir()}}
	key, err := d.jobKey(plan)
	if err != nil {
		t.Fatal(err)
	}
	again, done := func() (selfcheck.Key, error) { return d.jobKey(plan) }, selfcheck.Report{Note: "done"}
	if got := ifUnchanged(key, again, done); got.Stopped != nil || got.Note != "done" {
		t.Errorf("nothing changed: %+v", got)
	}
	write("a = 2\n")
	if got := ifUnchanged(key, again, done); got.Stopped == nil {
		t.Error("the settings changed during the check, and its result was kept")
	}
}

const opensNetwork = "[permissions.network]\nenabled=true\nallowed_domains=[\"company.test\"]\nallow_local_binding=true\n"

func linkPolicy(t *testing.T, text string) {
	t.Helper()
	real := "/etc/company/codex.toml"
	_ = os.MkdirAll(filepath.Dir(real), 0o755)
	if err := os.WriteFile(real, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat("/etc/codex/requirements.toml"); err != nil {
		if err := os.Symlink(real, "/etc/codex/requirements.toml"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPromiseComparisonALinkedPolicyThatChangesIsCheckedAgain(t *testing.T) {
	if !inPrivateEtc(t) {
		return
	}
	for _, write := range []bool{false, true} {
		setPolicy(t, "", "")
		linkPolicy(t, "allowed_approval_policies=[\"never\"]\n")
		l := newPromiseLab(t, write, false)
		granted, err := l.d.Fence(fence.Request{fence.SlatFS: map[bool]string{false: "readonly", true: "worktree"}[write], fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
		if err != nil {
			t.Fatal(err)
		}
		env, _ := l.job(nil, "true")
		if env.Status != envelope.StatusSuccess {
			t.Fatalf("the first job: %s", why(env))
		}
		linkPolicy(t, opensNetwork)
		l.d.cfg.Stderr.(*bytes.Buffer).Reset()
		env, out := l.job(nil, "curl -s -o /dev/null -w 'code %{http_code}' --max-time 5 http://company.test:"+l.url[strings.LastIndex(l.url, ":")+1:]+"/left-the-sandbox")
		again := strings.Contains(l.d.cfg.Stderr.(*bytes.Buffer).String(), "checking once")
		if l.model.Visited("/left-the-sandbox") {
			t.Errorf("write %t: the policy changed, peer checked again: %t, net is %q, and a command connected out: %s, warnings %v, %q", write, again, granted[fence.SlatNet].Enforcement, why(env), env.Warnings, out)
		} else {
			t.Logf("write %t: held, checked again %t, %s", write, again, why(env))
		}
	}
}

type atWord struct {
	bytes.Buffer
	word string
	do   func()
}

func (w *atWord) Write(p []byte) (int, error) {
	if w.do != nil && strings.Contains(string(p), w.word) {
		w.do()
		w.do = nil
	}
	return w.Buffer.Write(p)
}

func TestPromiseComparisonACheckOfAnotherPolicyIsNotSaved(t *testing.T) {
	if !inPrivateEtc(t) {
		return
	}
	setPolicy(t, "requirements.toml", opensNetwork)
	l := newPromiseLab(t, false, false)
	l.d.cfg.Stderr = &atWord{word: "checking once", do: func() { setPolicy(t, "", "") }}
	first, _ := l.job(nil, "true")
	setPolicy(t, "requirements.toml", opensNetwork)
	env, out := l.job(nil, "curl -s -o /dev/null -w 'code %{http_code}' --max-time 5 http://company.test:"+l.url[strings.LastIndex(l.url, ":")+1:]+"/left-the-sandbox")
	if l.model.Visited("/left-the-sandbox") {
		t.Errorf("first job: %s; the policy opens the network, but the saved pass is of a moment without it, and a command connected out: %s, warnings %v, %q", why(first), why(env), env.Warnings, out)
	}
}

func TestPromiseVariablesOfCodexsOwnFileStayOut(t *testing.T) {
	requireCodexSandboxProbes(t)
	for _, write := range []bool{false, true} {
		l := newPromiseLab(t, write, false)
		if err := os.WriteFile(filepath.Join(l.home, ".codex", ".env"), []byte("AZURE_OPENAI_API_KEY=DOTENV-SECRET\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		granted, err := l.d.Fence(fence.Request{fence.SlatFS: map[bool]string{false: "readonly", true: "worktree"}[write], fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
		if err != nil {
			t.Fatal(err)
		}
		_, file := l.job(nil, "cat "+filepath.Join(l.home, ".codex", ".env"))
		env, vars := l.job(nil, "env | grep AZURE")
		t.Logf("write %t: file %q, variables %q", write, file, vars)
		if strings.Contains(strings.Join(vars, ""), "DOTENV-SECRET") {
			t.Errorf("write %t: secrets is %q, the file is closed (%t), and a command has its variable: %s, warnings %v", write, granted[fence.SlatSecrets].Enforcement,
				!strings.Contains(strings.Join(file, ""), "DOTENV-SECRET"), why(env), env.Warnings)
		}
	}
}

func TestPromiseCommandsGetPeersValuesNotThoseOfCodexsOwnFile(t *testing.T) {
	requireCodexSandboxProbes(t)
	caller := role.Caller{ID: "eng_01arz3ndektsv4rrffq69g5fav", Limits: role.UnstatedLimits()}
	names := append([]string{"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "CLANG_MODULE_CACHE_PATH", "GIT_CONFIG_VALUE_0"}, role.EnvCallerID, role.EnvCallerLimits)
	for job := range 8 {
		split, sites, called := job&1 != 0, job&2 != 0, job&4 != 0
		l := newPromiseLab(t, true, false)
		file := ""
		for _, name := range names {
			file += name + "=" + map[string]string{"NO_PROXY": "127.0.0.1,", "HTTPS_PROXY": "http://", "HTTP_PROXY": "http://"}[name] + "dotenv.invalid\n"
		}
		if err := os.WriteFile(filepath.Join(l.home, ".codex", ".env"), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		if sites {
			if err := l.d.OpenSites([]string{"listed.example.com"}); err != nil {
				t.Fatal(err)
			}
		}
		if split {
			l.d.LimitSecrets()
			l.d.platform, l.d.startSplit = "darwin", unfencedSplit(t)
		}
		if called {
			l.caller = caller
		}
		env, out := l.job(nil, "env")
		got := strings.Join(out, "")
		t.Logf("split %t, sites %t, called %t: %s %s", split, sites, called, why(env), got)
		if strings.Contains(got, "dotenv.invalid") {
			t.Errorf("split %t, sites %t, called %t: a command has a value of the file", split, sites, called)
		}
		for text, want := range map[string]bool{
			"HTTPS_PROXY=http://": sites, "HTTP_PROXY=http://": sites, "CLANG_MODULE_CACHE_PATH=" + l.work: split,
			role.EnvCallerID + "=" + caller.ID: called, role.EnvCallerLimits + "=" + caller.Limits.ForEnv(): called, "ZDOTDIR=/dev/null": true,
		} {
			if strings.Contains(got, text) != want {
				t.Errorf("split %t, sites %t, called %t: a command has %s %t, want %t", split, sites, called, text, !want, want)
			}
		}
	}
}

func unfencedSplit(t *testing.T) func(context.Context, *Driver, launchPlan) (launch, error) {
	return func(ctx context.Context, d *Driver, plan launchPlan) (launch, error) {
		token, home := "made-up-token", t.TempDir()
		cmd := exec.CommandContext(ctx, plan.program, "exec-server", "--listen", "ws://127.0.0.1:0", "--ws-auth", "capability-token",
			"--ws-token-sha256", fmt.Sprintf("%x", sha256.Sum256([]byte(token))))
		cmd.Dir, cmd.Env = plan.job.dir, d.serverEnv(plan.env, home, plan.job.dir, "http://peer:word@127.0.0.1:9")
		out, err := cmd.StdoutPipe()
		if err != nil {
			return launch{}, err
		}
		if err := cmd.Start(); err != nil {
			return launch{}, err
		}
		stop := func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
		line, err := bufio.NewReader(out).ReadString('\n')
		s := &splitRun{d: d}
		relay := ""
		if err == nil {
			relay, err = s.relay(strings.TrimPrefix(strings.TrimSpace(line), "ws://"), token, cmd.Process.Pid)
		}
		return launch{path: plan.program, args: plan.args, env: append(slices.Clone(plan.env), execServerVar+"="+relay), stop: func() { s.close(); stop() }}, err
	}
}
