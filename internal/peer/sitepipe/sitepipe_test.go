package sitepipe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
)

const testPipe = "peer-sites-ABCDEFGHIJKLMNOPQRSTUVWXYZ"

func TestMain(m *testing.M) {
	if code, ran := RunHelper(os.Args[1:]); ran {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func TestTheHookAddsTheSitesAndKeepsTheCommand(t *testing.T) {
	const self = `C:\it's here\peer.exe`
	command := "echo \"a  <b>\" 'c' && exit 7\nls"
	for _, tc := range []struct{ name, seat, in, want string }{
		{"codex", forCodex, mustJSON(map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": command}}), command},
		{"agy", forAgy, mustJSON(map[string]any{"toolCall": map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": command, "Cwd": "x"}}}), command},
		{"agy outside its sandbox", forAgy, `{"toolCall":{"args":{"CommandLine":"ls","BypassSandbox":true}}}`, ""},
	} {
		var out bytes.Buffer
		if err := rewrite(strings.NewReader(tc.in), &out, tc.seat, self, testPipe); err != nil {
			t.Fatal(tc.name, err)
		}
		var answer struct {
			Codex struct {
				Decision string `json:"permissionDecision"`
				Input    struct {
					Command string `json:"command"`
				} `json:"updatedInput"`
			} `json:"hookSpecificOutput"`
			Agy map[string]string `json:"overwrite"`
		}
		if err := json.Unmarshal(out.Bytes(), &answer); err != nil {
			t.Fatal(tc.name, err)
		}
		got := answer.Codex.Input.Command + answer.Agy["CommandLine"]
		if tc.want == "" {
			if got != "" {
				t.Errorf("%s: changed to %s", tc.name, got)
			}
			continue
		}
		first, rest, _ := strings.Cut(got, "};")
		if rest != tc.want {
			t.Errorf("%s: the command became %q", tc.name, rest)
		}
		if !strings.Contains(first, `& 'C:\it''s here\peer.exe' `+openVerb+" "+testPipe+" $PID") || strings.Contains(first, "\n") {
			t.Errorf("%s: added %q", tc.name, first)
		}
		if tc.seat == forCodex && answer.Codex.Decision != "allow" || tc.seat == forAgy && len(answer.Agy) != 1 {
			t.Errorf("%s: %s", tc.name, out.String())
		}
	}
}

func mustJSON(v any) string {
	text, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(text)
}

func TestTheLineGoesWherePowerShellAllowsIt(t *testing.T) {
	for _, tc := range []struct{ before, after string }{
		{"", "# list\nls"}, {"", "#Requires -Version 5\nls"}, {"", "params"}, {"", "using_it"},
		{"", "[Console]::WriteLine('x')"}, {"", "'a' | % { $_ }"}, {"", "<# note #> ls"},
		{"param($x)", " $x"}, {" param ($a = ')', [string]$b = \"$(f ')')`\"\")", "\nls"},
		{"# param(\n[CmdletBinding()]\nparam(\n $a, # one )\n $b = @'\n)'\n'@\n)", "\nls"},
		{"using namespace System.IO\n", "ls"}, {"using module 'a;b'; using namespace System\n", "ls"},
		{"using namespace System\nparam($x)", ";ls"},
	} {
		got, err := withSites(tc.before+tc.after, "p", testPipe)
		if err != nil || !strings.HasPrefix(got, tc.before) || !strings.HasSuffix(got, "};"+tc.after) || strings.Count(got, openVerb) != 1 ||
			strings.Count(got, "\n") != strings.Count(tc.before+tc.after, "\n") {
			t.Errorf("%q then %q became %q, %v", tc.before, tc.after, got, err)
		}
	}
	for _, command := range []string{"", " \n", "param($x)", "using namespace System"} {
		if got, err := withSites(command, "p", testPipe); err != nil || got != command {
			t.Errorf("%q became %q, %v", command, got, err)
		}
	}
}

func TestAScriptPeerCannotChangeIsRefusedNotRun(t *testing.T) {
	for _, command := range []string{"param($x", "param($x) begin { 1 } end { 2 }", "process { $_ }", "using module 'a", "<# open"} {
		for seat, in := range map[string]string{
			forCodex: mustJSON(map[string]any{"tool_input": map[string]any{"command": command}}),
			forAgy:   mustJSON(map[string]any{"toolCall": map[string]any{"args": map[string]any{"CommandLine": command}}}),
		} {
			var out bytes.Buffer
			if err := rewrite(strings.NewReader(in), &out, seat, "p", testPipe); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), `"deny"`) || !strings.Contains(out.String(), "named sites") || strings.Contains(out.String(), openVerb) {
				t.Errorf("%s %q: %s", seat, command, out.String())
			}
		}
	}
}

func TestAnotherShellRunsNothing(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	command, err := withSites("echo ran\necho ran", "p", testPipe)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), bash, "-c", command).CombinedOutput()
	if err == nil || strings.Contains(string(out), "\nran") || strings.HasPrefix(string(out), "ran") || !strings.Contains(string(out), onlyPowerShell) {
		t.Errorf("%v: %s", err, out)
	}
}

type witness bool

func (w witness) HookRan() bool { return bool(w) }

func TestAJobWhoseHookNeverRanSaysSo(t *testing.T) {
	for _, tc := range []struct{ hook, commands, want bool }{{false, true, true}, {true, true, false}, {false, false, false}} {
		got := missed(witness(tc.hook), tc.commands, []string{"go.dev"}, "Why.")
		if (len(got) == 1) != tc.want || tc.want && !strings.Contains(got[0].Message, "could not reach go.dev") {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
}

func TestOnlyTheHelpersOwnWordsRunIt(t *testing.T) {
	for _, args := range [][]string{nil, {"ask"}, {hookVerb}, {openVerb, testPipe}, {openVerb, `x\` + testPipe, "1"}, {carryVerb, testPipe + "A", "1"}, {hookVerb, forCodex, "other"}} {
		if _, ran := RunHelper(args); ran {
			t.Errorf("%q ran the helper", args)
		}
	}
}

func TestReasonNamesOnlyAFailureToAdmit(t *testing.T) {
	other := errors.New("exit 1")
	ctx, cancel := context.WithCancelCause(t.Context())
	if got := Reason(ctx, other); got != other {
		t.Errorf("got %v", got)
	}
	cancel(notAdmitted{errors.New("peer could not tie")})
	if got := Reason(ctx, other); got == nil || !strings.Contains(got.Error(), "could not tie") {
		t.Errorf("got %v", got)
	}
	same, _ := (*Job)(nil).Watch(ctx, nil)
	if same != ctx {
		t.Error("a job without a helper got another context")
	}
}

func TestTheRequestBeforeASiteCarriesNothingOfTheJob(t *testing.T) {
	want := "-q -s -I -o NUL --proto =https --noproxy * --resolve go.dev:443:203.0.113.7 https://go.dev/"
	if got := strings.Join(headRequest("go.dev", "203.0.113.7"), " "); got != want {
		t.Errorf("got %s", got)
	}
}

func TestACheckRunsOnceForEachProgram(t *testing.T) {
	root, runs := t.TempDir(), 0
	var told bytes.Buffer
	check := func(program string, reach bool) error {
		return Check(t.Context(), &told, root, program, func(_ context.Context, _ *Model, log func(siteproxy.Event)) error {
			runs++
			if reach {
				log(siteproxy.Event{Host: CheckSite})
			}
			return nil
		})
	}
	for _, tc := range []struct {
		program string
		reach   bool
		runs    int
	}{{"a", false, 1}, {"a", true, 2}, {"a", true, 2}, {"b", true, 3}} {
		if err := check(tc.program, tc.reach); (err == nil) != tc.reach || runs != tc.runs {
			t.Errorf("%+v: %v after %d runs", tc, err, runs)
		}
	}
	if n := strings.Count(told.String(), "\n"); n != 3 {
		t.Errorf("told the user %d times", n)
	}
}
