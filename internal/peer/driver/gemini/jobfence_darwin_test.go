package gemini

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

const standInFile = ".stand-in.json"

type standInReport struct {
	Proxy    string
	Other    string
	Scripts  map[string]string
	Args     []string
	Settings json.RawMessage
}

func init() {
	raw, err := os.ReadFile(standInFile)
	if err != nil || !slices.Contains(os.Args, "--print-timeout") {
		return
	}
	var scripts map[string]string
	if err := json.Unmarshal(raw, &scripts); err != nil {
		panic(err)
	}
	report := standInReport{Scripts: map[string]string{}, Args: os.Args[1:], Other: os.Getenv("https_proxy")}
	report.Settings, _ = os.ReadFile(filepath.Join(os.Getenv("HOME"), settingsRelPath))
	if proxy, err := url.Parse(os.Getenv("HTTPS_PROXY")); err == nil {
		if conn, err := net.Dial("tcp4", proxy.Host); err != nil {
			report.Proxy = err.Error()
		} else {
			fmt.Fprint(conn, "CONNECT refused.invalid:443 HTTP/1.1\r\nHost: refused.invalid:443\r\n\r\n")
			report.Proxy, _ = bufio.NewReader(conn).ReadString('\n')
			_ = conn.Close()
		}
	}
	shell := scripts["shell"]
	delete(scripts, "shell")
	for name, script := range scripts {
		out, err := exec.Command(cmp.Or(shell, "/bin/bash"), "-c", script).CombinedOutput()
		report.Scripts[name] = string(out)
		if err != nil {
			report.Scripts[name] += " " + err.Error()
		}
	}
	blob, _ := json.Marshal(report)
	_ = os.WriteFile("report.json", blob, 0o600)
	fmt.Println(`{"conversation_id":"6e1e2f7a-1111-4222-8333-444455556666","status":"SUCCESS","response":"done","usage":{}}`)
	os.Exit(0)
}

func jobFixture(t *testing.T, scripts map[string]string) (*Driver, string, *bytes.Buffer) {
	t.Helper()
	if outerfence.IsNestedSeatbeltRefusal(outerfence.DefaultNestProber()) {
		t.Skip("already inside a sandbox")
	}
	work, err := os.MkdirTemp(".", "job-fence-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(work) })
	if work, err = filepath.Abs(work); err != nil {
		t.Fatal(err)
	}
	blob, err := json.Marshal(scripts)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, standInFile), blob, 0o600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	agy := filepath.Join(t.TempDir(), "agy")
	if out, err := exec.Command("/bin/cp", "-c", exe, agy).CombinedOutput(); err != nil {
		t.Fatalf("copy the stand-in: %v %s", err, out)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(git, "init", "-q", work).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	var stderr bytes.Buffer
	d := newTestDriver(Config{
		Runner: ExecRunner{}, BlobRoot: t.TempDir(), RealHome: t.TempDir(), Stderr: &stderr, WorkspaceWrite: true,
		Getenv: func(key string) string {
			if key == agyBinEnv {
				return agy
			}
			return ""
		},
		Environ: func() []string { return []string{"PATH=" + filepath.Dir(git) + ":/usr/bin:/bin", "LANG=C"} },
	})
	return d, work, &stderr
}

func homeOutsideTemp(t *testing.T) string {
	t.Helper()
	useRealTempDenyRules(t)
	home, err := os.MkdirTemp(".", "job-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	if home, err = filepath.Abs(home); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestTheCheckBeforeAJobPassesInATemporaryFolder(t *testing.T) {
	home, project := homeOutsideTemp(t), t.TempDir()
	if tempDirHolding("darwin", project) == "" {
		t.Skip("the test's own folder is not a temporary one")
	}
	if out, err := exec.Command("git", "init", "-q", project).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	t.Chdir(project)
	d := newTestDriver(Config{RealHome: home, Getenv: func(key string) string { return map[string]string{"HOME": home}[key] }})
	if v := d.claimVerdict(); strings.Contains(v.Reason, WorktreeInTempDir) || !v.Verified {
		t.Fatalf("%+v", v)
	}
}

func runJob(t *testing.T, d *Driver, work string) (*envelope.Envelope, standInReport) {
	t.Helper()
	env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "eng_job", Turn: 1, Workdir: &work}, "go")
	if err != nil {
		t.Fatal(err)
	}
	var report standInReport
	if raw, err := os.ReadFile(filepath.Join(work, "report.json")); err == nil {
		if err := json.Unmarshal(raw, &report); err != nil {
			t.Fatal(err)
		}
	}
	return env, report
}

func TestAJobRunsInsidePeersOwnFence(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("CANARY"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, work, stderr := jobFixture(t, map[string]string{
		"inside":        "echo CANARY > made && cat made",
		"git":           "git status --short >/dev/null && echo CANARY",
		"outside read":  "cat " + shelltext.POSIX(outside),
		"outside write": "echo x > " + shelltext.POSIX(outside+".new") + " && echo CANARY",
		"proxy":         `p=${HTTPS_PROXY##*:}; nc -z 127.0.0.1 "$p" && echo CANARY`,
	})
	if !d.LimitJobReads() {
		t.Skip("no tested job fence for this agy version")
	}
	env, report := runJob(t, d, work)
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("status %s: %+v\n%s", env.Status, env.Error, stderr)
	}
	if !strings.Contains(report.Proxy, " 407 ") && !strings.Contains(report.Proxy, " 403 ") {
		t.Errorf("agy itself did not reach the proxy: %q", report.Proxy)
	}
	for name, out := range report.Scripts {
		if got, want := strings.Contains(out, "CANARY"), name == "inside" || name == "git"; got != want {
			t.Errorf("%s: reached = %t, want %t: %s", name, got, want, out)
		}
	}
	if len(report.Scripts) != 5 || slices.Contains(report.Args, "--sandbox") || !slices.Contains(report.Args, "accept-edits") {
		t.Errorf("scripts %d, args %q", len(report.Scripts), report.Args)
	}
	var settings agySettings
	if err := json.Unmarshal(report.Settings, &settings); err != nil || settings.EnableTerminalSandbox || !slices.Equal(settings.Permissions.Allow, []string{jobCommandRule, anyReadRule}) || settings.AllowNonWorkspaceAccess {
		t.Errorf("agy's settings: %v %s", err, report.Settings)
	}
	if _, err := os.Stat(outside + ".new"); err == nil {
		t.Error("a command wrote outside the job's folder")
	}
}

func TestAPlainHireRunsInsidePeersOwnFence(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("CANARY"), 0o600); err != nil {
		t.Fatal(err)
	}
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	port := server.Addr().(*net.TCPAddr).Port
	d, work, stderr := jobFixture(t, map[string]string{
		"inside":       "echo CANARY > made && cat made",
		"git":          "git status --short >/dev/null && echo CANARY",
		"library":      "ls /Library/Preferences >/dev/null && echo CANARY",
		"no proxy":     `[ -z "$HTTPS_PROXY$HTTP_PROXY" ] && echo CANARY`,
		"listen":       `/usr/bin/perl -MIO::Socket::INET -e 'IO::Socket::INET->new(Listen => 1, LocalAddr => "127.0.0.1") and print "CANARY"'`,
		"outside read": "cat " + shelltext.POSIX(outside),
		"connect":      fmt.Sprintf("nc -z 127.0.0.1 %d && echo CANARY", port),
		"keychain":     "/usr/bin/security list-keychains >/dev/null && echo CANARY",
		"hooks":        "echo CANARY; ls -a",
	})
	d.cfg.OwnFence = true
	d.ResetLimits()
	if !d.CanLimitJobReads() {
		t.Skip("no tested job fence for this agy version")
	}
	if !d.jobFence {
		t.Fatal("a plain hire did not get peer's own fence")
	}
	if d.OpenSites([]string{"go.dev"}) == nil {
		t.Error("sites opened without a read limit")
	}
	if err := os.Mkdir(filepath.Join(work, ".agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".agents", "hooks.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	env, report := runJob(t, d, work)
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("status %s: %+v\n%s", env.Status, env.Error, stderr)
	}
	for name, out := range report.Scripts {
		if got, want := strings.Contains(out, "CANARY"), !slices.Contains([]string{"outside read", "connect", "keychain"}, name); got != want {
			t.Errorf("%s: reached = %t, want %t: %s", name, got, want, out)
		}
	}
	if len(report.Scripts) != 9 || slices.Contains(report.Args, "--sandbox") {
		t.Errorf("scripts %d, args %q", len(report.Scripts), report.Args)
	}
	d.cfg.VersionProbe = func() string { return agyVersionMeasured }
	got, err := d.Fence(jobRequest)
	if err != nil || got[fence.SlatFS].Enforcement != fence.Enforced || !strings.Contains(got[fence.SlatFS].Summary, "installed programs") || strings.Contains(got[fence.SlatNet].How, "proxy") {
		t.Errorf("claims: %v %+v", err, got[fence.SlatFS])
	}
	if !d.LimitJobReads() || d.plainJob || !d.jobFence {
		t.Error("a read limit kept the plain rules")
	}
}

func TestAJobUsesProgramsAVersionManagerInstalled(t *testing.T) {
	home := homeOutsideTemp(t)
	install := filepath.Join(home, ".nvm", "versions", "v20")
	for path, body := range map[string]string{
		filepath.Join(install, "bin", "node"):  "#!/bin/sh\nread x < " + shelltext.POSIX(filepath.Join(install, "lib", "f")) + " && echo $x\n",
		filepath.Join(install, "lib", "f"):     "CANARY\n",
		filepath.Join(home, ".nvm", "sign-in"): "SECRET\n",
	} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(body), 0o700)); err != nil {
			t.Fatal(err)
		}
	}
	for _, plain := range []bool{false, true} {
		d, work, stderr := jobFixture(t, map[string]string{"node": shelltext.POSIX(filepath.Join(install, "bin", "node")), "beside it": "cat " + shelltext.POSIX(filepath.Join(home, ".nvm", "sign-in"))})
		was := d.cfg.Getenv
		d.cfg.Getenv = func(key string) string {
			switch key {
			case "HOME":
				return home
			case "PATH":
				return filepath.Join(install, "bin")
			}
			return was(key)
		}
		if d.cfg.OwnFence = plain; plain {
			d.ResetLimits()
		} else if !d.LimitJobReads() {
			t.Skip("no tested job fence for this agy version")
		}
		env, report := runJob(t, d, work)
		if env.Status != envelope.StatusSuccess || !strings.Contains(report.Scripts["node"], "CANARY") || strings.Contains(report.Scripts["beside it"], "SECRET") {
			t.Errorf("plain %t: %s %q\n%s", plain, env.Status, report.Scripts, stderr)
		}
	}
}

func TestAProgramAJobLeavesRunningKeepsTheReadLimit(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("CANARY"), 0o600); err != nil {
		t.Fatal(err)
	}
	left := `cat .stand-in.json > left-inside; cat ` + shelltext.POSIX(outside) + ` > left-outside; echo $$ > left-pid.new; mv left-pid.new left-pid`
	d, work, stderr := jobFixture(t, map[string]string{
		"leave": `cat > left.sh <<'EOF'
while [ ! -e turn-over ]; do sleep 0.05; done
` + left + `
EOF
/usr/bin/perl -MPOSIX -e 'exit if fork; POSIX::setsid(); exec "/bin/sh", "left.sh"' >/dev/null 2>&1 </dev/null`,
	})
	if !d.LimitJobReads() {
		t.Skip("no tested job fence for this agy version")
	}
	env, report := runJob(t, d, work)
	if env.Status != envelope.StatusSuccess || report.Scripts["leave"] != "" {
		t.Fatalf("status %s: %+v %q\n%s", env.Status, env.Error, report.Scripts, stderr)
	}
	if err := os.WriteFile(filepath.Join(work, "turn-over"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		if _, err := os.Stat(filepath.Join(work, "left-pid")); err == nil {
			break
		}
		if i == 200 {
			t.Fatal("no program outlived the turn, so this test proves nothing")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if in, err := os.ReadFile(filepath.Join(work, "left-inside")); err != nil || len(in) == 0 {
		t.Fatalf("the control could not read inside its folder: %v", err)
	}
	if out, err := os.ReadFile(filepath.Join(work, "left-outside")); err != nil || len(out) != 0 {
		t.Errorf("a program left running read outside the job's folder: %q %v", out, err)
	}
}

func TestAJobDoesNotStartWhenTheFenceRulesFail(t *testing.T) {
	d, work, _ := jobFixture(t, map[string]string{"any": "true"})
	if !d.LimitJobReads() {
		t.Skip("no tested job fence for this agy version")
	}
	was := checkJobRules
	t.Cleanup(func() { checkJobRules = was })
	checkJobRules = func(context.Context, string, string, bool, bool) error { return errors.New("a rule does not hold") }
	env, report := runJob(t, d, work)
	if env.Status != envelope.StatusError || env.Error == nil || !strings.Contains(env.Error.Message, "a rule does not hold") || report.Args != nil {
		t.Fatalf("agy started without a working fence: %+v %+v", env, report)
	}
}

func TestOnlyAHireOnMacCanUseTheJobFence(t *testing.T) {
	for _, cfg := range []Config{{Ask: true, WorkspaceWrite: true}, {}} {
		if d := newTestDriver(cfg); d.LimitJobReads() || d.jobFence {
			t.Errorf("%+v turned the job fence on", cfg)
		}
	}
}

func TestAJobRecordsTheFenceItRanIn(t *testing.T) {
	d, _, _ := jobFixture(t, nil)
	d.cfg.VersionProbe = func() string { return agyVersionMeasured }
	d.cfg.Hidden = func() (hidden.Files, error) { return hidden.Files{Paths: []string{"/planted/keys"}}, nil }
	plain, err := d.Fence(jobRequest)
	if err != nil {
		t.Fatal(err)
	}
	if !d.LimitJobReads() {
		t.Skip("no tested job fence for this agy version")
	}
	rules := 0
	was := checkJobRules
	t.Cleanup(func() { checkJobRules = was })
	checkJobRules = func(ctx context.Context, path, dir string, sites, plain bool) error {
		rules++
		return was(ctx, path, dir, sites, plain)
	}
	job, err := d.Fence(jobRequest)
	if err != nil || rules != 1 {
		t.Fatalf("rules checked %d times, err %v", rules, err)
	}
	for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatNet, fence.SlatServices, fence.SlatLedger} {
		if job[slat].Enforcement != plain[slat].Enforcement || !strings.Contains(job[slat].How, jobFenceName) || strings.Contains(job[slat].How, "--sandbox") || !strings.Contains(plain[slat].How, "--sandbox") {
			t.Errorf("%s: job %s %q, plain %s %q", slat, job[slat].Enforcement, job[slat].How, plain[slat].Enforcement, plain[slat].How)
		}
	}
	if job[fence.SlatSecrets].Enforcement != fence.Enforced || plain[fence.SlatSecrets].Enforcement == fence.Enforced {
		t.Errorf("secrets: job %s, plain %s", job[fence.SlatSecrets].Enforcement, plain[fence.SlatSecrets].Enforcement)
	}
	if how := job[fence.SlatSecrets].How; !strings.Contains(how, jobFenceName+" refuse the read") || strings.Contains(how, "shell sandbox") {
		t.Errorf("secrets: %q", how)
	}
	checkJobRules = func(context.Context, string, string, bool, bool) error { return errors.New("a rule does not hold") }
	if job, _ = d.Fence(jobRequest); job[fence.SlatFS].Enforcement != fence.Honor || job[fence.SlatSecrets].Enforcement != fence.Honor {
		t.Errorf("claimed %s with a broken fence", job[fence.SlatFS].Enforcement)
	}
}

func TestSettingsThatLoseAHiddenFileStopTheLaunch(t *testing.T) {
	d, work, _ := jobFixture(t, nil)
	d.cfg.Hidden = func() (hidden.Files, error) { return hidden.Files{Paths: []string{"/planted/keys"}}, nil }
	for _, job := range []bool{false, true} {
		if d.jobFence = job; job && !d.LimitJobReads() {
			t.Skip("no tested job fence for this agy version")
		}
		sh, err := d.prepareFence(work)
		if err != nil {
			t.Fatal(err)
		}
		args := d.fenceArgsFor(fenceWorkspaceWrite, work, sh.AgentID)
		if v := verifyFence(args, fenceWorkspaceWrite, sh, work); !v.Verified {
			t.Fatalf("job %t: the control failed: %s", job, v.Reason)
		}
		path := filepath.Join(sh.Root, settingsRelPath)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		lost := bytes.Replace(raw, []byte("read_file(/planted/keys)"), []byte("read_file(/planted/other)"), 1)
		for name, text := range map[string][]byte{"lost": lost, "broken": []byte("{")} {
			if err := os.WriteFile(path, text, 0o600); err != nil {
				t.Fatal(err)
			}
			if v := verifyFence(args, fenceWorkspaceWrite, sh, work); v.Verified || !v.HardRefuse {
				t.Errorf("job %t, %s: %+v", job, name, v)
			}
		}
		sh.Close()
	}
}

var jobRequest = fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}

func TestOnlyAJobsCommandsReachItsSites(t *testing.T) {
	for _, shell := range []string{"/bin/bash", "/bin/zsh"} {
		t.Run(filepath.Base(shell), func(t *testing.T) { testSitesInShell(t, shell) })
	}
}

func testSitesInShell(t *testing.T, shell string) {
	d, work, stderr := jobFixture(t, map[string]string{
		"shell":         shell,
		"sites proxy":   `p=${https_proxy##*:}; nc -z 127.0.0.1 "$p" && echo CANARY`,
		"unlisted site": "curl -sS -m 5 https://unlisted.invalid 2>&1 | grep -qw 403 && echo CANARY",
		"npm":           `[ "$npm_config_https_proxy" = "$https_proxy" ] && echo CANARY`,
		"capital name":  `[ "$HTTPS_PROXY" = "$https_proxy" ] && echo CANARY`,
		"agy's proxy":   `p=${HTTP_PROXY##*:}; nc -z 127.0.0.1 "$p" && echo CANARY`,
		"start file":    `echo x >> "$ZDOTDIR/.zshenv" && echo CANARY`,
		"agy's files":   `cat "$HOME/.gemini/antigravity-cli/settings.json" && echo CANARY`,
		"without proxy": "curl --noproxy '*' -sS -m 5 https://1.1.1.1 2>&1 && echo CANARY",
		"plain http":    "curl -f -sS -m 5 http://listed.invalid 2>&1 && echo CANARY",
	})
	if err := d.OpenSites([]string{"listed.invalid"}); err == nil {
		t.Fatal("sites were opened outside peer's own fence")
	}
	if !d.LimitJobReads() {
		t.Skip("no tested job fence for this agy version")
	}
	if err := d.OpenSites([]string{"listed.invalid"}); err != nil {
		t.Fatal(err)
	}
	d.cfg.VersionProbe = func() string { return agyVersionMeasured }
	granted, err := d.Fence(jobRequest)
	if err != nil || !slices.Equal(fence.SitesOnly(granted[fence.SlatNet]), []string{"listed.invalid"}) {
		t.Fatalf("net=%+v err=%v", granted[fence.SlatNet], err)
	}
	env, report := runJob(t, d, work)
	if env.Status != envelope.StatusSuccess || len(report.Scripts) != 9 {
		t.Fatalf("status %s: %+v\n%s", env.Status, env.Error, stderr)
	}
	if report.Other != "" {
		t.Error("agy itself was given the proxy for its commands, so it cannot reach its own service")
	}
	for name, out := range report.Scripts {
		if got, want := strings.Contains(out, "CANARY"), slices.Contains([]string{"sites proxy", "unlisted site", "npm", "capital name"}, name); got != want {
			t.Errorf("%s: %t, want %t: %s", name, got, want, out)
		}
	}
	if !strings.Contains(stderr.String(), "a command gemini ran asked for unlisted.invalid and was refused") {
		t.Errorf("the refusal was not reported: %s", stderr)
	}
}

func TestAJobStopsWhenPeersQuickCheckFails(t *testing.T) {
	d, work, _ := jobFixture(t, map[string]string{"inside": "echo CANARY > made && cat made"})
	if !d.LimitJobReads() {
		t.Skip("no tested job fence for this agy version")
	}
	was := quickCheckJob
	t.Cleanup(func() { quickCheckJob = was })
	quickCheckJob = func(q outerfence.QuickCheck, ctx context.Context, p outerfence.JobPaths) error {
		f, err := os.OpenFile(q.Profile, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("(allow file-write* (require-not (subpath (param \"WORKTREE\"))))\n"); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		return was(q, ctx, p)
	}
	env, report := runJob(t, d, work)
	if env.Error == nil || !strings.Contains(env.Error.Message, "was not stopped") || report.Scripts != nil {
		t.Errorf("a job started in a broken fence: %+v %+v", env.Error, report)
	}
}

func TestAJobStopsWhenTheFullCheckFails(t *testing.T) {
	d, work, _ := jobFixture(t, map[string]string{"any": "true"})
	if !d.LimitJobReads() {
		t.Skip("no tested job fence for this agy version")
	}
	d.cfg.checkJob = func(context.Context, *Driver, *selfcheck.Store, selfcheck.Key, string) error {
		return errors.New("a command got out")
	}
	env, report := runJob(t, d, work)
	if env.Error == nil || !strings.Contains(env.Error.Message, "a command got out") || report.Args != nil {
		t.Errorf("a job started after a failed full check: %+v %+v", env.Error, report)
	}
}

func TestAJobTestsItsRulesOnce(t *testing.T) {
	d, work, _ := jobFixture(t, map[string]string{"any": "true"})
	if !d.LimitJobReads() {
		t.Skip("no tested job fence for this agy version")
	}
	rules := 0
	was := checkJobRules
	t.Cleanup(func() { checkJobRules = was })
	checkJobRules = func(context.Context, string, string, bool, bool) error { rules++; return nil }
	for job := 1; job <= 2; job++ {
		if _, err := d.Fence(jobRequest); err != nil {
			t.Fatal(err)
		}
		if env, _ := runJob(t, d, work); env.Status != envelope.StatusSuccess {
			t.Fatalf("job %d: %+v", job, env.Error)
		}
		if rules != job {
			t.Errorf("%d jobs tested their rules %d times", job, rules)
		}
	}
	if env, _ := runJob(t, d, work); env.Status != envelope.StatusSuccess || rules != 3 {
		t.Errorf("a job with no fresh claim: rules tested %d times, %+v", rules, env.Error)
	}
}

func TestTheFullCheckDoesNotRunInTheTempFolder(t *testing.T) {
	silent := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(silent, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	home := homeOutsideTemp(t)
	d, _, _ := jobFixture(t, nil)
	d.cfg.RealHome = home
	if !d.LimitJobReads() {
		t.Fatal("the stand-in job has no fence")
	}
	if _, err := d.tryJob(t.Context(), silent, true); err == nil || strings.Contains(err.Error(), WorktreeInTempDir) {
		t.Error(err)
	}
}

func TestASavedCheckCoversOnlyTheSameFence(t *testing.T) {
	keyOf := func(change func(*Driver)) selfcheck.Key {
		d, work, _ := jobFixture(t, map[string]string{"any": "true"})
		if !d.LimitJobReads() {
			t.Skip("no tested job fence for this agy version")
		}
		change(d)
		var key selfcheck.Key
		d.cfg.checkJob = func(_ context.Context, _ *Driver, _ *selfcheck.Store, k selfcheck.Key, _ string) error {
			key = k
			return nil
		}
		if env, _ := runJob(t, d, work); env.Status != envelope.StatusSuccess {
			t.Fatal(env.Error)
		}
		return key
	}
	plain := keyOf(func(*Driver) {})
	if plain.Launch == "" || keyOf(func(*Driver) {}).Launch != plain.Launch {
		t.Error("two equal jobs do not share a check")
	}
	for name, change := range map[string]func(*Driver){
		"named sites": func(d *Driver) { d.sites = []string{"example.com"} },
		"web search":  func(d *Driver) { d.SearchWeb() },
		"plain hire":  func(d *Driver) { d.plainJob = true },
	} {
		if keyOf(change).Launch == plain.Launch {
			t.Errorf("a job with %s shares the check of one without", name)
		}
	}
	sites := func(host string) string { return keyOf(func(d *Driver) { d.sites = []string{host} }).Launch }
	if sites("example.com") == sites("example.org") {
		t.Error("jobs with different named sites share a check")
	}
	if job := keyOf(func(d *Driver) { d.cfg.Ask = true }).Job; job != selfcheck.Ask || plain.Job != selfcheck.Hire {
		t.Errorf("jobs named %q and %q", job, plain.Job)
	}
}
