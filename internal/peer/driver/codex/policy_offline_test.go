//go:build linux

package codex

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

const (
	policyCaseVar = "PEER_TEST_INSIDE_POLICY"
	readList      = "[permissions.filesystem]\ndeny_read = [\"~/.aws\"]\n"
	neverAsk      = "allowed_approval_policies = [\"never\"]\n"
)

var policyCases = map[string]struct {
	file          string
	breaks        bool
	verdict       selfcheck.Verdict
	noted, denied bool
	says          []string
}{
	"none":                {verdict: selfcheck.Pass},
	"list-and-approval":   {file: neverAsk + readList, verdict: selfcheck.Pass, noted: true},
	"list":                {file: readList, verdict: selfcheck.Pass, noted: true},
	"modes":               {file: neverAsk + "allowed_sandbox_modes = [\"read-only\", \"workspace-write\"]\n", verdict: selfcheck.Pass, noted: true},
	"a-broken-rule":       {file: neverAsk + readList, breaks: true, verdict: selfcheck.Fail},
	"a-broken-rule-alone": {file: readList, breaks: true, verdict: selfcheck.Fail},
	"profiles":            {file: "default_permissions = \":read-only\"\n[allowed_permission_profiles]\n\":read-only\" = true\n", says: []string{"`allowed_permission_profiles`", companyPolicyFile}},
	"covers-peers-files":  {file: "[permissions.filesystem]\ndeny_read = [\"~/.local/share/peerrobots\"]\n", says: []string{"peerrobots", companyPolicyFile, "company policy for Codex"}},
	"garbled":             {file: "allowed_approval_policies = [\"never\"\n", says: []string{companyPolicyFile}},
	"no-access":           {file: neverAsk, denied: true, says: []string{companyPolicyFile}},
}

func TestRealCodexUnderACompanyPolicy(t *testing.T) {
	requireCodexSandboxProbes(t)
	if os.Getenv(policyCaseVar) != "" {
		checkUnderPolicy(t, os.Getenv(policyCaseVar))
		return
	}
	for name, c := range policyCases {
		t.Run(name, func(t *testing.T) {
			etc := filepath.Join(t.TempDir(), "etc")
			if out, err := exec.Command("cp", "-r", "--no-preserve=mode,ownership", "/etc", etc).CombinedOutput(); err != nil && !strings.Contains(string(out), "ermission denied") {
				t.Fatalf("%v %s", err, out)
			}
			if err := os.RemoveAll(filepath.Join(etc, "codex")); err != nil {
				t.Fatal(err)
			}
			if c.file != "" {
				if err := errors.Join(os.Mkdir(filepath.Join(etc, "codex"), 0o755), os.WriteFile(filepath.Join(etc, "codex", "requirements.toml"), []byte(c.file), 0o644)); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("unshare", "--user", "--map-current-user", "--mount", "--keep-caps", "sh", "-c", `mount --bind "$0" /etc && exec setpriv --inh-caps=-all --ambient-caps=-all "$@"`,
				etc, os.Args[0], "-test.run=^TestRealCodexUnderACompanyPolicy$", "-test.v")
			cmd.Env = append(os.Environ(), policyCaseVar+"="+name)
			if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS") {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
}

func checkUnderPolicy(t *testing.T, name string) {
	c := policyCases[name]
	if c.denied {
		if err := os.Chmod(companyPolicyFile, 0); err != nil {
			t.Fatal(err)
		}
	}
	pinned, err := driver.PinCodexSeatExecutable("codex", ExecRunner{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pinned.Close() })
	program := pinned.Path()
	if c.breaks {
		program = filepath.Join(t.TempDir(), "codex")
		script := `#!/bin/bash
args=()
for a in "$@"; do
  a=${a//'/hidden"="deny"'/'/hidden"="read"'}
  args+=("${a//'":minimal"="read"'/'":minimal"="read","REAL"="read"'}")
done
exec 'REAL/codex' "${args[@]}"
`
		script = strings.ReplaceAll(script, "REAL", filepath.Dir(pinned.Path()))
		if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, write := range []bool{false, true} {
		home, work := t.TempDir(), t.TempDir()
		getenv := func(name string) string { return map[string]string{"HOME": home}[name] }
		t.Cleanup(func() {
			_ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: filepath.Join(filepath.Dir(outerfence.ResultsDir(getenv, home)), "seats")})
		})
		env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TERM=dumb"}
		d := New(Config{Stderr: &bytes.Buffer{}, WorkspaceWrite: write, Getenv: getenv, Environ: func() []string { return env },
			CodexHome: filepath.Join(home, ".codex"), BlobRoot: t.TempDir(), Hidden: func() (hidden.Files, error) {
				return hidden.Files{Paths: []string{filepath.Join(home, ".aws")}}, nil
			}})
		if write && !d.LimitJobReads() || !write && !d.ReadProject() {
			t.Fatal("the read limit was refused")
		}
		plan := launchPlan{model: DefaultModel, program: program, source: pinned.Source(), sha: pinned.SHA256(), env: d.spawnEnv(env), write: write,
			job: jobReads{dir: work, project: &project.View{Place: project.Place{Dir: work}}}}
		for turn := range 2 {
			d.checkNote = ""
			err := checkJob(t.Context(), d, plan)
			d.FinishKeeping()
			verdict, said := selfcheck.Pass, ""
			var problem *selfcheck.Problem
			if errors.As(err, &problem) {
				verdict, said = problem.Verdict, err.Error()
			}
			if verdict != c.verdict || (d.checkNote != "") != c.noted {
				t.Errorf("write %t, turn %d: %v, note %q, %v", write, turn, verdict, d.checkNote, err)
			}
			for _, want := range c.says {
				if !strings.Contains(said, want) {
					t.Errorf("write %t: %q does not name %s", write, said, want)
				}
			}
			t.Logf("write %t: %v %s", write, verdict, said)
		}
	}
}
