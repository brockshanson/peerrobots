package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

type roleTestLauncher struct {
	askJSONTestLauncher
	seat   driver.SeatID
	reach  driver.LaunchReach
	starts *int
}

func (l *roleTestLauncher) Seat() driver.SeatID             { return l.seat }
func (l *roleTestLauncher) LaunchReach() driver.LaunchReach { return l.reach }
func (l *roleTestLauncher) Fence(req fence.Request) (fence.Profile, error) {
	granted := fence.Profile{}
	for _, s := range fence.AllSlats {
		granted[s] = fence.SlatProfile{Mode: req[s], Enforcement: fence.Enforced}
	}
	net := granted[fence.SlatNet]
	for _, name := range []fence.SubClaimName{fence.SubNetLocal, fence.SubNetMediated} {
		net.SubClaims = append(net.SubClaims, fence.SubClaim{Name: name, Mode: net.Mode, Enforcement: fence.Enforced, EnforcedBy: fence.EnforcerPeer})
	}
	granted[fence.SlatNet] = net
	return granted, nil
}
func (l *roleTestLauncher) Invoke(ctx context.Context, e *driver.Engagement, request string) (*envelope.Envelope, error) {
	*l.starts++
	return l.askJSONTestLauncher.Invoke(ctx, e, request)
}

func roleHarness(t *testing.T, hire bool) (starts *int, root string) {
	t.Helper()
	_, _, _, root = briefHarness(t, hire, "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	starts = new(int)
	resolver := func(reach driver.LaunchReach) func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
			return &roleTestLauncher{askJSONTestLauncher: askJSONTestLauncher{mode: "success"}, seat: driver.SeatID(seat), reach: reach, starts: starts}, model, effort, nil
		}
	}
	resolveAskLauncher = resolver(driver.LaunchReach{RunsCommands: true})
	resolveHireLauncher = resolver(driver.LaunchReach{WritesWorkdir: true, RunsCommands: true})
	wasInstalled := agentInstalled
	agentInstalled = func(string) bool { return true }
	t.Cleanup(func() { agentInstalled = wasInstalled })
	return starts, root
}

func useVendorSandbox(t *testing.T, configHome string) {
	t.Helper()
	dir := filepath.Join(configHome, "peerrobots")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "policy.yaml"), []byte("secrets: anything\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeConfigFile(t *testing.T, name, body string) {
	t.Helper()
	dir, err := role.Dir(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runPeer(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	out, errout := newTestOutput(t), newTestOutput(t)
	code = run(args, out, errout)
	return code, readTestFile(t, out), readTestFile(t, errout)
}

func wantNoState(t *testing.T, root string, starts *int) {
	t.Helper()
	for _, dir := range []string{"registry", "blobs", "envelopes", "scratch", "events"} {
		if _, err := os.Stat(filepath.Join(root, dir)); !os.IsNotExist(err) {
			t.Fatalf("a refused launch left %s (err=%v)", dir, err)
		}
	}
	if *starts != 0 {
		t.Fatal("a refused launch started a peer")
	}
}

const readBoundRole = `---
name: reader
description: Reads the worktree only.
needs: []
limits:
  read: worktree
  write: none
  web: off
  net: none
  services: none
  ledger: none
  secrets: none
---
Read only what you were given.
`

func TestAskWithRoleSendsThePersonaAndRecordsIt(t *testing.T) {
	starts, root := roleHarness(t, false)
	code, out, errout := runPeer(t, "ask", "codex", "is this right?", "--role", "critic")
	if code != exitOK || *starts != 1 {
		t.Fatalf("exit %d starts %d stderr %s", code, *starts, errout)
	}
	if !strings.Contains(out, "## Your role\nYou look for the ways this fails.") || !strings.Contains(out, "is this right?") {
		t.Fatalf("request = %q", out)
	}
	rows, err := listMultiRows(filepath.Join(root, "registry"))
	if err != nil || len(rows) != 1 || rows[0].Role == nil || rows[0].Role.Name != "critic" {
		t.Fatalf("rows = %+v err=%v", rows, err)
	}
}

func TestRoleRefusalsLeaveNoState(t *testing.T) {
	for name, tc := range map[string]struct {
		hire bool
		args []string
		exit int
		code string
		text string
	}{
		"ask read limit":      {args: []string{"ask", "codex", "q", "--role", "reader"}, exit: exitRefused, code: role.CodeLimitNotHeld, text: "read limit is worktree; codex can reach anything"},
		"ask need":            {args: []string{"ask", "codex", "q", "--role", "builder"}, exit: exitRefused, code: role.CodeNeedUnmet, text: "runs on"},
		"panel with one role": {args: []string{"ask", "--voice", "codex:@critic", "--voice", "gemini:@reader", "q"}, exit: exitRefused, code: role.CodeLimitNotHeld},
		"seat list":           {args: []string{"ask", "codex,gemini", "q", "--role", "reader"}, exit: exitRefused, code: role.CodeLimitNotHeld},
		"detached ask":        {args: []string{"ask", "codex", "q", "--role", "reader", "--detach"}, exit: exitRefused, code: role.CodeLimitNotHeld},
		"hire":                {hire: true, args: []string{"hire", "codex", "q", "--role", "critic"}, exit: exitRefused, code: role.CodeLimitNotHeld, text: "codex can reach worktree"},
		"detached hire":       {hire: true, args: []string{"hire", "codex", "q", "--role", "critic", "--detach"}, exit: exitRefused, code: role.CodeLimitNotHeld},
		"unknown role":        {args: []string{"ask", "codex", "q", "--role", "nobody"}, exit: exitUsage, text: "nobody"},
		"role twice":          {args: []string{"ask", "codex", "q", "--role", "critic", "--role", "critic"}, exit: exitUsage, text: "only once"},
		"role with voice":     {args: []string{"ask", "--voice", "codex:x", "--voice", "gemini:y", "q", "--role", "critic"}, exit: exitUsage, text: "--voice codex:@critic"},
		"role with net":       {args: []string{"ask", "codex", "q", "--role", "critic", "--net", "allow"}, exit: exitUsage, text: "--net is not a flag"},
		"role unfenced hire":  {hire: true, args: []string{"hire", "codex", "q", "--role", "builder", "--unfenced"}, exit: exitUsage, text: "cannot be combined"},
	} {
		t.Run(name, func(t *testing.T) {
			starts, root := roleHarness(t, tc.hire)
			writeConfigFile(t, "roles/reader.md", readBoundRole)
			code, _, errout := runPeer(t, tc.args...)
			errout = strings.Join(strings.Fields(errout), " ")
			if code != tc.exit || !strings.Contains(errout, tc.code) || !strings.Contains(errout, tc.text) {
				t.Fatalf("exit %d, want %d with %q and %q; stderr %s", code, tc.exit, tc.code, tc.text, errout)
			}
			wantNoState(t, root, starts)
			if tc.hire {
				if out, err := exec.Command("git", "worktree", "list", "--porcelain").CombinedOutput(); err != nil || strings.Count(string(out), "worktree ") != 1 {
					t.Fatalf("worktrees after a refusal: %s err=%v", out, err)
				}
			}
		})
	}
}

func TestPolicyRefusesWithNoRole(t *testing.T) {
	tight := "read: anything\nwrite: none\nweb: off\nnet: none\nservices: none\nledger: none\nsecrets: none\n"
	t.Run("hire over the policy", func(t *testing.T) {
		starts, root := roleHarness(t, true)
		writeConfigFile(t, "policy.yaml", tight)
		code, _, errout := runPeer(t, "hire", "codex", "q")
		if code != exitRefused || !strings.Contains(errout, role.CodePolicyNotHeld) {
			t.Fatalf("exit %d stderr %s", code, errout)
		}
		wantNoState(t, root, starts)
	})
	t.Run("ask inside the policy", func(t *testing.T) {
		starts, _ := roleHarness(t, false)
		writeConfigFile(t, "policy.yaml", tight)
		if code, _, errout := runPeer(t, "ask", "codex", "q"); code != exitOK || *starts != 1 {
			t.Fatalf("exit %d starts %d stderr %s", code, *starts, errout)
		}
	})
	t.Run("ask with network", func(t *testing.T) {
		starts, root := roleHarness(t, false)
		for _, args := range [][]string{{"--net", "allow"}, {"--net=allow"}, {"--net", "deny"}} {
			if code, _, errout := runPeer(t, append([]string{"ask", "codex", "q"}, args...)...); code != exitUsage || !strings.Contains(errout, "net: [go.dev]") {
				t.Fatalf("%v: exit %d stderr %s", args, code, errout)
			}
		}
		wantNoState(t, root, starts)
		if code, _, errout := runPeer(t, "ask", "codex", "--", "--net"); code != exitOK || *starts != 1 {
			t.Fatalf("a question that is just --net: exit %d stderr %s", code, errout)
		}
	})
	t.Run("broken policy", func(t *testing.T) {
		starts, root := roleHarness(t, false)
		writeConfigFile(t, "policy.yaml", "wriet: none\n")
		code, out, errout := runPeer(t, "ask", "codex", "q", "--json")
		if code != exitUsage || !strings.Contains(errout, roleInvalidCode) || !strings.Contains(out, roleInvalidCode) || !strings.Contains(errout, "wriet") {
			t.Fatalf("exit %d stdout %s stderr %s", code, out, errout)
		}
		wantNoState(t, root, starts)
	})
}

func TestVoiceRoleAndIdempotencyKey(t *testing.T) {
	starts, root := roleHarness(t, false)
	setAskKeyRoot(t, root)
	code, out, errout := runPeer(t, "ask", "--voice", "codex:@critic", "--voice", "gemini:Plain reader", "q", "--json", "--idempotency-key", "k")
	if code != exitOK || *starts != 2 {
		t.Fatalf("exit %d starts %d stderr %s", code, *starts, errout)
	}
	panel, err := decodeAskPanel([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if got := *voiceAnswer(panel.Voices[0]); !strings.Contains(got, "You look for the ways this fails.") {
		t.Fatalf("role voice request = %q", got)
	}
	if got := *voiceAnswer(panel.Voices[1]); !strings.Contains(got, "Plain reader") || strings.Contains(got, "You look for") {
		t.Fatalf("plain voice request = %q", got)
	}
	var roles []*registry.RoleRecord
	rows, err := listMultiRows(filepath.Join(root, "registry"))
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Role != nil {
			roles = append(roles, row.Role)
		}
	}
	if len(roles) != 1 || roles[0].Name != "critic" {
		t.Fatalf("recorded roles = %+v", roles)
	}
	code, _, errout = runPeer(t, "ask", "--voice", "codex:@critic@other-model", "--voice", "gemini:Plain reader", "q", "--json", "--idempotency-key", "k")
	if code != exitUsage || *starts != 2 {
		t.Fatalf("a changed voice reused the key: exit %d starts %d stderr %s", code, *starts, errout)
	}
	raw, _ := json.Marshal(askIdemVoice{Seat: "codex"})
	if strings.Contains(string(raw), "role") {
		t.Fatalf("a voice with no role changed its digest input: %s", raw)
	}
}

func TestRoleCommands(t *testing.T) {
	starts, root := roleHarness(t, false)
	writeConfigFile(t, "roles/reader.md", readBoundRole)
	writeConfigFile(t, "roles/broken.md", "no front matter")
	code, out, errout := runPeer(t, "role", "list")
	for _, want := range []string{"builder", "critic", "reader", "broken           does not load"} {
		if code != exitOK || !strings.Contains(out, want) {
			t.Fatalf("list exit %d lacks %q: %s %s", code, want, out, errout)
		}
	}
	if code, out, _ = runPeer(t, "role", "show", "reader"); code != exitOK || out != readBoundRole {
		t.Fatalf("show exit %d: %q", code, out)
	}
	code, out, _ = runPeer(t, "role", "check", "critic", "--json")
	var got roleCheckOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != exitOK {
		t.Fatalf("check exit %d err %v: %s", code, err, out)
	}
	for _, f := range got.Fits {
		if f.Runs != (f.Verb == "ask") {
			t.Errorf("critic on %s %s: %+v", f.Verb, f.Seat, f)
		}
	}
	if code, out, _ = runPeer(t, "role", "check", "reader"); code != exitRefused || !strings.Contains(out, "refused: read limit is worktree") {
		t.Fatalf("check reader exit %d: %s", code, out)
	}
	for _, args := range [][]string{{"role"}, {"role", "show"}, {"role", "check", "a", "b"}, {"role", "frob"}, {"role", "list", "--nope"}} {
		if code, _, _ := runPeer(t, args...); code != exitUsage {
			t.Errorf("%v exit %d, want %d", args, code, exitUsage)
		}
	}
	wantNoState(t, root, starts)
}

func TestAHireRefusedInTheBackgroundShowsWhy(t *testing.T) {
	starts, root := roleHarness(t, true)
	t.Setenv("PEER_HIRE_NO_BEAD", "1")
	old := startHireWorkerProcess
	t.Cleanup(func() { startHireWorkerProcess = old })
	startHireWorkerProcess = func(cmd *exec.Cmd) error {
		cmd.Process = &os.Process{Pid: os.Getpid()}
		return nil
	}
	code, out, errout := runPeer(t, "hire", "codex", "q", "--detach")
	id := strings.TrimSpace(out)
	if code != exitOK || !strings.HasPrefix(id, "eng_") {
		t.Fatalf("exit %d stdout %s stderr %s", code, out, errout)
	}
	writeConfigFile(t, "policy.yaml", "read: anything\nwrite: none\nweb: off\nnet: none\nservices: none\nledger: none\nsecrets: none\n")
	if code, _, errout := runPeer(t, "__hire-worker", id); code != exitOK {
		t.Fatalf("worker exit %d stderr %s", code, errout)
	}
	if *starts != 0 {
		t.Fatal("the worker started the peer")
	}
	for _, args := range [][]string{{"result", id}, {"result", id, "--json"}, {"status", id}} {
		_, out, errout := runPeer(t, args...)
		if got := out + errout; !strings.Contains(got, role.CodePolicyNotHeld) || strings.Contains(got, "nothing recorded") {
			t.Errorf("peer %v hides the reason (state in %s):\n%s", args, root, got)
		}
	}
}

func TestDefinedRoleRunsOrIsRefusedBeforeAnything(t *testing.T) {
	define := func(name, write, web string) string {
		limits := role.UnstatedLimits()
		limits["write"], limits["web"], limits["ledger"] = write, web, "none"
		return role.Definition{Name: name, Description: "One call.", Persona: "Try to break it.", Limits: limits}.Text()
	}
	tight := role.UnstatedLimits()
	tight["write"] = "none"
	for name, tc := range map[string]struct {
		args   []string
		caller string
		exit   int
		code   string
	}{
		"past a plain launch":  {args: []string{"--define-role=" + define("tester", "scratch", "on"), "--role", "tester"}, exit: exitRefused, code: role.CodeOverCaller},
		"past its caller":      {args: []string{"--define-role=" + define("tester", "scratch", "off"), "--role", "tester"}, caller: tight.Summary(), exit: exitRefused, code: role.CodeOverCaller},
		"a built-in name":      {args: []string{"--define-role=" + define("critic", "scratch", "off"), "--role", "critic"}, exit: exitUsage},
		"defined but not used": {args: []string{"--define-role=" + define("tester", "scratch", "off")}, exit: exitUsage},
		"defined twice":        {args: []string{"--define-role=" + define("tester", "scratch", "off"), "--define-role=" + define("tester", "none", "off"), "--role", "tester"}, exit: exitUsage},
		"not a role file":      {args: []string{"--define-role=be nice", "--role", "tester"}, exit: exitUsage},
	} {
		t.Run(name, func(t *testing.T) {
			starts, root := roleHarness(t, false)
			t.Setenv(role.EnvCallerID, "")
			t.Setenv(role.EnvCallerLimits, tc.caller)
			code, out, errout := runPeer(t, append([]string{"ask", "codex", "q", "--json"}, tc.args...)...)
			if code != tc.exit || !strings.Contains(out, tc.code) {
				t.Fatalf("exit %d, want %d\n%s%s", code, tc.exit, out, errout)
			}
			wantNoState(t, root, starts)
		})
	}
	starts, _ := roleHarness(t, false)
	if code, out, errout := runPeer(t, "ask", "codex", "q", "--define-role="+define("tester", "scratch", "off"), "--role", "tester"); code != exitOK || *starts != 1 {
		t.Fatalf("a role inside every limit did not run: exit %d, starts %d\n%s%s", code, *starts, out, errout)
	}
}

func TestServerLimitsRefuseADefinedRoleWithoutAModelCall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX program names and PATH")
	}
	root := t.TempDir()
	binary := filepath.Join(root, "peer")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	buildNativeSeat(t, filepath.Join(bin, "codex"), nativeSeatConfig{ArtifactText: "answer", ResponseText: "answer"})
	most := role.UnstatedLimits()
	most["write"] = "scratch"
	limits := limitsFile(t, most)
	env := []string{"HOME=" + root, "PATH=" + bin + ":/usr/bin:/bin", "PEERROBOTS_DIR=" + filepath.Join(root, "state"), "XDG_CONFIG_HOME=" + filepath.Join(root, "config"), "TMPDIR=" + root}
	t.Cleanup(func() {
		agyfreeze.SweepStale(root, "peer-seat-frozen-", func(int) bool { return false })
	})
	call := func(write string) string {
		stated := role.UnstatedLimits()
		stated["write"] = write
		request, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "peer_ask", "arguments": map[string]any{
			"seat": "codex", "request": "q", "role": "tester", "detach": true,
			"define_roles": []role.Definition{{Name: "tester", Description: "One call.", Persona: "Try to break it.", Needs: []string{}, Limits: stated}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(binary, "mcp-serve", "--limits", limits)
		cmd.Dir = root
		cmd.Env = env
		cmd.Stdin = strings.NewReader(string(request) + "\n")
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	over := "write is worktree; its caller is allowed scratch"
	if out := call("worktree"); !strings.Contains(out, over) {
		t.Fatalf("a role one notch above the server's limits: %s", out)
	}
	if _, err := os.Stat(filepath.Join(root, "state", "registry")); !os.IsNotExist(err) {
		t.Fatalf("the refused role left a record: %v", err)
	}
	out := call("scratch")
	if strings.Contains(out, "its caller is allowed") || strings.Contains(out, "usage_error") || strings.Contains(out, "unknown flag") {
		t.Fatalf("a role at the server's limits met them as a refusal: %s", out)
	}
	id := regexp.MustCompile(`eng_[0-9a-z]+`).FindString(out)
	if id == "" || strings.Contains(out, `"isError":true`) {
		t.Fatalf("the accepted role started no job: %s", out)
	}
	wait := exec.Command(binary, "wait", id, "--timeout", "60s")
	wait.Dir, wait.Env = root, env
	if out, err := wait.CombinedOutput(); err != nil {
		t.Fatalf("the accepted role's job did not finish: %v %s", err, out)
	}
}

func TestRoleImportSavesOnlyWhenAskedAndNeverReplaces(t *testing.T) {
	_, root := roleHarness(t, false)
	t.Setenv(role.EnvCallerID, "")
	t.Setenv(role.EnvCallerLimits, "")
	agent := filepath.Join(root, "reviewer.md")
	if err := os.WriteFile(agent, []byte("---\nname: reviewer\ndescription: Reviews.\ntools: Read, Grep\n---\nReview it.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := role.Dir(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	saved := filepath.Join(dir, "roles", "reviewer.md")
	if code, out, errout := runPeer(t, "role", "import", agent); code != exitOK || !strings.Contains(out, "write: scratch") {
		t.Fatalf("import: exit %d\n%s%s", code, out, errout)
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Fatalf("import saved a role without --save: %v", err)
	}
	t.Setenv(role.EnvCallerID, "eng_01arz3ndektsv4rrffq69g5fav")
	t.Setenv(role.EnvCallerLimits, role.UnstatedLimits().Summary())
	if code, _, _ := runPeer(t, "role", "import", agent, "--save"); code != exitUsage {
		t.Fatalf("a peer saved a role: exit %d", code)
	}
	t.Setenv(role.EnvCallerID, "")
	if code, _, _ := runPeer(t, "role", "import", agent, "--save"); code != exitUsage {
		t.Fatalf("a caller under limits saved a role: exit %d", code)
	}
	t.Setenv(role.EnvCallerLimits, "")
	if code, out, errout := runPeer(t, "role", "import", agent, "--save"); code != exitOK {
		t.Fatalf("--save: exit %d\n%s%s", code, out, errout)
	}
	before, err := os.ReadFile(saved)
	if err != nil {
		t.Fatal(err)
	}
	if code, _, _ := runPeer(t, "role", "import", agent, "--save"); code != exitUsage {
		t.Fatalf("a second --save: exit %d", code)
	}
	if after, _ := os.ReadFile(saved); string(after) != string(before) {
		t.Fatal("import replaced a saved role")
	}
}
