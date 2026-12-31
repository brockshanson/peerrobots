//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/mcpinspector"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/team"
)

type releaseRun struct {
	*closeoutE2EFixture
	calls  string
	config string
}

type seatStart struct{ Match, ID, Limits, Dir, Diff string }

func (r *releaseRun) starts(t *testing.T) []seatStart {
	t.Helper()
	if r.calls == "" {
		return nil
	}
	b, err := os.ReadFile(r.calls)
	if err != nil {
		t.Fatal(err)
	}
	var got []seatStart
	for _, line := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var s seatStart
		if err := json.Unmarshal(line, &s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	return got
}

func (r *releaseRun) file(t *testing.T, name, text string) string {
	t.Helper()
	path := filepath.Join(r.config, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (r *releaseRun) run(t *testing.T, code int, args ...string) string {
	t.Helper()
	out, _ := r.runWithDiagnostics(t, code, args...)
	return out
}

func (r *releaseRun) runWithDiagnostics(t *testing.T, code int, args ...string) (string, string) {
	t.Helper()
	cmd := exec.Command(r.binary, args...)
	cmd.Dir, cmd.Env = r.repo, r.env
	var diag bytes.Buffer
	cmd.Stderr = &diag
	out, err := cmd.Output()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
		t.Fatalf("peer %s: want exit %d, got %v\n%s\n%.2300s\nstarts: %+v", args[0], code, err, diag.String(), out, r.starts(t))
	}
	return string(out), diag.String()
}

func releaseRole(name string) role.Definition {
	limits := role.UnstatedLimits()
	limits["write"], limits["ledger"] = "scratch", "none"
	if name == "author" {
		limits["write"], limits["ledger"] = "worktree", "write"
	}
	return role.Definition{Name: name, Needs: []string{}, Description: "Fixture " + name + ".", Persona: "Act as the fixture " + name + ".", Limits: limits}
}

func teamBlock(reply string) string {
	return "```peer-team\n" + reply + "\n```"
}

const fixtureChange = "Median of 2 and 4 is 3.\n"

func newReleaseRun(t *testing.T, binary string) *releaseRun {
	t.Helper()
	path := filepath.Join(t.TempDir(), "starts.jsonl")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	cfg := nativeSeatConfig{
		CallLog: path, CommitMessage: "test: document the even median",
		Replies: []nativeSeatReply{
			{When: "Act as the fixture lead.", Text: teamBlock(`{"launch":[{"member":"builder","request":"Document the median."}]}`)},
			{When: "## builder#1 answered", Text: teamBlock(`{"launch":[{"member":"reviewer","request":"Review the new example.","review":"builder#1"}]}`)},
			{When: "## reviewer#1 answered", Text: teamBlock(`{"launch":[{"member":"judge","request":"Check the review against the patch.","review":"builder#1"}]}`)},
			{When: "## judge#1 answered", Text: teamBlock(`{"done":"Change reviewed and judged. Ready for a human review."}`)},
			{When: "Act as the fixture author.", Text: "Added an even-length example.", File: "median.md", Change: fixtureChange},
			{When: "Act as the fixture reviewer.", Text: "The example covers an even length."},
			{When: "Act as the fixture judge.", Text: "The two middle values average to 3."},
			{When: "Act as the fixture analyst.", Text: "Two middle values are 2 and 4."},
			{When: "Act as the fixture checker.", Text: "Their arithmetic mean is 3."},
		},
	}
	fx := newCommandFixture(t, binary, &cfg)
	return &releaseRun{closeoutE2EFixture: fx, calls: path, config: filepath.Join(filepath.Dir(fx.repo), "config", "peerrobots")}
}

const fixtureTeam = `name: median
description: Check a worked example.
starts: 7
lead: {seat: codex, role: lead}
members:
  builder: {run: hire, seat: codex, role: author}
  reviewer: {run: ask, seat: codex, role: reviewer}
  judge: {run: ask, seat: codex, role: judge}
`

func (r *releaseRun) team(t *testing.T) team.Report {
	t.Helper()
	for _, name := range []string{"lead", "author", "reviewer", "judge"} {
		r.file(t, "roles/"+name+".md", releaseRole(name).Text())
	}
	r.file(t, "teams/median.yaml", fixtureTeam)
	before := r.gitOutput(t, "rev-parse", "HEAD")
	baseCalls := len(r.starts(t))
	if got := r.peerJSON(t, r.binary, "team", "check", "median", "--json"); got["runs"] != true || len(closeoutMapSlice(t, got, "fits")) != 4 || len(r.starts(t)) != baseCalls {
		t.Fatalf("team check: %v", got)
	}
	var report team.Report
	if err := json.Unmarshal([]byte(r.run(t, 0, "team", "run", "median", "Document the median and check it.", "--json")), &report); err != nil {
		t.Fatal(err)
	}
	calls := r.starts(t)[baseCalls:]
	if report.Outcome != "done" || report.Used != 7 || report.Starts != 7 || len(report.Steps) != 7 || len(calls) != 7 {
		t.Fatalf("unexpected budget or work: %+v; starts %+v", report, calls)
	}
	lead := report.Steps[0].ID
	var patch []byte
	for i, name := range []string{"lead", "builder", "lead", "reviewer", "lead", "judge", "lead"} {
		s, log := report.Steps[i], calls[i]
		if s.Start != i+1 || s.Member != name || s.Problem != "" || s.Refused != "" || s.ID == "" || s.ID != log.ID {
			t.Fatalf("step %d: %+v, call %+v", i, s, log)
		}
		row, err := registry.Load(r.registryRoot, s.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantRole := name
		if name == "builder" {
			wantRole = "author"
		}
		if row.Role == nil || row.Role.Name != wantRole || row.Role.DefinedBy != "" || log.Limits != role.Limits(row.Grant).ForEnv() || log.Limits == "" {
			t.Fatalf("step %d role or grant mismatch: %v, %+v", i, row.Role, log)
		}
		if name == "lead" {
			if s.ID != lead || row.Grant["write"] != "scratch" || row.Verb != "ask" {
				t.Fatalf("lead %s: %v", s.ID, row.Grant)
			}
		} else if row.CallerEngagementID != lead {
			t.Fatalf("%s named caller %q, want %s", name, row.CallerEngagementID, lead)
		}
		if name == "builder" {
			if row.Verb != "hire" || row.Grant["write"] != "worktree" || row.Workdir == nil || *row.Workdir == r.repo {
				t.Fatalf("builder did not work in an isolated hire: %v %v", row.Workdir, row.Grant)
			}
			patch = r.gitOutput(t, "diff", strings.TrimSpace(string(before))+".."+strings.TrimSpace(string(r.gitOutput(t, "-C", *row.Workdir, "rev-parse", "HEAD"))))
			if !bytes.Contains(patch, []byte("+"+fixtureChange)) {
				t.Fatalf("builder left no example: %s", patch)
			}
		}
		if name == "reviewer" || name == "judge" {
			if row.Grant["write"] != "scratch" || row.Verb != "ask" || !bytes.Equal([]byte(log.Diff), patch) {
				t.Fatalf("%s did not receive the committed patch in scratch: %v diff %q vs %q", name, row.Grant, log.Diff, patch)
			}
		}
	}
	if !bytes.Equal(before, r.gitOutput(t, "rev-parse", "HEAD")) || len(r.gitOutput(t, "status", "--porcelain")) != 0 {
		t.Fatal("team changed the calling checkout")
	}
	return report
}

func TestTeamAgainstRealCLI(t *testing.T) {
	r := newReleaseRun(t, buildFixturePeer(t))
	got := r.team(t)
	before, calls := r.effectSnapshot(t), r.starts(t)
	cap := role.UnstatedLimits()
	cap["write"] = "scratch"
	r.env = append(r.env, role.EnvCallerLimits+"="+cap.ForEnv())
	var check teamCheckOutput
	out := r.run(t, exitRefused, "team", "run", "median", "Try again.", "--json")
	if err := json.Unmarshal([]byte(out), &check); err != nil || check.Kind != "team_check" || check.Runs || len(check.Fits) != 4 {
		t.Fatalf("whole team preflight: %s, %v", out, err)
	}
	for _, fit := range check.Fits {
		if fit.Runs == (fit.Member == "builder") || (!fit.Runs && !strings.Contains(fit.Reason, "write")) {
			t.Errorf("expected only the builder to exceed the write cap: %+v", fit)
		}
	}
	if !reflect.DeepEqual(before, r.effectSnapshot(t)) || !reflect.DeepEqual(calls, r.starts(t)) {
		t.Fatal("a member outside the caller's limits must stop the entire team before its first start")
	}
	t.Logf("%s, %d of %d starts, %d steps", got.Outcome, got.Used, got.Starts, len(got.Steps))
}

func (r *releaseRun) startServer(t *testing.T, limits role.Limits) {
	t.Helper()
	r.client = newCloseoutMCPClient(t, r.binary, r.repo, r.env, "--limits", limitsFile(t, limits))
	r.initializeModern(t)
}

func (r *releaseRun) tool(t *testing.T, failed bool, name string, args map[string]any) map[string]any {
	t.Helper()
	result := r.modernTool(t, name, args, nil)
	if (result["isError"] == true) != failed {
		t.Fatalf("%s error=%v want %v: %.1700s", name, result["isError"], failed, fmt.Sprint(result))
	}
	return closeoutStructured(t, result)
}

func askAs(d role.Definition) map[string]any {
	return map[string]any{"request": "Check the median.", "seat": "codex", "role": d.Name, "define_roles": []role.Definition{d}}
}

func twoRoles(a, b role.Definition) map[string]any {
	return map[string]any{"request": "Check the median.", "voices": []map[string]string{{"seat": "codex", "role": a.Name}, {"seat": "codex", "role": b.Name}}, "define_roles": []role.Definition{a, b}}
}

func inspectorParams(t *testing.T, name, id string) map[string]any {
	t.Helper()
	args := map[string]any{"id": id}
	if name == "peer_inspector_read" {
		args["operation"] = "status"
	}
	params := closeoutModernCallParams(name, args, nil)
	caps := closeoutMap(t, closeoutMap(t, params, "_meta"), "io.modelcontextprotocol/clientCapabilities")
	caps["extensions"] = map[string]any{mcpinspector.Extension: map[string]any{"mimeTypes": []string{mcpinspector.MIMEType}}}
	return params
}

func (r *releaseRun) panel(t *testing.T) map[string]any {
	t.Helper()
	start := len(r.starts(t))
	a, b := releaseRole("analyst"), releaseRole("checker")
	args := twoRoles(a, b)
	args["detach"] = true
	launched := r.tool(t, false, "peer_ask", args)
	parent := closeoutString(launched, "parent_engagement_id")
	result := r.tool(t, false, "peer_result", map[string]any{"id": parent, "wait_seconds": 60, "overview": true})
	if closeoutMap(t, result, "counts")["answered"] != float64(2) || closeoutMap(t, result, "wait")["ended"] != "terminal" {
		t.Fatalf("panel did not finish: %v", result)
	}
	rows := closeoutMapSlice(t, result, "slots")
	status := r.tool(t, false, "peer_status", map[string]any{"id": parent})
	lanes := closeoutMapSlice(t, closeoutMap(t, closeoutMapSlice(t, status, "rows")[0], "panel"), "voices")
	if len(lanes) != 2 || len(rows) != 2 || len(r.starts(t)) != start+2 {
		t.Fatalf("panel: %v, starts: %v", status, r.starts(t))
	}
	for _, name := range []string{"peer_inspect", "peer_inspector_read"} {
		inspected := closeoutStructured(t, closeoutResponseResult(t, r.client.request(t, "tools/call", inspectorParams(t, name, parent))))
		got := closeoutMapSlice(t, closeoutMap(t, closeoutMapSlice(t, inspected, "rows")[0], "panel"), "voices")
		if !reflect.DeepEqual(got, lanes) {
			t.Fatalf("%s and peer_status disagree: %v vs %v", name, got, lanes)
		}
	}
	for i, d := range []role.Definition{a, b} {
		id := closeoutString(rows[i], "engagement_id")
		row, err := registry.Load(r.registryRoot, id)
		if err != nil {
			t.Fatal(err)
		}
		if row.Role == nil || row.Role.DefinedBy != "caller" || row.Role.Name != d.Name || lanes[i]["engagement_id"] != id || lanes[i]["label"] != "@"+d.Name || rows[i]["label"] != lanes[i]["label"] {
			t.Fatalf("identity changed: %+v %v %v", row.Role, lanes[i], rows[i])
		}
		answer := r.tool(t, false, "peer_result", map[string]any{"id": id})
		if answer["digest_verified"] != true || answer["response_text"] != []string{"Two middle values are 2 and 4.", "Their arithmetic mean is 3."}[i] {
			t.Fatalf("wrong answer for %s: %+v", d.Name, answer)
		}
	}
	for _, args := range [][]string{{"status", parent}, {"wait", parent, "--timeout", "5s"}, {"result", parent, "--overview"}, {"status", parent, "--verbose"}} {
		text := r.run(t, exitOK, args...)
		checkPanelText(t, text)
		for _, slot := range rows {
			if !strings.Contains(text, closeoutString(slot, "engagement_id")) {
				t.Errorf("lost voice ID in %s: %s", args, text)
			}
		}
	}
	return result
}

func checkPanelText(t *testing.T, text string) {
	t.Helper()
	a, b := strings.Index(text, "Codex · @analyst · Answered"), strings.Index(text, "Codex 2 · @checker · Answered")
	if a < 0 || b < a || strings.Contains(text, "Two middle values are") || strings.Contains(text, "Their arithmetic mean is") {
		t.Errorf("panel needs the same two identities and no answer text:\n%s", text)
	}
}

func TestInlineRolesAgainstRealCLI(t *testing.T) {
	binary := buildFixturePeer(t)
	r := newReleaseRun(t, binary)
	limits := role.UnstatedLimits()
	limits["write"] = "scratch"
	r.startServer(t, limits)
	one := releaseRole("analyst")
	got := r.tool(t, false, "peer_ask", askAs(one))
	calls := r.starts(t)
	if len(calls) != 1 || calls[0].ID != got["engagement_id"] || !strings.Contains(calls[0].Limits, "write=scratch") || got["response_text"] != "Two middle values are 2 and 4." {
		t.Fatalf("allowed role: %v, starts: %+v", got, calls)
	}
	before := r.effectSnapshot(t)
	larger := releaseRole("checker")
	larger.Limits["write"] = "worktree"
	detached := askAs(larger)
	detached["detach"] = true
	for _, args := range []map[string]any{askAs(larger), detached, twoRoles(one, larger)} {
		held := r.tool(t, true, "peer_ask", args)
		if held["code"] != role.CodeOverCaller || held["delivery"] != "refused_before_admission" || held["engagement_id"] != nil {
			t.Errorf("role above cap: %v", held)
		}
	}
	refused := r.tool(t, true, "peer_hire", askAs(releaseRole("author")))
	if closeoutMap(t, refused, "failure")["code"] != role.CodeOverCaller || refused["engagement_id"] != nil {
		t.Errorf("hire above cap: %v", refused)
	}
	if !reflect.DeepEqual(before, r.effectSnapshot(t)) || !reflect.DeepEqual(r.starts(t), calls) {
		t.Fatalf("refusal changed the project, tracking log, seats or state, starts %+v", r.starts(t))
	}
	t.Log("allowed one start, then rejected a wider ask, panel and hire with zero further starts")
	r.panel(t)
	if _, err := os.Stat(filepath.Join(r.config, "roles", "analyst.md")); !os.IsNotExist(err) {
		t.Fatalf("inline role escaped the call: %v", err)
	}
	r.startServer(t, role.UnstatedLimits())
	n := len(r.starts(t))
	hire := r.tool(t, false, "peer_hire", askAs(releaseRole("author")))
	id := closeoutString(hire, "plan_id")
	r.waitForHire(t, id, true)
	row, err := registry.Load(r.registryRoot, id)
	if err != nil {
		t.Fatal(err)
	}
	if row.Role == nil || row.Role.Name != "author" || row.Role.DefinedBy != "caller" || row.Grant["write"] != "worktree" || len(r.starts(t)) != n+1 || r.starts(t)[n].ID != id {
		t.Fatalf("inline hire: %+v, starts %+v", row.Role, r.starts(t))
	}
	t.Logf("checked two per-voice role identities through overview and status, and hired one author in %s", id)
}

func TestRoleImportAgainstRealCLI(t *testing.T) {
	r := newReleaseRun(t, buildFixturePeer(t))
	path := r.file(t, ".claude/agents/analyst.md", `---
name: analyst
description: Checks worked examples.
tools: [Read, Grep]
---
Act as the fixture analyst.
`)
	file := filepath.Join(r.config, "roles", "analyst.md")
	text := r.run(t, exitOK, "role", "import", path)
	if _, err := os.Stat(file); !os.IsNotExist(err) || !strings.Contains(text, "write: scratch") {
		t.Fatalf("preview wrote a file or granted more than scratch: %v, %q", err, text)
	}
	if saved := r.run(t, exitOK, "role", "import", path, "--save"); saved != text {
		t.Fatalf("save changed the preview: %q vs %q", saved, text)
	}
	r.file(t, ".claude/agents/analyst.md", "---\nname: analyst\ntools: [Edit]\n---\nReplacement.\n")
	r.run(t, exitUsage, "role", "import", path, "--save")
	r.run(t, exitUsage, "ask", "codex", "--role", "analyst", "--define-role="+releaseRole("analyst").Text(), "--json", "--", "Shadow the imported role.")
	if saved, err := os.ReadFile(file); err != nil || string(saved) != text || len(r.starts(t)) != 0 {
		t.Fatalf("preview, save, or name collision changed the role or started a seat: %q %v %v", saved, err, r.starts(t))
	}
	answer := r.peerJSON(t, r.binary, "ask", "codex", "--role", "analyst", "--json", "--", "Check the median.")
	calls := r.starts(t)
	if len(calls) != 1 || calls[0].ID != answer["engagement_id"] || answer["response_text"] != "Two middle values are 2 and 4." {
		t.Fatalf("saved persona was not used: %v, %+v", answer, calls)
	}
	r.env = append(r.env, role.EnvCallerID+"="+calls[0].ID, role.EnvCallerLimits+"="+calls[0].Limits)
	r.run(t, exitUsage, "role", "import", path, "--name", "another", "--save")
	if _, err := os.Stat(filepath.Join(r.config, "roles", "another.md")); !os.IsNotExist(err) {
		t.Fatalf("a nested call saved a permanent role: %v", err)
	}
}

func TestNextReleaseDemo(t *testing.T) {
	r := newReleaseRun(t, buildFixturePeer(t))
	limit := role.UnstatedLimits()
	limit["write"] = "scratch"
	check := func(name string, result map[string]any) {
		if len(closeoutStructured(t, result)) == 0 {
			t.Fatalf("%s returned no data", name)
		}
	}
	r.client = launchFixtureMCP(t, r.binary, r.repo, r.env, check, "--limits", limitsFile(t, limit))
	r.initializeModern(t)

	fmt.Println("\n1  Ask two roles on the same seat. Wait for the overview.")
	overview := r.panel(t)
	parent := closeoutString(overview, "engagement_id")
	fmt.Printf("$ peer result %s --overview\n%s", parent, r.run(t, 0, "result", parent, "--overview"))
	fmt.Println("The inspector and peer status show the same two voices.")
	starts := r.starts(t)
	id := closeoutString(closeoutMapSlice(t, overview, "slots")[0], "engagement_id")
	fmt.Println("\n2  Follow the saved analyst answer through next_call.")
	args := map[string]any{"id": id, "max_bytes": 14}
	var answer strings.Builder
	pages := 0
	for {
		page := r.tool(t, false, "peer_result", args)
		pages++
		if page["digest_verified"] != true || page["engagement_id"] != id || pages > 4 {
			t.Fatal("invalid page or repeated continuation")
		}
		answer.WriteString(closeoutString(page, "response_text"))
		if page["next_call"] == nil {
			break
		}
		next := closeoutMap(t, page, "next_call")
		if next["tool"] != "peer_result" {
			t.Fatal("unexpected continuation")
		}
		args = closeoutMap(t, next, "arguments")
	}
	if pages < 2 || answer.String() != "Two middle values are 2 and 4." {
		t.Fatalf("unexpected answer over %d pages: %q", pages, answer.String())
	}
	fmt.Printf("%d checked pages · %s\n", pages, answer.String())

	fmt.Println("\n3  Ask the scratch-only server to start a worktree role.")
	held := r.tool(t, true, "peer_ask", askAs(releaseRole("author")))
	if held["code"] != role.CodeOverCaller || held["delivery"] != "refused_before_admission" || !reflect.DeepEqual(starts, r.starts(t)) {
		t.Fatalf("unexpected admission: %v", held)
	}
	fmt.Printf("%s · %s · zero further starts\n", held["code"], held["delivery"])

	fmt.Println("\n4  Run the operator’s team from the CLI.")
	fmt.Println("$ peer team run median \"Document the median and check it.\"")
	report := r.team(t)
	for _, s := range report.Steps {
		fmt.Printf("%d/%d  %-12s %s\n", s.Start, report.Starts, s.Label, s.ID)
	}
	fmt.Println(report.Summary)
	fmt.Println("Both reviews received the committed diff. The caller’s checkout is unchanged.")
}
