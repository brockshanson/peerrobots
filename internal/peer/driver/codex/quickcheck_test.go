package codex

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

const standInVar = "PEER_STAND_IN_SANDBOX"

func init() {
	record := os.Getenv(standInVar)
	at := slices.Index(os.Args, "sandbox")
	if record == "" || at < 0 {
		return
	}
	err := os.WriteFile(record, []byte(strings.Join(append(os.Args[1:], os.Getenv("CODEX_HOME")), "\n")), 0o600)
	cmd := exec.Command(os.Args[at+2], os.Args[at+3:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := errors.Join(err, cmd.Run()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func TestCodexsQuickCheckRunsPeerInCodexsSandbox(t *testing.T) {
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	place := filepath.Join(t.TempDir(), "a'; b $(c)")
	work, record, mine := filepath.Join(place, "work"), filepath.Join(place, "record"), filepath.Join(place, "mine")
	if err := errors.Join(os.MkdirAll(work, 0o700), os.WriteFile(mine, []byte("x"), 0o600)); err != nil {
		t.Fatal(err)
	}
	getenv := func(name string) string {
		if name == "HOME" || strings.HasPrefix(name, "XDG_") {
			return place
		}
		return ""
	}
	try := func(program string, write, web bool) error {
		d := New(Config{WorkspaceWrite: write, Getenv: getenv, CodexHome: filepath.Join(place, ".codex"),
			Hidden: func() (hidden.Files, error) { return hidden.Files{Paths: []string{mine}}, nil }})
		d.platform, d.web = "windows", web
		env := append(os.Environ(), standInVar+"="+record, "HOME="+place, "CODEX_HOME="+filepath.Join(place, ".codex"))
		return quickCheck(t.Context(), d, launchPlan{program: program, env: env, write: write, job: jobReads{dir: work}})
	}
	for _, write := range []bool{false, true} {
		var problem *selfcheck.Problem
		if err := try(program, write, false); !errors.As(err, &problem) || problem.Verdict != selfcheck.Fail || !strings.Contains(err.Error(), "Codex didn't keep this job from changing files outside its folder") {
			t.Errorf("write %t, a sandbox that stops nothing: %v", write, err)
		}
		raw, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		args := strings.Split(string(raw), "\n")
		at := slices.Index(args, "sandbox")
		extends := map[bool]string{false: `extends=":read-only"`, true: `extends=":workspace"`}[write]
		if at < 0 || args[at+1] != "--" || args[at+3] != "__check-fence" || !strings.Contains(string(raw), extends) ||
			!strings.Contains(string(raw), strconv.Quote(mine)+`="deny"`) || !strings.Contains(string(raw), `windows.sandbox="mxc"`) {
			t.Errorf("write %t: %q", write, args)
		}
		if home := args[len(args)-1]; !strings.Contains(home, "peer-codex-quick-") {
			t.Errorf("the check used the job's own Codex folder: %s", home)
		}
	}
	var problem *selfcheck.Problem
	if err := try(filepath.Join(place, "none"), false, false); !errors.As(err, &problem) || problem.Verdict != selfcheck.CantFinish || !strings.Contains(err.Error(), "couldn't finish checking Codex") {
		t.Errorf("a Codex that does not start: %v", err)
	}
	if err := try(filepath.Join(place, "none"), false, true); err != nil {
		t.Errorf("an ask without commands: %v", err)
	}
	if left, err := filepath.Glob(filepath.Join(work, "*")); err != nil || len(left) != 0 {
		t.Errorf("left in the job's folder: %v %v", left, err)
	}
}
