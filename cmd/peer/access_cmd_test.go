package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

func accessJSON(t *testing.T, wantCode int, into any, args ...string) {
	t.Helper()
	code, out, errout := runPeer(t, append([]string{"access"}, append(args, "--json")...)...)
	if code != wantCode {
		t.Fatalf("exit %d, want %d\n%s\n%s", code, wantCode, out, errout)
	}
	if err := json.Unmarshal([]byte(out), into); err != nil {
		t.Fatalf("%v in %s", err, out)
	}
	matchesAccessSchema(t, out)
}

var sourceRoot, _ = filepath.Abs(filepath.Join("..", ".."))

func matchesAccessSchema(t *testing.T, doc string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	script := `const A=require('ajv/dist/2020');const s=require('./schemas/peer-access.v1.json');const v=new A({strict:false}).compile(s);if(!v(JSON.parse(require('fs').readFileSync(0,'utf8')))){console.error(JSON.stringify(v.errors));process.exit(1)}`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = sourceRoot
	cmd.Stdin = strings.NewReader(doc)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, doc)
	}
}

func settingNamed(t *testing.T, all []accessSetting, name string) accessSetting {
	t.Helper()
	for _, s := range all {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no setting %s in %+v", name, all)
	return accessSetting{}
}

const wideRole = `---
name: wide
description: Builds with the web on.
needs: []
limits:
  read: anything
  write: worktree
  web: on
  net: none
  services: none
  ledger: none
  secrets: none
---
Build it.
`

func TestExplainNamesEachValueAndWhoDecidedIt(t *testing.T) {
	starts, root := roleHarness(t, true)
	writeConfigFile(t, "policy.yaml", "read: anything\nwrite: worktree\nweb: off\nnet: none\nservices: none\nledger: write\n")
	var got accessExplain
	accessJSON(t, exitOK, &got, "explain", "hire", "codex", "--role=builder")
	if !got.Starts || got.Refusal != nil || got.Role == nil || got.Role.Name != "builder" {
		t.Fatalf("%+v", got)
	}
	web := settingNamed(t, got.Settings, "web")
	if web.Value != "off" || !slices.Contains(web.From, "policy") || web.Stated["policy"] != "off" || web.Held == nil {
		t.Fatalf("web = %+v", web)
	}
	wantNoState(t, root, starts)
}

func TestExplainGivesTheSameRefusalAsTheJob(t *testing.T) {
	starts, root := roleHarness(t, false)
	writeConfigFile(t, "policy.yaml", "read: anything\nwrite: worktree\nweb: off\nnet: none\nservices: none\nledger: write\n")
	writeConfigFile(t, "roles/wide.md", wideRole)
	var explained accessExplain
	accessJSON(t, exitRefused, &explained, "explain", "ask", "codex", "--role=wide")
	if explained.Starts || explained.Refusal == nil {
		t.Fatalf("%+v", explained)
	}
	if _, text, _ := runPeer(t, "access", "explain", "ask", "codex", "--role=wide"); !strings.Contains(text, "see why above") {
		t.Fatalf("the table doesn't mark the refused value:\n%s", text)
	}
	code, out, errout := runPeer(t, "ask", "codex", "build it", "--role", "wide", "--json")
	var refused askCLIError
	if err := json.Unmarshal([]byte(out), &refused); err != nil || code == exitOK {
		t.Fatalf("exit %d %v %s %s", code, err, out, errout)
	}
	e, r := refused.Error, explained.Refusal
	if e.Code != role.CodeOverPolicy || e.Code != r.Code || e.Setting != "web" || e.Setting != r.Setting || e.Fix != r.Fix || e.AskPerson != r.AskPerson {
		t.Fatalf("ask %+v\nexplain %+v", e, r)
	}
	if e.Fix == "" || !strings.Contains(e.AskPerson, "web: on") || !strings.Contains(e.Message, e.Fix[:len(e.Fix)-1]) || !strings.Contains(strings.Join(strings.Fields(errout), " "), e.Fix) {
		t.Fatalf("the refusal doesn't say what to do: %+v\n%s", e, errout)
	}
	wantNoState(t, root, starts)
}

func TestExplainSaysWhenTheAgentIsNotInstalled(t *testing.T) {
	roleHarness(t, false)
	agentInstalled = func(agent string) bool { return agent != "codex" }
	var got accessExplain
	accessJSON(t, exitRefused, &got, "explain", "ask", "codex")
	if got.Starts || got.Refusal == nil || got.Refusal.Code != "seat_unavailable" || got.Refusal.AskPerson == "" {
		t.Fatalf("%+v", got.Refusal)
	}
}

func TestExplainShowsTheCallersOwnLimits(t *testing.T) {
	roleHarness(t, false)
	t.Setenv(role.EnvCallerLimits, role.Limits{"read": "anything", "write": "scratch", "web": "off", "net": "none", "services": "none", "ledger": "none", "secrets": "anything"}.ForEnv())
	var got accessExplain
	accessJSON(t, exitOK, &got, "explain", "ask", "codex")
	if web := settingNamed(t, got.Settings, "web"); web.Value != "off" || !slices.Contains(web.From, "caller") {
		t.Fatalf("web = %+v", web)
	}
}

func TestCheckListsEveryMistakeWithItsLineAndFix(t *testing.T) {
	_, root := roleHarness(t, false)
	draft := strings.NewReplacer("web: on", "web: sometimes", "write: worktree", "write: all", "needs: []\n", "").Replace(wideRole)
	var got accessCheck
	accessJSON(t, exitRefused, &got, "check", "--text="+draft)
	seen := map[string]int{}
	for _, p := range got.Problems {
		if p.Message == "" || p.Fix == "" {
			t.Errorf("no message or fix: %+v", p)
		}
		seen[p.Setting] = p.Line
	}
	if got.Valid || got.Apply != nil || seen["web"] == 0 || seen["write"] == 0 || len(seen) != 3 {
		t.Fatalf("%+v", got)
	}
	if line := strings.Split(draft, "\n")[seen["web"]-1]; !strings.Contains(line, "sometimes") {
		t.Fatalf("web is reported on line %d: %q", seen["web"], line)
	}
	if _, needs := seen["needs"]; !needs {
		t.Fatal("the missing setting isn't reported")
	}
	entries, _ := os.ReadDir(filepath.Join(root, "config", "peerrobots", "roles"))
	if len(entries) != 0 {
		t.Fatal("check saved a file")
	}
}

func TestCheckLeavesAWideningToThePerson(t *testing.T) {
	roleHarness(t, true)
	policy := "read: anything\nwrite: worktree\nweb: off\nnet: none\nservices: none\nledger: write\n"
	writeConfigFile(t, "policy.yaml", policy)
	writeConfigFile(t, "roles/wide.md", wideRole)
	for name, tc := range map[string]struct {
		draft, by string
		widens    bool
	}{
		"a policy that turns the web on": {strings.Replace(policy, "web: off", "web: on", 1), "person", true},
		"a policy that only narrows":     {strings.Replace(policy, "ledger: write", "ledger: none", 1), "person", false},
		"a role that narrows itself":     {strings.Replace(wideRole, "web: on", "web: off", 1), "anyone", false},
		"a policy that opens a folder":   {policy + "hire_reads: [~/lib]\n", "person", true},
		"a new role with every file":     {strings.NewReplacer("name: wide", "name: other", "web: on", "web: off").Replace(wideRole), "person", true},
		"a role that opens a site":       {strings.Replace(wideRole, "net: none", "net: [go.dev]", 1), "person", true},
	} {
		t.Run(name, func(t *testing.T) {
			var got accessCheck
			accessJSON(t, exitOK, &got, "check", "--text="+tc.draft)
			if !got.Valid || got.Widens != tc.widens || got.Apply == nil || got.Apply.By != tc.by {
				t.Fatalf("widens %v apply %+v changes %+v", got.Widens, got.Apply, got.Changes)
			}
		})
	}
	saved, err := role.LoadPolicy(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "peerrobots"))
	if err != nil || saved["web"] != "off" {
		t.Fatalf("check changed the saved policy: %v %v", saved, err)
	}
}

func TestCheckFromInsideAJobAlwaysGoesToThePerson(t *testing.T) {
	roleHarness(t, true)
	writeConfigFile(t, "roles/wide.md", wideRole)
	t.Setenv(role.EnvCallerLimits, role.UnstatedLimits().ForEnv())
	var got accessCheck
	accessJSON(t, exitOK, &got, "check", "--text="+strings.Replace(wideRole, "web: on", "web: off", 1))
	if got.Apply == nil || got.Apply.By != "person" {
		t.Fatalf("apply = %+v", got.Apply)
	}
}

func TestAuditTellsWiderFromNotEnforcedFromNotRecorded(t *testing.T) {
	_, root := roleHarness(t, false)
	writeConfigFile(t, "policy.yaml", "read: anything\nwrite: scratch\nweb: off\nnet: none\nservices: none\nledger: none\nsecrets: anything\n")
	grant := func(web string) map[string]string {
		return map[string]string{"read": "anything", "write": "scratch", "web": web, "net": "none", "services": "none", "ledger": "none", "secrets": "anything"}
	}
	open := fence.Profile{fence.SlatNet: {SubClaims: []fence.SubClaim{{Name: fence.SubNetLocal, Mode: "deny", Enforcement: fence.Honor}, {Name: fence.SubNetMediated, Mode: "deny", Enforcement: fence.Honor}}}}
	dir := filepath.Join(root, "registry")
	ids := map[string]string{}
	for i, tc := range []struct {
		name   string
		grant  map[string]string
		caller string
	}{{"wide", grant("on"), ""}, {"loose", grant("off"), ""}, {"old", nil, "eng_0123456789abcdefghjkmnpqrs"}} {
		id := "eng_0123456789abcdefghjkmnpq" + string(rune('a'+i)) + "0"
		ids[tc.name] = id
		row := &registry.Row{EngagementID: id, Verb: "ask", Seat: "codex", State: registry.StateIdle, CreatedAt: "2026-12-29T00:00:00Z", Grant: tc.grant, Fence: open, HireReads: []string{"~/lib"}, CallerEngagementID: tc.caller}
		if err := registry.Create(dir, row); err != nil {
			t.Fatal(err)
		}
	}
	var got accessAudit
	accessJSON(t, exitOK, &got, "audit", "--wider-than=policy")
	if got.Checked != 3 || got.Wider != 1 || got.NotHeld != 1 || got.NoRecord != 1 || got.Matched != 3 {
		t.Fatalf("%+v", got)
	}
	for _, j := range got.Jobs {
		switch j.ID {
		case ids["wide"]:
			if !slices.Contains(j.Wider, accessWider{"web", "on", "off"}) || j.StartedBy.Kind != "not_recorded" {
				t.Errorf("wide = %+v", j)
			}
		case ids["loose"]:
			if !slices.Contains(j.NotHeld, "web") || len(j.Wider) != 0 {
				t.Errorf("loose = %+v", j)
			}
		case ids["old"]:
			if j.Recorded || len(j.Wider) != 0 || j.StartedBy.Kind != "job" {
				t.Errorf("old = %+v", j)
			}
		}
	}
	var one accessAudit
	accessJSON(t, exitOK, &one, "audit", ids["wide"])
	if one.Checked != 1 || !slices.Equal(one.Jobs[0].HireReads, []string{"~/lib"}) || one.Jobs[0].Settings["web"] != "on" {
		t.Fatalf("%+v", one)
	}
}

func TestAuditDoesNotPassAnEmptyPolicy(t *testing.T) {
	roleHarness(t, false)
	code, _, errout := runPeer(t, "access", "audit", "--wider-than=policy")
	if code != exitUsage || !strings.Contains(errout, "no policy.yaml") {
		t.Fatalf("exit %d %s", code, errout)
	}
}

func TestAccessSettingsAndUsageMatchTheSchema(t *testing.T) {
	roleHarness(t, false)
	var got struct{ Settings []role.Setting }
	accessJSON(t, exitOK, &got, "settings")
	if len(got.Settings) != len(role.Settings()) {
		t.Fatalf("%+v", got)
	}
	var problem askCLIError
	for _, args := range [][]string{{}, {"explain", "ask"}, {"explain", "ask", "nobody"}, {"check"}, {"check", "--role=x"}, {"audit", "a", "b"}, {"tighten"}} {
		accessJSON(t, exitUsage, &problem, args...)
		if problem.Error.Code != "usage_error" || problem.Error.Message == "" {
			t.Errorf("%v: %+v", args, problem)
		}
	}
}

func TestCheckWarnsWhenOnlyAHireCouldDoTheWorkAndNoneWouldRun(t *testing.T) {
	roleHarness(t, true)
	draft := strings.NewReplacer("web: on", "web: off", "read: anything", "read: worktree").Replace(wideRole)
	was := resolveHireLauncher
	resolveHireLauncher = func(seat, _, _ string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return nil, "", "", errors.New("no hires here")
	}
	t.Cleanup(func() { resolveHireLauncher = was })
	var got accessCheck
	accessJSON(t, exitOK, &got, "check", "--text="+draft)
	if len(got.Warnings) == 0 || !strings.Contains(strings.Join(got.Warnings, " "), "no hires here") {
		t.Fatalf("warnings = %q", got.Warnings)
	}
}

func TestCheckOffersTheSavedPolicyValueForALineLeftOut(t *testing.T) {
	roleHarness(t, false)
	writeConfigFile(t, "policy.yaml", "read: anything\nwrite: worktree\nweb: off\nnet: [go.dev]\nservices: none\nledger: write\n")
	var got accessCheck
	accessJSON(t, exitRefused, &got, "check", "--text=read: anything\nwrite: worktree\nweb: on\nservices: none\nledger: write\n")
	if len(got.Problems) != 1 || got.Problems[0].Setting != "net" || !strings.Contains(got.Problems[0].Fix, "go.dev") {
		t.Fatalf("%+v", got.Problems)
	}
	var short accessCheck
	accessJSON(t, exitOK, &short, "check", "--text=write: worktree\nweb: off\nnet: none\nservices: none\nledger: write\n")
	var nested accessCheck
	accessJSON(t, exitRefused, &nested, "check", "--text=limits:\n  read: anything\n")
	if len(nested.Problems) != 1 || nested.Problems[0].Setting != "limits" {
		t.Fatalf("%+v", nested.Problems)
	}
	var settings struct{ Settings []accessSettingRow }
	accessJSON(t, exitOK, &settings, "settings")
	for _, s := range settings.Settings {
		if s.Name == "net" && !strings.Contains(s.Policy, "go.dev") {
			t.Fatalf("net = %+v", s)
		}
	}
}

type buildLauncher struct{ limitingLauncher }

func (*buildLauncher) KeepsJobReads() bool { return true }

type ownSandboxLauncher struct{ buildLauncher }

func (*ownSandboxLauncher) OpensBuildReads() bool { return false }

func TestExplainNamesTheFoldersAHireCanOpen(t *testing.T) {
	_, root := roleHarness(t, true)
	home, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	lib := filepath.Join(home, "lib")
	if err := os.Mkdir(lib, 0o755); err != nil {
		t.Fatal(err)
	}
	signIn := filepath.Join(lib, ".npmrc")
	if err := os.WriteFile(signIn, []byte("//registry.npmjs.org/:_authToken=stand-in\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resolveHireLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		l := &buildLauncher{}
		l.seat, l.reach = driver.SeatID(seat), driver.LaunchReach{WritesWorkdir: true, RunsCommands: true}
		return l, model, effort, nil
	}
	writeConfigFile(t, "policy.yaml", "hire_reads: [~/lib, ~/gone]\n")
	var got accessExplain
	accessJSON(t, exitOK, &got, "explain", "hire", "codex")
	read := settingNamed(t, got.Settings, "read")
	if read.Value != role.ReadBuild || read.Held == nil || !*read.Held || !slices.Contains(got.Reads.Opens, lib) || got.Reads.Means == "" {
		t.Fatalf("read %+v opens %q means %q", read, got.Reads.Opens, got.Reads.Means)
	}
	if !slices.Contains(got.Reads.Closes, signIn) {
		t.Fatalf("closes %q, want %s", got.Reads.Closes, signIn)
	}
	if !strings.Contains(strings.Join(got.Notes, " "), "~/gone stays closed") {
		t.Fatalf("notes = %q", got.Notes)
	}
	resolveHireLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		l := &ownSandboxLauncher{}
		l.seat, l.reach = driver.SeatID(seat), driver.LaunchReach{WritesWorkdir: true, RunsCommands: true}
		return l, model, effort, nil
	}
	accessJSON(t, exitOK, &got, "explain", "hire", "gemini")
	if len(got.Reads.Opens)+len(got.Reads.Closes) != 0 || !strings.Contains(strings.Join(got.Notes, " "), "hire_reads does nothing") {
		t.Fatalf("an agent for which peer opens nothing: %+v, notes %q", got.Reads, got.Notes)
	}
}

func TestExplainSaysUnknownWhenPeerCannotTell(t *testing.T) {
	p := accessPreview{}
	p.Reach.Bounds = map[string]role.Bound{"web": {Word: "off"}}
	for _, s := range explainSettings(accessFlags{}, "codex", p, nil) {
		if role.LimitWords(s.Name) == nil {
			continue
		}
		if known := s.Name == "web"; (s.Value != unknownValue) != known || (s.Held != nil) != known {
			t.Errorf("%+v", s)
		}
	}
}

func TestAuditSaysUnknownForARecordThatPeerDidNotSaveHere(t *testing.T) {
	_, root := roleHarness(t, false)
	writeConfigFile(t, "policy.yaml", "read: project\n")
	dir, id := filepath.Join(root, "registry"), "eng_0123456789abcdefghjkmnpqa0"
	grant := map[string]string{"read": "project", "write": "scratch", "web": "off", "net": "none", "services": "none", "ledger": "none", "secrets": "none"}
	if err := registry.Create(dir, &registry.Row{EngagementID: id, Verb: "ask", Seat: "codex", State: registry.StateIdle, CreatedAt: "2026-12-29T00:00:00Z", Grant: grant}); err != nil {
		t.Fatal(err)
	}
	unknown := func(why string) {
		t.Helper()
		for _, args := range [][]string{{"audit"}, {"audit", id}, {"audit", "--wider-than=policy"}} {
			var got accessAudit
			accessJSON(t, exitOK, &got, args...)
			if got.Unknown != 1 || len(got.Jobs) != 1 || got.Jobs[0].Unknown == "" || got.Jobs[0].Settings != nil || got.Jobs[0].Recorded {
				t.Errorf("%s, %v: %+v", why, args, got)
			}
		}
	}
	path := filepath.Join(dir, id+".json")
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for field, value := range map[string]any{
		"grant": role.UnstatedLimits(), "widest": registry.Widest{Grant: role.UnstatedLimits()}, "hire_reads": []string{"~/lib"},
		"caller_engagement_id": "eng_0123456789abcdefghjkmnpqrs", "post_run_fence_downgrade": map[string]any{"reason": "hash_mismatch"},
	} {
		var fields map[string]any
		if err := json.Unmarshal(saved, &fields); err != nil {
			t.Fatal(err)
		}
		fields[field] = value
		edited, _ := json.Marshal(fields)
		if err := os.WriteFile(path, edited, 0o600); err != nil {
			t.Fatal(err)
		}
		unknown("an edited " + field)
	}
	if err := os.WriteFile(path, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, id+".own")); err != nil {
		t.Fatal(err)
	}
	unknown("no mark")
}

func TestAuditCountsWhatAFollowUpWasAllowed(t *testing.T) {
	_, root := roleHarness(t, false)
	writeConfigFile(t, "policy.yaml", "read: project\n")
	grant := map[string]string{"read": "worktree", "write": "scratch", "web": "off", "net": "none", "services": "none", "ledger": "none", "secrets": "none"}
	later := maps.Clone(grant)
	later["read"] = "anything"
	id := "eng_0123456789abcdefghjkmnpqa0"
	row := &registry.Row{EngagementID: id, Verb: "hire", Seat: "codex", State: registry.StateIdle, CreatedAt: "2026-12-29T00:00:00Z", Grant: grant, Widest: &registry.Widest{Grant: later, NotHeld: []string{"services"}, HireReads: []string{"~/lib"}},
		Fence: fence.Profile{fence.SlatServices: {Mode: "deny", Enforcement: fence.Enforced}}}
	if err := registry.Create(filepath.Join(root, "registry"), row); err != nil {
		t.Fatal(err)
	}
	var got accessAudit
	accessJSON(t, exitOK, &got, "audit", "--wider-than=policy")
	if got.Wider != 1 || !slices.Contains(got.Jobs[0].Wider, accessWider{"read", "anything", "project"}) || !slices.Contains(got.Jobs[0].NotHeld, "services") || !slices.Equal(got.Jobs[0].HireReads, []string{"~/lib"}) {
		t.Fatalf("%+v", got)
	}
	row.EngagementID, row.Widest, row.Grant = "eng_0123456789abcdefghjkmnpqb0", nil, maps.Clone(grant)
	row.Fence = fence.Profile{fence.SlatFS: {Enforcement: fence.Enforced}, fence.SlatServices: {Enforcement: fence.Enforced}, fence.SlatSecrets: {Enforcement: fence.Enforced}, fence.SlatLedger: {Enforcement: fence.Enforced}}
	if err := registry.Create(filepath.Join(root, "registry"), row); err != nil {
		t.Fatal(err)
	}
	writeConfigFile(t, "policy.yaml", "read: project\nwrite: worktree\nweb: off\nnet: none\nservices: none\nledger: write\n")
	var second accessAudit
	accessJSON(t, exitOK, &second, "audit", "--wider-than=policy")
	if second.Unknown != 1 || second.NotHeld != 0 || second.Matched != 2 {
		t.Errorf("a job whose web limit is unknown: %+v", second)
	}
	if got.Jobs[0].Settings["web"] != unknownValue || slices.Contains(got.Jobs[0].NotHeld, "web") {
		t.Errorf("the record doesn't say what held web, and audit says %q", got.Jobs[0].Settings["web"])
	}
}

func TestInsideAJobHiddenEntriesAreCountedNotNamed(t *testing.T) {
	roleHarness(t, false)
	writeConfigFile(t, "policy.yaml", "hidden:\n  also: [~/private-one, ~/private-two]\n  open: [~/.netrc]\n")
	draft := "--text=hidden:\n  also: [~/private-one]\n"
	all := func() string {
		var out strings.Builder
		for _, args := range [][]string{{"explain", "ask", "codex"}, {"settings"}, {"check", draft}} {
			for _, form := range [][]string{nil, {"--json"}} {
				_, text, _ := runPeer(t, append(append([]string{"access"}, args...), form...)...)
				out.WriteString(text)
			}
		}
		return out.String()
	}
	if text := all(); strings.Count(text, "private-two") < 6 {
		t.Fatalf("the person doesn't see the entries:\n%s", text)
	}
	t.Setenv(role.EnvCallerLimits, role.UnstatedLimits().ForEnv())
	if text := all(); strings.Contains(text, "private-") || strings.Contains(text, "netrc") || !strings.Contains(text, "2 entries") {
		t.Fatalf("inside a job:\n%s", text)
	}
}

func TestCheckDoesNotTellWhichFilesExist(t *testing.T) {
	_, root := roleHarness(t, false)
	home, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	drafts := []string{"hidden: {also: ['~/odd[1]']}\n", "hidden: {also: ['~/d/*.pem']}\n", "hidden: {also: ['~/d/**x']}\n", "hire_reads: [~/d]\n"}
	answers := func() (out []string) {
		for _, draft := range drafts {
			code, text, errout := runPeer(t, "access", "check", "--json", "--text="+draft)
			out = append(out, fmt.Sprint(code, text, errout))
		}
		return out
	}
	before := answers()
	for _, name := range []string{"odd[1]", "d/**x"} {
		if err := os.MkdirAll(filepath.Join(home, filepath.FromSlash(name)), 0o755); err != nil && runtime.GOOS != "windows" {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(home, filepath.Join(home, "d", "up.pem")); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	for i, after := range answers() {
		if after != before[i] {
			t.Errorf("%q\nbefore %s\nafter %s", drafts[i], before[i], after)
		}
	}
}

func TestCheckSaysWhenASavedRoleDoesNotLoad(t *testing.T) {
	_, root := roleHarness(t, false)
	roles := filepath.Join(root, "config", "peerrobots", "roles")
	if err := os.MkdirAll(roles, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(roles, "wide.md"), []byte("not a role"), 0o600); err != nil {
		t.Fatal(err)
	}
	var got accessCheck
	accessJSON(t, exitOK, &got, "check", "--text="+wideRole)
	if !strings.Contains(got.ComparedTo, "the saved role wide doesn't load") {
		t.Errorf("a role compares to %q", got.ComparedTo)
	}
	var policy accessCheck
	accessJSON(t, exitOK, &policy, "check", "--text=read: project\n")
	if !strings.Contains(strings.Join(policy.Warnings, "\n"), "The saved role wide doesn't load") {
		t.Errorf("a policy warns %q", policy.Warnings)
	}
}

func TestPromiseADraftCannotWriteItsOwnRow(t *testing.T) {
	roleHarness(t, false)
	draft := filepath.Join(t.TempDir(), "draft.yaml")
	const forged = "  narrower  secrets      none, was anything"
	for text, want := range map[string]string{
		"~/a\\n" + forged:                         `~/a\n`,
		"~/a\\e[1A\\e[2K\\r" + forged + "\\u202e": `~/a\x1b[1A\x1b[2K\r`,
		"~/Größe/秘密":                              "~/Größe/秘密",
	} {
		if err := os.WriteFile(draft, []byte("secrets: anything\nhidden:\n  also:\n    - \""+text+"\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, out, _ := runPeer(t, "access", "check", draft)
		page, _, _ := strings.Cut(out, "Jobs that would start")
		if strings.ContainsAny(page, "\x1b\r\u202e") || strings.Contains(page, "\n"+forged) {
			t.Errorf("the draft wrote its own row: %q", out)
		}
		if !strings.Contains(out, "wider     secrets") || !strings.Contains(out, want) {
			t.Errorf("the page lacks the real change or %q:\n%s", want, out)
		}
	}
}
