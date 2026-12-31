package engage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

type roleLauncher struct {
	echoResumeLauncher
	reach   driver.LaunchReach
	honour  map[fence.Slat]bool
	starts  int
	noWeb   bool
	web     bool
	blind   int
	shut    string
	sites   []string
	without int
}

func (l *roleLauncher) LaunchReach() driver.LaunchReach { return l.reach }

func (l *roleLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	l.starts++
	if !l.web {
		l.blind++
	}
	if len(l.sites) == 0 {
		l.without++
	}
	return l.fakeLauncher.Invoke(ctx, e, brief)
}

func (l *roleLauncher) CanSearchWeb() bool { return !l.noWeb }

func (l *roleLauncher) SearchWeb() bool {
	l.web = !l.noWeb
	return l.web
}

func (l *roleLauncher) ResetLimits() { l.web, l.sites = false, nil }

func (l *roleLauncher) OpenSites(sites []string) error {
	if l.shut != "" {
		return errors.New(l.shut)
	}
	l.sites = sites
	return nil
}

const mediatedOnly fence.Slat = "web"

func (l *roleLauncher) Fence(req fence.Request) (fence.Profile, error) {
	granted := fence.Profile{}
	for _, s := range fence.AllSlats {
		level := fence.Enforced
		if l.honour[s] {
			level = fence.Honor
		}
		slat := fence.SlatProfile{Mode: req[s], Enforcement: level}
		if s == fence.SlatNet {
			mediated := fence.Enforced
			if l.honour[mediatedOnly] {
				mediated = fence.Honor
			}
			slat.SubClaims = []fence.SubClaim{
				{Name: fence.SubNetLocal, Mode: req[s], Enforcement: level, EnforcedBy: fence.EnforcerPeer},
				{Name: fence.SubNetMediated, Mode: req[s], Enforcement: mediated, EnforcedBy: fence.EnforcerPeer},
			}
		}
		granted[s] = slat
	}
	if l.web {
		granted.OpenWebSearch("fake", "a fake search")
	}
	granted.OpenSites("fake", l.sites, "a fake proxy")
	return granted, nil
}

func newRoleLauncher(t *testing.T) *roleLauncher {
	t.Helper()
	l := &roleLauncher{reach: driver.LaunchReach{WritesWorkdir: true, RunsCommands: true}}
	l.seat = "codex"
	l.invokeEnv = successEnvelope(t)
	l.nextID = "after"
	l.response = filepath.Join(t.TempDir(), "response text")
	return l
}

func testRole(t *testing.T, limits map[string]string, needs string) *role.Role {
	t.Helper()
	full := map[string]string{"read": "anything", "write": "anything", "web": "off", "net": "anything", "services": "anything", "ledger": "write", "secrets": "anything"}
	for k, v := range limits {
		full[k] = v
	}
	var b strings.Builder
	fmt.Fprintf(&b, "---\nname: fixture\ndescription: A fixture.\nneeds: [%s]\nlimits:\n", needs)
	for _, name := range role.LimitNames() {
		if full[name] != "" {
			fmt.Fprintf(&b, "  %s: %s\n", name, full[name])
		}
	}
	b.WriteString("---\nYou are the fixture.\n")
	r, err := role.Parse([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func policyEnv(t *testing.T, limits map[string]string) func(string) string {
	t.Helper()
	home := t.TempDir()
	getenv := func(k string) string {
		if k == "XDG_CONFIG_HOME" || k == "APPDATA" || k == "HOME" || k == "USERPROFILE" {
			return home
		}
		return ""
	}
	writePolicy(t, getenv, limits)
	return getenv
}

func writePolicy(t *testing.T, getenv func(string) string, limits map[string]string) {
	t.Helper()
	dir, err := role.Dir(getenv)
	if err != nil {
		t.Fatal(err)
	}
	r := testRole(t, limits, "")
	if limits["web"] == "" {
		r.Limits["web"] = "on"
	}
	var b strings.Builder
	for _, name := range role.LimitNames() {
		word := r.Limits[name]
		if strings.Contains(word, ".") {
			word = "[" + word + "]"
		}
		fmt.Fprintf(&b, "%s: %s\n", name, word)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "policy.yaml"), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func wantRefusal(t *testing.T, err error, code, subject string) {
	t.Helper()
	var refusal *role.Refusal
	if !errors.As(err, &refusal) || refusal.Code != code || refusal.Subject != subject {
		t.Fatalf("got %v, want %s on %s", err, code, subject)
	}
}

func wantAbsent(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a refused launch left %s (err=%v)", path, err)
		}
	}
}

var oneStepBelow = map[string]map[string]string{
	"ask":  {"write": "none"},
	"hire": {"write": "scratch", "ledger": "read"},
}

func TestAskRoleRefusalLeavesNothing(t *testing.T) {
	type refused struct {
		name, code, subject, needs string
		limits                     map[string]string
		honour                     fence.Slat
		reach                      driver.LaunchReach
	}
	all := driver.LaunchReach{WritesWorkdir: true, RunsCommands: true}
	cases := []refused{
		{name: "write below reach", code: role.CodeLimitNotHeld, subject: "write", limits: oneStepBelow["ask"], reach: all},
		{name: "read", code: role.CodeLimitNotHeld, subject: "read", limits: map[string]string{"read": "worktree"}, reach: all},
		{name: "needs commands", code: role.CodeNeedUnmet, subject: "commands", needs: "commands", reach: driver.LaunchReach{WritesWorkdir: true}},
		{name: "needs worktree", code: role.CodeNeedUnmet, subject: "worktree", needs: "worktree", reach: all},
	}
	for subject, unheld := range map[string]struct {
		word string
		slat fence.Slat
	}{
		"write": {"scratch", fence.SlatFS}, "web": {"off", mediatedOnly}, "net": {"none", fence.SlatNet},
		"services": {"none", fence.SlatServices}, "ledger": {"none", fence.SlatLedger}, "secrets": {"none", fence.SlatSecrets},
	} {
		cases = append(cases, refused{name: "unheld " + subject, code: role.CodeLimitNotHeld, subject: subject, limits: map[string]string{subject: unheld.word}, honour: unheld.slat, reach: all})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			launcher := newRoleLauncher(t)
			launcher.reach = tc.reach
			launcher.honour = map[fence.Slat]bool{tc.honour: true}
			opts := testOpts(t, "question")
			opts.Role = testRole(t, tc.limits, tc.needs)
			_, err := Ask(context.Background(), opts, launcher)
			wantRefusal(t, err, tc.code, tc.subject)
			wantAbsent(t, opts.RegistryRoot, opts.BlobRoot, opts.EnvelopeRoot, opts.ScratchRoot, opts.LogDir)
			if launcher.starts != 0 {
				t.Fatal("a refused ask started the peer")
			}
			if tc.honour == "" {
				return
			}
			launcher.honour = nil
			if _, err := Ask(context.Background(), opts, launcher); err != nil || launcher.starts != 1 {
				t.Fatalf("the same role did not run once the limit was held: starts=%d err=%v", launcher.starts, err)
			}
		})
	}
}

func TestAskRecordsTheRoleItRan(t *testing.T) {
	launcher := newRoleLauncher(t)
	opts := testOpts(t, "question")
	opts.Role = testRole(t, map[string]string{"write": "scratch", "net": "none", "web": "off"}, "commands, scratch")
	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatal(err)
	}
	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Role == nil || row.Role.Name != "fixture" || row.Role.SHA256 != opts.Role.SHA256 || row.Role.Text != opts.Role.Text {
		t.Fatalf("recorded role = %+v", row.Role)
	}
	seen := false
	for _, ev := range readEvents(t, opts.LogDir) {
		data, _ := ev["data"].(map[string]interface{})
		if got, ok := data["role"].(map[string]interface{}); ok {
			seen = got["name"] == "fixture" && got["sha256"] == opts.Role.SHA256
		}
	}
	if !seen {
		t.Fatal("no event names the role and its hash")
	}
}

func TestPolicyCoversAskWithNoRole(t *testing.T) {
	launcher := newRoleLauncher(t)
	opts := testOpts(t, "question")
	opts.BudgetGetenv = policyEnv(t, oneStepBelow["ask"])
	_, err := Ask(context.Background(), opts, launcher)
	wantRefusal(t, err, role.CodePolicyNotHeld, "write")
	wantAbsent(t, opts.RegistryRoot, opts.BlobRoot, opts.EnvelopeRoot, opts.ScratchRoot, opts.LogDir)

	dir, err := role.Dir(opts.BudgetGetenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "policy.yaml"), []byte("write: scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var load *role.LoadError
	if _, err := Ask(context.Background(), opts, launcher); !errors.As(err, &load) {
		t.Fatalf("an incomplete policy did not stop the ask: %v", err)
	}
	wantAbsent(t, opts.RegistryRoot, opts.ScratchRoot)
	if launcher.starts != 0 {
		t.Fatal("a refused ask started the peer")
	}
}

func TestPanelRefusesWhole(t *testing.T) {
	good, bad := newRoleLauncher(t), newRoleLauncher(t)
	first := testOpts(t, "question")
	second := first
	second.Role = testRole(t, oneStepBelow["ask"], "")
	_, err := MintAskPlan(context.Background(), []AskOptions{first, second}, []driver.Launcher{good, bad})
	wantRefusal(t, err, role.CodeLimitNotHeld, "write")
	wantAbsent(t, first.RegistryRoot, first.BlobRoot, first.ScratchRoot, first.LogDir)
}

func TestHireRoleRefusalLeavesNothing(t *testing.T) {
	for _, voices := range []int{1, 2} {
		for subject, word := range oneStepBelow["hire"] {
			for _, byPolicy := range []bool{false, true} {
				t.Run(fmt.Sprintf("%d %s policy=%t", voices, subject, byPolicy), func(t *testing.T) {
					launcher := newRoleLauncher(t)
					ledger := &mintLedgerProbe{}
					opts := testHireOpts(t, gitTestRepo(t))
					opts.Voices, opts.BeadRunner = voices, ledger
					limits := map[string]string{subject: word}
					code := role.CodeLimitNotHeld
					if byPolicy {
						code = role.CodePolicyNotHeld
						opts.Getenv = policyEnv(t, limits)
					} else {
						opts.Role = testRole(t, limits, "")
					}
					_, err := MintHire(context.Background(), opts, launcher)
					if voices == 1 {
						_, err = Hire(context.Background(), opts, launcher)
					}
					wantRefusal(t, err, code, subject)
					wantAbsent(t, opts.RegistryRoot, opts.WorktreeRoot, opts.BlobRoot, opts.EnvelopeRoot, opts.LogDir)
					if ledger.creates+ledger.claims+launcher.starts != 0 {
						t.Fatalf("a refused hire had effects: %+v starts=%d", ledger, launcher.starts)
					}
				})
			}
		}
	}
}

func TestHireRecordsTheRoleOnEveryRow(t *testing.T) {
	launcher := newRoleLauncher(t)
	opts := testHireOpts(t, gitTestRepo(t))
	opts.BeadRunner = bead.NoopRunner{}
	opts.Role = testRole(t, map[string]string{"write": "worktree"}, "commands, worktree")
	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range result.Voices {
		if v.Row.Role == nil || v.Row.Role.SHA256 != opts.Role.SHA256 {
			t.Fatalf("voice row role = %+v", v.Row.Role)
		}
	}
	if !strings.Contains(launcher.capturedBrief, "You are the fixture.") {
		t.Fatalf("the peer did not get the persona: %q", launcher.capturedBrief)
	}
}

func TestPolicyCoversPlannedHire(t *testing.T) {
	opts, req := plannedFixture(t, 2)
	ledger := &mintLedgerProbe{}
	opts.BeadRunner = ledger
	req.PrepareRuntime = plannedRuntime(t, ledger)
	opts.Getenv = policyEnv(t, map[string]string{"write": "scratch"})
	_, err := MintPlannedHire(context.Background(), opts, newRoleLauncher(t), req)
	wantRefusal(t, err, role.CodePolicyNotHeld, "write")
	wantAbsent(t, opts.RegistryRoot, opts.WorktreeRoot)
	if ledger.creates+ledger.claims != 0 {
		t.Fatal("a refused planned hire touched the issue tracker")
	}
}

func TestRedispatchKeepsTheRecordedRoleAndMeetsTodaysPolicy(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	opts, err := normalizeHireOptions(opts, false)
	if err != nil {
		t.Fatal(err)
	}
	events := newTestEvents(t, opts)
	recorded := testRole(t, map[string]string{"write": "worktree"}, "")
	parent := mintTestParent(t, opts, "bead-1", 2)
	setVoiceIDs(t, opts.RegistryRoot, parent, []string{
		mintTerminalVoice(t, opts, parent, registry.StateInvoking), mintTerminalVoice(t, opts, parent, registry.StateInvoking),
	})
	if _, err := registry.Update(opts.RegistryRoot, parent, func(p *registry.Row) error {
		p.Role = roleRecord(recorded)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := KillParentHire(context.Background(), opts, events, parent, false); err != nil {
		t.Fatal(err)
	}
	before := len(registryRowFilesForTest(t, opts.RegistryRoot))
	opts.Getenv = policyEnv(t, map[string]string{"write": "scratch"})
	_, err = RedispatchParentHire(context.Background(), opts, newRoleLauncher(t), events, parent)
	wantRefusal(t, err, role.CodeOverPolicy, "write")
	if len(runner.claims) != 0 || len(registryRowFilesForTest(t, opts.RegistryRoot)) != before {
		t.Fatal("a refused redispatch claimed the issue or wrote a row")
	}

	writePolicy(t, opts.Getenv, map[string]string{"write": "worktree"})
	result, err := RedispatchParentHire(context.Background(), opts, newRoleLauncher(t), events, parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range result.Voices {
		row, err := registry.Load(opts.RegistryRoot, v.EngagementID)
		if err != nil || row.Role == nil || row.Role.SHA256 != recorded.SHA256 {
			t.Fatalf("redispatched voice row = %+v err=%v", row, err)
		}
	}
}

func TestAHireAndANudgeReportAPolicySavedWithTheRoles(t *testing.T) {
	home := t.TempDir()
	getenv := func(name string) string {
		if strings.HasPrefix(name, "PEER_") {
			return ""
		}
		return home
	}
	dir, err := role.Dir(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "roles"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "roles", "policy.yaml"), []byte("read: worktree\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	launcher := newRoleLauncher(t)
	var hire, nudge strings.Builder
	hireOpts := testHireOpts(t, gitTestRepo(t))
	hireOpts.Getenv, hireOpts.Stderr = getenv, &hire
	if _, err := checkHireLaunch(hireOpts, launcher); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	opts := testNudgeOptions(root)
	opts.Getenv, opts.Stderr = getenv, &nudge
	opts.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return launcher, model, effort, nil
	}
	id := "before"
	workdir := filepath.Join(root, "scratch")
	row := nudgeTestRow("eng_nudge_stray", "codex", &registry.ContinuationRef{Kind: "conversation", ID: &id, Scope: envelope.ScopeAnySession}, &workdir)
	row.FenceRequest = DefaultAskRequest()
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatal(err)
	}
	if _, err := Nudge(t.Context(), row.EngagementID, "follow up", opts); err != nil {
		t.Fatal(err)
	}
	for verb, said := range map[string]string{"hire": hire.String(), "nudge": nudge.String()} {
		if strings.Count(said, "policy.yaml is ignored") != 1 {
			t.Errorf("a %s must warn once: %q", verb, said)
		}
	}
}

func TestNudgeUsesTheRecordedRoleAndTodaysPolicy(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	recorded := testRole(t, map[string]string{"write": "scratch"}, "")
	id := "before"
	workdir := filepath.Join(root, "scratch")
	row := nudgeTestRow("eng_nudge_role", "codex", &registry.ContinuationRef{Kind: "conversation", ID: &id, Scope: envelope.ScopeAnySession}, &workdir)
	row.FenceRequest = DefaultAskRequest()
	row.Role = roleRecord(recorded)
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatal(err)
	}
	launcher := newRoleLauncher(t)
	opts.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return launcher, model, effort, nil
	}

	opts.Getenv = policyEnv(t, map[string]string{"write": "none"})
	_, err := Nudge(context.Background(), row.EngagementID, "follow up", opts)
	wantRefusal(t, err, role.CodeOverPolicy, "write")
	after, err := registry.Load(opts.RegistryRoot, row.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Turns != row.Turns || after.State != row.State || launcher.calls != 0 {
		t.Fatalf("a refused nudge changed the row: turns=%d state=%s calls=%d", after.Turns, after.State, launcher.calls)
	}

	writePolicy(t, opts.Getenv, map[string]string{"write": "scratch"})
	dir, err := role.Dir(opts.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "roles"), 0o755); err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(recorded.Text, "write: scratch", "write: anything", 1)
	if err := os.WriteFile(filepath.Join(dir, "roles", "fixture.md"), []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Nudge(context.Background(), row.EngagementID, "follow up", opts); err != nil {
		t.Fatalf("editing the role file changed a running peer's nudge: %v", err)
	}
	if after, err = registry.Load(opts.RegistryRoot, row.EngagementID); err != nil || after.Role == nil || after.Role.SHA256 != recorded.SHA256 || launcher.calls != 1 {
		t.Fatalf("after nudge: role=%+v calls=%d err=%v", after.Role, launcher.calls, err)
	}
}

func TestNudgeRefusesARecordedRoleThatWasChanged(t *testing.T) {
	r := testRole(t, nil, "")
	record := roleRecord(r)
	record.Text = strings.Replace(record.Text, "You are the fixture.", "You are something else.", 1)
	if _, err := recordedRole(&registry.Row{Role: record}); err == nil {
		t.Fatal("a changed role record was accepted")
	}
}

type readLimitLauncher struct {
	*roleLauncher
	holds   bool
	limited bool
	unread  int
	caller  role.Caller
}

func (l *readLimitLauncher) ResetLimits() {
	l.roleLauncher.ResetLimits()
	l.limited = false
}

func (l *readLimitLauncher) CanLimitReads() bool { return l.holds }

func (l *readLimitLauncher) LimitReads() bool {
	l.limited = l.holds
	return l.holds
}

func (l *readLimitLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	l.caller = e.Caller
	if !l.limited {
		l.unread++
	}
	return l.roleLauncher.Invoke(ctx, e, brief)
}

func TestReadLimitIsAppliedByWhicheverProcessLaunches(t *testing.T) {
	reads := map[string]string{"read": role.ReadWorktree, "write": "scratch"}
	for name, set := range map[string]func(*AskOptions){
		"role":   func(o *AskOptions) { o.Role = testRole(t, reads, "") },
		"policy": func(o *AskOptions) { o.BudgetGetenv = policyEnv(t, reads) },
	} {
		t.Run(name, func(t *testing.T) {
			opts := testOpts(t, "question")
			set(&opts)
			direct := &readLimitLauncher{roleLauncher: newRoleLauncher(t), holds: true}
			if _, err := Ask(context.Background(), opts, direct); err != nil || direct.starts != 1 || direct.unread != 0 {
				t.Fatalf("starts %d without the limit %d err %v", direct.starts, direct.unread, err)
			}
			minted, err := MintAsk(opts, &readLimitLauncher{roleLauncher: newRoleLauncher(t), holds: true})
			if err != nil {
				t.Fatal(err)
			}
			worker := &readLimitLauncher{roleLauncher: newRoleLauncher(t), holds: true}
			if _, err := ResumeAsk(context.Background(), minted.EngagementID, opts, worker); err != nil || worker.starts != 1 || worker.unread != 0 {
				t.Fatalf("worker starts %d without the limit %d err %v", worker.starts, worker.unread, err)
			}
			minted, err = MintAsk(opts, &readLimitLauncher{roleLauncher: newRoleLauncher(t), holds: true})
			if err != nil {
				t.Fatal(err)
			}
			unable := &readLimitLauncher{roleLauncher: newRoleLauncher(t)}
			refused, err := ResumeAsk(context.Background(), minted.EngagementID, opts, unable)
			if err != nil || unable.starts != 0 || refused.Envelope.Status != envelope.StatusRefused || !strings.Contains(refused.Envelope.Error.Message, "read") {
				t.Fatalf("a worker that cannot limit reads started %d times, got %+v, err %v", unable.starts, refused, err)
			}
			row, err := registry.Load(opts.RegistryRoot, minted.EngagementID)
			if err != nil || row.ReadLimit != role.ReadWorktree || row.State != registry.StateError {
				t.Fatalf("row %+v err %v", row, err)
			}
			_, err = Ask(context.Background(), opts, &readLimitLauncher{roleLauncher: newRoleLauncher(t)})
			var refusal *role.Refusal
			if !errors.As(err, &refusal) || refusal.Subject != "read" {
				t.Fatalf("got %v, want a refusal on read", err)
			}
		})
	}
	plain := &readLimitLauncher{roleLauncher: newRoleLauncher(t), holds: true}
	if _, err := Ask(context.Background(), testOpts(t, "question"), plain); err != nil || plain.limited {
		t.Fatalf("an ask with no read limit was limited=%v err=%v", plain.limited, err)
	}
}

type jobLimitLauncher struct {
	*readLimitLauncher
	base string
}

func (l *jobLimitLauncher) CanLimitJobReads() bool { return l.holds }

func (l *jobLimitLauncher) LimitJobReads() bool {
	l.limited = l.holds
	return l.holds
}

func (l *jobLimitLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	l.base = e.BaseCommit
	return l.readLimitLauncher.Invoke(ctx, e, brief)
}

func TestABackgroundHireKeepsItsReadLimit(t *testing.T) {
	fresh := func(holds bool) *jobLimitLauncher {
		return &jobLimitLauncher{readLimitLauncher: &readLimitLauncher{roleLauncher: newRoleLauncher(t), holds: holds}}
	}
	mint := func() (HireOptions, string) {
		opts := testHireOptsWithResolvedBase(t, gitTestRepo(t))
		opts.Role = testRole(t, map[string]string{"read": role.ReadWorktree, "write": "worktree"}, "commands, worktree")
		minted, err := MintHire(context.Background(), opts, fresh(true))
		if err != nil {
			t.Fatal(err)
		}
		return opts, minted.EngagementID
	}
	opts, id := mint()
	worker := fresh(true)
	if _, err := ResumeHire(context.Background(), id, opts, worker); err != nil || worker.starts != 1 || worker.unread != 0 || worker.base != opts.BaseRef {
		t.Fatalf("worker starts %d without the limit %d base %q err %v", worker.starts, worker.unread, worker.base, err)
	}
	opts, id = mint()
	unable := fresh(false)
	hired, err := ResumeHire(context.Background(), id, opts, unable)
	wantRefusedHire(t, opts, hired, err, "read")
	if unable.starts != 0 {
		t.Fatalf("a worker that cannot limit reads started %d times", unable.starts)
	}
}

type changedLauncher struct {
	*jobLimitLauncher
	changed bool
}

func (l *changedLauncher) Fence(req fence.Request) (fence.Profile, error) {
	granted, err := l.jobLimitLauncher.Fence(req)
	if fs := granted[fence.SlatFS]; l.changed {
		fs.Enforcement = fence.Honor
		granted[fence.SlatFS] = fs
	}
	return granted, err
}

func TestABackgroundWorkerChecksTheLimitsAgain(t *testing.T) {
	fresh := func(changed bool) *changedLauncher {
		return &changedLauncher{&jobLimitLauncher{readLimitLauncher: &readLimitLauncher{roleLauncher: newRoleLauncher(t), holds: true}}, changed}
	}
	limits := map[string]string{"write": "worktree"}
	for _, by := range []string{"role", "policy", "tighter policy"} {
		var r *role.Role
		env := testOpts(t, "").BudgetGetenv
		switch by {
		case "role":
			r = testRole(t, limits, "")
		case "policy":
			env = policyEnv(t, limits)
		case "tighter policy":
			env = policyEnv(t, map[string]string{"read": "anything"})
		}
		changed := fresh(by != "tighter policy")
		tighten := func() {
			if by == "tighter policy" {
				writePolicy(t, env, map[string]string{"write": "none"})
			}
		}

		ask := testOpts(t, "question")
		ask.Role, ask.BudgetGetenv = r, env
		minted, err := MintAsk(ask, fresh(false))
		if err != nil {
			t.Fatal(err)
		}
		hire := testHireOptsWithResolvedBase(t, gitTestRepo(t))
		hire.Role, hire.Getenv = r, env
		job, err := MintHire(context.Background(), hire, fresh(false))
		if err != nil {
			t.Fatal(err)
		}
		tighten()
		ask.Role, hire.Role = nil, nil
		result, err := ResumeAsk(context.Background(), minted.EngagementID, ask, changed)
		if err != nil || changed.starts != 0 || result.Envelope.Status != envelope.StatusRefused || !strings.Contains(result.Envelope.Error.Message, "write") {
			t.Errorf("%s: ask started %d times, got %+v, err %v", by, changed.starts, result, err)
		}
		if row, err := registry.Load(ask.RegistryRoot, minted.EngagementID); err != nil || row.State != registry.StateError || row.FenceBasis != fence.BasisRefusedCeiling {
			t.Errorf("%s: ask row %+v err %v", by, row, err)
		}
		hired, err := ResumeHire(context.Background(), job.EngagementID, hire, changed)
		wantRefusedHire(t, hire, hired, err, "write")
		if changed.starts != 0 {
			t.Errorf("%s: hire started %d times", by, changed.starts)
		}
	}
}

func TestARecordedReadLimitOutlivesItsPolicy(t *testing.T) {
	opts := testOpts(t, "question")
	opts.BudgetGetenv = policyEnv(t, map[string]string{"read": role.ReadWorktree})
	minted, err := MintAsk(opts, &readLimitLauncher{roleLauncher: newRoleLauncher(t), holds: true})
	if err != nil {
		t.Fatal(err)
	}
	opts.BudgetGetenv = policyEnv(t, map[string]string{"read": "anything"})
	unable := &readLimitLauncher{roleLauncher: newRoleLauncher(t)}
	if _, err := ResumeAsk(context.Background(), minted.EngagementID, opts, unable); err == nil || unable.starts != 0 {
		t.Fatalf("a worker that cannot limit reads started %d times, err %v", unable.starts, err)
	}
}

type orderedLimitLauncher struct {
	*readLimitLauncher
	early int
}

func (l *orderedLimitLauncher) Fence(req fence.Request) (fence.Profile, error) {
	if !l.limited {
		l.early++
	}
	return l.readLimitLauncher.Fence(req)
}

func TestTheFenceIsReadAfterReadsAreLimited(t *testing.T) {
	reads := map[string]string{"read": role.ReadWorktree, "write": "scratch"}
	opts := testOpts(t, "question")
	opts.Role = testRole(t, reads, "")
	fresh := func() *orderedLimitLauncher {
		return &orderedLimitLauncher{readLimitLauncher: &readLimitLauncher{roleLauncher: newRoleLauncher(t), holds: true}}
	}
	asked := fresh()
	if _, err := Ask(context.Background(), opts, asked); err != nil || asked.early != 0 {
		t.Fatalf("ask read the fence %d times before limiting reads, err %v", asked.early, err)
	}
	shown := fresh()
	LaunchReach("ask", shown, opts.Role, nil, nil)
	if shown.early != 0 {
		t.Fatal("role check read the fence before limiting reads")
	}
	nudge := testNudgeOptions(t.TempDir())
	id := "before"
	workdir := filepath.Join(t.TempDir(), "scratch")
	row := nudgeTestRow("eng_nudge_limit", "codex", &registry.ContinuationRef{Kind: "conversation", ID: &id, Scope: envelope.ScopeAnySession}, &workdir)
	row.FenceRequest, row.Role, row.ReadLimit = DefaultAskRequest(), roleRecord(opts.Role), role.ReadWorktree
	if err := registry.Create(nudge.RegistryRoot, row); err != nil {
		t.Fatal(err)
	}
	nudge.Getenv = opts.BudgetGetenv
	nudged := fresh()
	nudge.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return nudged, model, effort, nil
	}
	if _, err := Nudge(context.Background(), row.EngagementID, "follow up", nudge); err != nil || nudged.early != 0 {
		t.Fatalf("nudge read the fence %d times before limiting reads, err %v", nudged.early, err)
	}
}

func TestAReadLimitThatKeepsWritesNeedsNothingElse(t *testing.T) {
	opts := testOpts(t, "question")
	opts.Role = testRole(t, map[string]string{"read": role.ReadWorktree, "write": "scratch"}, "")
	l := &readLimitLauncher{roleLauncher: newRoleLauncher(t), holds: true}
	if _, err := Ask(context.Background(), opts, l); err != nil || l.starts != 1 || !l.limited {
		t.Fatalf("starts %d limited %v err %v", l.starts, l.limited, err)
	}
}

func TestABackgroundWorkerFollowsAPolicyTightenedSinceItsStart(t *testing.T) {
	searches := map[string]string{"read": role.ReadWorktree, "write": "worktree", "web": "on", "net": "none", "secrets": "none"}
	for name, tc := range map[string]struct {
		role    map[string]string
		tighten map[string]string
		hidden  string
		refusal string
	}{
		"reads":        {tighten: map[string]string{"read": role.ReadWorktree}},
		"web":          {role: searches, tighten: map[string]string{"web": "off"}, refusal: "web is on; policy.yaml allows off"},
		"sites":        {role: map[string]string{"read": role.ReadWorktree, "write": "worktree", "net": "[go.dev]", "secrets": "none"}, tighten: map[string]string{"net": "[x.com]"}, refusal: "net is go.dev; policy.yaml allows x.com"},
		"hidden files": {hidden: "hidden: {also: [~/keys]}\n", refusal: "more files to hide"},
	} {
		t.Run(name, func(t *testing.T) {
			fresh := func() *jobLimitLauncher { return &jobLimitLauncher{readLimitLauncher: webLauncher(t, true)} }
			env := policyEnv(t, nil)
			ask := testOpts(t, "question")
			hire := testHireOptsWithResolvedBase(t, gitTestRepo(t))
			ask.BudgetGetenv, hire.Getenv = env, env
			if tc.role != nil {
				ask.Role, hire.Role = testRole(t, tc.role, ""), testRole(t, tc.role, "")
			}
			minted, err := MintAsk(ask, fresh())
			if err != nil {
				t.Fatal(err)
			}
			job, err := MintHire(context.Background(), hire, fresh())
			if err != nil {
				t.Fatal(err)
			}
			writePolicy(t, env, tc.tighten)
			dir, err := role.Dir(env)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "policy.yaml")
			policy, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, append(policy, tc.hidden...), 0o600); err != nil {
				t.Fatal(err)
			}
			ask.Role, hire.Role = nil, nil
			asked, hired := fresh(), fresh()
			result, askErr := ResumeAsk(context.Background(), minted.EngagementID, ask, asked)
			hireResult, hireErr := ResumeHire(context.Background(), job.EngagementID, hire, hired)
			if tc.refusal != "" {
				if askErr != nil || asked.starts != 0 || !strings.Contains(result.Envelope.Error.Message, tc.refusal) {
					t.Errorf("ask: starts %d, got %+v, err %v", asked.starts, result, askErr)
				}
				wantRefusedHire(t, hire, hireResult, hireErr, tc.refusal)
				if hired.starts != 0 {
					t.Errorf("hire: starts %d", hired.starts)
				}
				return
			}
			if askErr != nil || asked.starts != 1 || asked.unread != 0 || hireErr != nil || hired.starts != 1 || hired.unread != 0 {
				t.Errorf("ask: starts %d without the limit %d err %v; hire: starts %d without it %d err %v", asked.starts, asked.unread, askErr, hired.starts, hired.unread, hireErr)
			}
			for id, caller := range map[string]role.Caller{minted.EngagementID: asked.caller, job.EngagementID: hired.caller} {
				if caller.ID != id || caller.Limits["read"] != role.ReadWorktree {
					t.Errorf("worker %s inherited the wrong read limit: %+v", id, caller)
				}
			}
			for root, id := range map[string]string{ask.RegistryRoot: minted.EngagementID, hire.RegistryRoot: job.EngagementID} {
				if row, err := registry.Load(root, id); err != nil || row.ReadLimit != role.ReadWorktree {
					t.Errorf("row %+v err %v", row, err)
				}
			}
		})
	}
}

func wantRefusedHire(t *testing.T, opts HireOptions, got *HireResult, err error, reason string) {
	t.Helper()
	if err != nil || len(got.Voices) != 1 || !got.Voices[0].Refused {
		t.Fatalf("hire was not refused: %+v err %v", got, err)
	}
	id := got.Voices[0].EngagementID
	if row, err := registry.Load(opts.RegistryRoot, id); err != nil || row.State != registry.StateError {
		t.Errorf("row %+v err %v", row, err)
	}
	env, err := envelope.ReadTurn(opts.EnvelopeRoot, id, 0)
	if err != nil || env.Status != envelope.StatusRefused || !strings.HasPrefix(env.Error.Code, "role_") && !strings.HasPrefix(env.Error.Code, "policy_") || !strings.Contains(env.Error.Message, reason) {
		t.Errorf("saved result %+v err %v", env, err)
	}
}

func TestOpenSavedVariablesRefuseEveryTurn(t *testing.T) {
	old := procwall.CheckSaved
	t.Cleanup(func() { procwall.CheckSaved = old })
	found := func() error { return errors.New("saved variables are open") }
	clean := func() error { return nil }
	limits := map[string]string{"secrets": "none"}

	launcher := newRoleLauncher(t)
	launcher.reach = driver.LaunchReach{WritesWorkdir: true, RunsCommands: true}
	opts := testOpts(t, "question")
	opts.Role = testRole(t, limits, "")

	procwall.CheckSaved = found
	if _, err := Ask(context.Background(), opts, launcher); err == nil || !strings.Contains(err.Error(), "saved variables are open") || launcher.starts != 0 {
		t.Fatalf("ask while they are open: starts=%d err=%v", launcher.starts, err)
	}
	procwall.CheckSaved = clean
	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatal(err)
	}
	before := "before"
	if _, err := registry.Update(opts.RegistryRoot, result.EngagementID, func(row *registry.Row) error {
		row.Continuation = &registry.ContinuationRef{Kind: "conversation", ID: &before, Scope: envelope.ScopeAnySession}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	starts := launcher.starts

	procwall.CheckSaved = found
	nudge := NudgeOptions{RegistryRoot: opts.RegistryRoot, BlobRoot: opts.BlobRoot, EnvelopeRoot: opts.EnvelopeRoot, LogDir: opts.LogDir, Stderr: io.Discard, Getenv: opts.BudgetGetenv,
		ResolveLauncher: func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
			return launcher, "", "", nil
		}}
	if _, err := Nudge(context.Background(), result.EngagementID, "more", nudge); err == nil || !strings.Contains(err.Error(), "saved variables are open") || launcher.starts != starts {
		t.Fatalf("second turn after they opened: starts=%d err=%v", launcher.starts, err)
	}

	launcher.reach.RunsCommands = false
	if err := setLimits("ask", launcher, "", "none", false, nil); err != nil {
		t.Fatalf("a peer that runs no commands: %v", err)
	}
}
