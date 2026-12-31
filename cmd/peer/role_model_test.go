package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

const modelRole = `---
name: chooser
description: Names its models.
needs: []
model: {codex: from-role, claude: opus}
effort: {codex: low}
limits:
  write: scratch
  web: off
  net: none
  services: none
  ledger: none
---
Choose.
`

func TestWhoChoosesTheModel(t *testing.T) {
	r, err := role.Parse([]byte(modelRole))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := role.Parse([]byte(strings.Replace(modelRole, "model: {codex: from-role, claude: opus}\neffort: {codex: low}\n", "", 1)))
	if err != nil {
		t.Fatal(err)
	}
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	both := env(map[string]string{"PEER_MODEL_CODEX": "from-env", "PEER_EFFORT_CODEX": "medium", "PEER_MODEL_GEMINI": "gemini-env"})
	for _, tc := range []struct {
		name, seat, model, effort string
		role                      *role.Role
		getenv                    func(string) string
		wantModel, wantEffort     string
		notes                     string
	}{
		{"the call wins", "codex", "from-call", "high", r, both, "from-call", "high", ""},
		{"the role beats the environment", "codex", "", "", r, both, "from-role", "low", "role chooser chose codex from-role low effort"},
		{"the call names only the model", "codex", "from-call", "", r, both, "from-call", "low", "role chooser chose codex low effort"},
		{"the call names only the effort", "codex", "", "high", r, both, "from-role", "high", "role chooser chose codex from-role"},
		{"a role without a model", "codex", "", "", plain, both, "from-env", "medium", ""},
		{"no role", "codex", "", "", nil, both, "from-env", "medium", ""},
		{"an agent the role does not name", "gemini", "", "", r, both, "gemini-env", "", ""},
	} {
		var notes bytes.Buffer
		_, model, effort, err := resolveRoleLauncher(resolveAskLauncher, tc.role, tc.seat, tc.model, tc.effort, tc.getenv, &notes)
		if err != nil || model != tc.wantModel || effort != tc.wantEffort {
			t.Errorf("%s: %q %q %v, want %q %q", tc.name, model, effort, err, tc.wantModel, tc.wantEffort)
		}
		if got := strings.TrimSpace(notes.String()); tc.notes == "" && got != "" || !strings.HasSuffix(got, tc.notes) {
			t.Errorf("%s: printed %q, want %q", tc.name, got, tc.notes)
		}
	}
}

func TestARolesModelReachesTheAgentAndThePolicy(t *testing.T) {
	var asked []string
	setup := func(t *testing.T, hire bool, policy string) (*int, string) {
		starts, root := roleHarness(t, hire)
		asked = nil
		for _, resolver := range []*func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error){&resolveAskLauncher, &resolveHireLauncher} {
			next := *resolver
			*resolver = func(seat, model, effort string, getenv func(string) string, w io.Writer) (driver.Launcher, string, string, error) {
				asked = append(asked, seat+"/"+model+"/"+effort)
				return next(seat, model, effort, getenv, w)
			}
		}
		writeConfigFile(t, "roles/chooser.md", modelRole)
		if policy != "" {
			writeConfigFile(t, "policy.yaml", policy)
		}
		return starts, root
	}
	defined := strings.NewReplacer("name: chooser", "name: fresh", "  ledger: none\n", "  ledger: none\n  read: anything\n  secrets: anything\n").Replace(modelRole)
	for name, tc := range map[string]struct {
		args   []string
		policy string
		want   string
	}{
		"an ask":              {args: []string{"ask", "codex", "q", "--role", "chooser"}, want: "codex/from-role/low"},
		"a flag":              {args: []string{"ask", "codex", "q", "--role", "chooser", "--model", "mine"}, want: "codex/mine/low"},
		"a voice":             {args: []string{"ask", "--voice", "codex:@chooser", "--voice", "claude:@chooser", "q"}, want: "codex/from-role/low claude/opus/"},
		"a voice's own model": {args: []string{"ask", "--voice", "codex:@chooser@mine", "--voice", "claude:x", "q"}, want: "codex/mine/low claude//"},
		"an agent-made role":  {args: []string{"ask", "codex", "q", "--define-role=" + defined, "--role", "fresh"}, want: "codex/from-role/low"},
		"inside the policy":   {args: []string{"ask", "codex", "q", "--role", "chooser"}, policy: "model: {codex: [x, from-role]}\n", want: "codex/from-role/low"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _ = setup(t, false, tc.policy)
			code, out, errout := runPeer(t, tc.args...)
			if code != exitOK || !strings.HasPrefix(strings.Join(asked, " "), tc.want) {
				t.Errorf("exit %d, asked for %q, want %q\n%s%s", code, asked, tc.want, out, errout)
			}
		})
	}
	const cap = "model: {codex: [allowed]}\n"
	for name, tc := range map[string]struct {
		hire bool
		args []string
		text string
	}{
		"the role":           {args: []string{"ask", "codex", "q", "--role", "chooser"}, text: `codex model is "from-role"; policy.yaml allows allowed`},
		"the flag":           {args: []string{"ask", "codex", "q", "--model", "mine"}, text: `"mine"`},
		"no choice":          {args: []string{"ask", "codex", "q"}, text: "which model codex would use"},
		"one voice":          {args: []string{"ask", "--voice", "codex:@chooser", "--voice", "claude:x", "q"}, text: `"from-role"`},
		"in the background":  {args: []string{"ask", "codex", "q", "--role", "chooser", "--detach"}, text: `"from-role"`},
		"an agent-made role": {args: []string{"ask", "codex", "q", "--define-role=" + defined, "--role", "fresh"}, text: `"from-role"`},
		"a hire":             {hire: true, args: []string{"hire", "codex", "q", "--model", "mine"}, text: `"mine"`},
	} {
		t.Run("over the policy: "+name, func(t *testing.T) {
			starts, root := setup(t, tc.hire, cap)
			code, out, errout := runPeer(t, tc.args...)
			got := strings.Join(strings.Fields(out+errout), " ")
			if code != exitRefused || !strings.Contains(got, role.CodeModelOverPolicy) || !strings.Contains(got, tc.text) {
				t.Errorf("exit %d\n%s\nwant %q", code, got, tc.text)
			}
			wantNoState(t, root, starts)
		})
	}
	t.Run("peer role check", func(t *testing.T) {
		setup(t, false, "model: {codex: [allowed], claude: opus}\n")
		_, out, _ := runPeer(t, "role", "check", "chooser")
		for _, want := range []string{"codex from-role, claude opus", "codex low", "codex model allowed", `codex model is "from-role"`} {
			if !strings.Contains(strings.Join(strings.Fields(out), " "), want) {
				t.Errorf("no %q in\n%s", want, out)
			}
		}
	})
}

func TestAReviewOfAHiddenFileIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("patterns do not work on native Windows")
	}
	repo := reviewGitFixture(t, 0)
	t.Chdir(repo)
	launcher, stdout, stderr := reviewHarness(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writeConfigFile(t, "policy.yaml", "hidden: {also: [\"DELETED.*\"]}\n")
	if out, err := exec.Command("git", "-C", repo, "show", "--stat").CombinedOutput(); err != nil || !strings.Contains(string(out), "deleted.txt") {
		t.Fatalf("the fixture no longer deletes the file: %v %s", err, out)
	}
	code := runAsk([]string{"codex", "review", "--review", "HEAD~1", "--review-diff-only"}, stdout, stderr)
	if text := readTestFile(t, stderr); code != exitUsage || launcher.calls != 0 || !strings.Contains(text, `deleted.txt is hidden by "DELETED.*"`) {
		t.Errorf("exit %d, %d calls: %s", code, launcher.calls, text)
	}
	if _, err := os.Stat(filepath.Join(repo, "deleted.txt")); err == nil {
		t.Error("the fixture still has the file")
	}
}
