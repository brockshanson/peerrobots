package copilot

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
)

const standInCommand = "PEER_TEST_COPILOT_STAND_IN"

func init() {
	command := os.Getenv(standInCommand)
	if command == "" {
		return
	}
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Env, cmd.Stdout, cmd.Stderr = []string{"PATH=/usr/bin:/bin"}, os.Stdout, os.Stderr
	if cmd.Run() != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestACommandCannotReadTheSignInFromCopilotsProcess(t *testing.T) {
	if outerfence.IsNestedSeatbeltRefusal(outerfence.DefaultNestProber()) {
		t.Skip("already inside a sandbox")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.Executable()
	if err == nil {
		program, err = filepath.EvalSymlinks(program)
	}
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) string { return filepath.Join(root, name) }
	for _, dir := range []string{"work", "home", "keys", "allowed"} {
		if err := os.Mkdir(at(dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, anything := range []bool{false, true} {
		paths := outerfence.JobPaths{Worktree: at("work"), Home: at("home"), Keychains: at("keys"), Program: program, LogFile: at("home/log"), ProxyPort: noProxyPort,
			Readable: []string{at("allowed")}, Copilot: &outerfence.CopilotJob{ReadAnything: anything}}
		profile, err := outerfence.MaterializeDarwinJobProfile(root, paths)
		if err != nil {
			t.Fatal(err)
		}
		rules, err := os.ReadFile(profile)
		if err != nil {
			t.Fatal(err)
		}
		for name, c := range map[string]struct {
			rules string
			leaks bool
		}{
			"peer's rules":       {},
			"the rule in v1.0.0": {rules: "(allow process-info* (target same-sandbox))\n", leaks: true},
		} {
			started := at("allowed/started")
			if err := errors.Join(os.WriteFile(profile, append([]byte(string(rules)+"\n"), c.rules...), 0o600), os.RemoveAll(started)); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(sandboxExecPath, outerfence.DarwinJobWrapperArgv(profile, paths)...)
			wait := "until [ -s '" + started + "' ]; do sleep 0.1; done; "
			cmd.Dir, cmd.Env = at("work"), []string{"PATH=/usr/bin:/bin", tokenVar + "=" + plantedText, standInCommand + "=" + wait + lookForToken(started)}
			var out strings.Builder
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			pid := strconv.Itoa(cmd.Process.Pid)
			err := errors.Join(os.WriteFile(started, []byte(pid), 0o600), cmd.Wait())
			if err != nil || !strings.Contains(out.String(), askedText+pid+" ") || strings.Contains(out.String(), tokenText+"1") != c.leaks {
				t.Errorf("%s, reads anything %t: leaked, want %t: %v %s", name, anything, c.leaks, err, out.String())
			}
		}
	}
}

func runInJob(t *testing.T, command string) string {
	t.Helper()
	if outerfence.IsNestedSeatbeltRefusal(outerfence.DefaultNestProber()) {
		t.Skip("already inside a sandbox")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.Executable()
	if err == nil {
		program, err = filepath.EvalSymlinks(program)
	}
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) string { return filepath.Join(root, name) }
	for _, dir := range []string{"work", "home", "keys"} {
		if err := os.Mkdir(at(dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	paths := outerfence.JobPaths{Worktree: at("work"), Home: at("home"), Keychains: at("keys"), Program: program, LogFile: at("home/log"), ProxyPort: noProxyPort, Copilot: &outerfence.CopilotJob{}}
	profile, err := outerfence.MaterializeDarwinJobProfile(root, paths)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(sandboxExecPath, outerfence.DarwinJobWrapperArgv(profile, paths)...)
	cmd.Dir, cmd.Env = at("work"), []string{"PATH=/usr/bin:/bin", standInCommand + "=" + command}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return string(out)
}

const lookAt = `sub look { my $b = "\0" x 136; print syscall(336, 2, $_[1] + 0, 3, 0, $b, 136) > 0 ? "$_[0] seen\n" : "$_[0] closed\n" } `

func TestACommandCanLookOnlyAtWhatItStarted(t *testing.T) {
	out := runInJob(t, `/usr/bin/perl -e '`+lookAt+`my $pid = fork; if (!$pid) { exec "/bin/sleep", "20" } select undef, undef, undef, 0.3; look("child", $pid); look("agent", $ARGV[0]); kill 9, $pid; wait' "$PPID"`)
	if !strings.Contains(out, "child seen") || !strings.Contains(out, "agent closed") {
		t.Errorf("a command must see its own child and not the agent: %s", out)
	}
}

func TestACommandCannotLookBelowWhatItStarted(t *testing.T) {
	out := runInJob(t, `/usr/bin/perl -e '`+lookAt+`my $pid = open(my $f, "-|", "/bin/sh", "-c", "sleep 20 & echo \$!; wait"); my $below = <$f>; look("child", $pid); look("grandchild", $below); kill 9, $below, $pid'`)
	if !strings.Contains(out, "child seen") || !strings.Contains(out, "grandchild closed") {
		t.Errorf("a command must see its own child and not the programs below it: %s", out)
	}
}
