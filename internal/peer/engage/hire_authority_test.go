package engage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

type h3Judge struct {
	calls int
	err   error
}

func (j *h3Judge) Judge(context.Context, []gate.Candidate) (int, string, error) {
	j.calls++
	return 0, "fixture decision", j.err
}
func h3Mint(t *testing.T, n int) (HireOptions, *HireMintResult, *mintLedgerProbe) {
	return h3MintWithLauncher(t, n, &fakeLauncher{seat: "codex"})
}

func TestPrepareRecoveredHireOptions_StoredLocalLedgerUsesNoopRunner(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	opts.BeadRunner = &titleRecordingBeadRunner{}
	opts.BeadActor = "operator/fixture"
	row := &registry.Row{Ledger: registry.LedgerSkippedDevBuild}
	recovered, err := PrepareRecoveredHireOptions(context.Background(), row, opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := recovered.BeadRunner.(bead.NoopRunner); !ok {
		t.Fatalf("runner = %T, want NoopRunner", recovered.BeadRunner)
	}
	if recovered.BeadActor != "" {
		t.Fatalf("actor = %q, want empty local-only actor", recovered.BeadActor)
	}
}

func h3MintWithLauncher(t *testing.T, n int, launcher driver.Launcher) (HireOptions, *HireMintResult, *mintLedgerProbe) {
	t.Helper()
	opts, req := plannedFixture(t, n)
	ledger := &mintLedgerProbe{}
	req.PrepareRuntime = plannedRuntime(t, ledger)
	original := req.PrepareRuntime
	var rt *hireauth.Runtime
	req.PrepareRuntime = func(ctx context.Context, c PlannedHireContext) (*hireauth.Runtime, error) {
		r, e := original(ctx, c)
		rt = r
		return r, e
	}
	res, e := MintPlannedHire(context.Background(), opts, launcher, req)
	if e != nil {
		t.Fatal(e)
	}
	if rt == nil {
		t.Fatal("no runtime positive")
	}
	cfg := rt.Config()
	opts.MCPConfig = &cfg
	opts.RepoRoot = cfg.RepositoryRoot
	opts.RegistryRoot = cfg.RegistryRoot
	opts.WorktreeRoot = cfg.WorktreeRoot
	opts.ArchiveRoot = cfg.ArchiveRoot
	opts.BlobRoot = cfg.BlobRoot
	opts.EnvelopeRoot = cfg.EnvelopeRoot
	opts.LogDir = cfg.LogDir
	return opts, res, ledger
}
func h3Terminal(t *testing.T, opts HireOptions, res *HireMintResult, successes int) {
	t.Helper()
	ids := []string{res.EngagementID}
	if len(res.Voices) > 0 {
		ids = nil
		for _, v := range res.Voices {
			ids = append(ids, v.EngagementID)
		}
	}
	for i, id := range ids {
		refused := false
		for _, v := range res.Voices {
			if v.EngagementID == id && v.Refused {
				refused = true
			}
		}
		if refused {
			continue
		}
		s := struct{ ID string }{id}
		env := successEnvelope(t)
		env.EngagementID = s.ID
		env.Turn = 1
		if i >= successes {
			env.Status = envelope.StatusError
			env.Response = nil
			env.Error = &envelope.Error{Code: "fixture_failed", Message: "fixture"}
		} else {
			b, e := blob.Write(opts.BlobRoot, []byte(fmt.Sprintf("fixture answer %d", i)))
			if e != nil {
				t.Fatal(e)
			}
			env.Response = &envelope.Response{BlobPath: b.Path, SHA256: b.SHA256, Bytes: b.Bytes}
		}
		if _, _, e := envelope.Store(opts.EnvelopeRoot, env); e != nil {
			t.Fatal(e)
		}
		if _, e := registry.Update(opts.RegistryRoot, s.ID, func(r *registry.Row) error {
			r.State = registry.StateIdle
			r.Turns = 1
			if i >= successes {
				r.State = registry.StateError
			}
			return nil
		}); e != nil {
			t.Fatal(e)
		}
	}
}
func h3Events(t *testing.T, opts HireOptions) *pevent.Writer {
	t.Helper()
	w, e := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if e != nil {
		t.Fatal(e)
	}
	return w
}
func TestH3WorkerRestoresRuntimeAndKeepsOneVoiceAttempt(t *testing.T) {
	opts, res, _ := h3Mint(t, 1)
	launch := &fakeLauncher{seat: "codex", invokeErr: errors.New("fixture provider failed")}
	r, e := ResumeHire(context.Background(), res.EngagementID, opts, launch)
	if e != nil || r == nil {
		t.Fatal("valid recovered worker", e)
	}
	if launch.capturedBrief == "" {
		t.Fatal("fake provider not reached")
	}
	if _, e = ResumeHire(context.Background(), res.EngagementID, opts, launch); e == nil {
		t.Fatal("voice replay accepted")
	}
	if r, e := registry.Load(opts.RegistryRoot, res.EngagementID); e != nil || r.State != registry.StateError {
		t.Fatal(r, e)
	}
}

func TestResumeHire_MCPRecoveryRetainsExecutionBaseWhenLegacyRowLacksBaseCommit(t *testing.T) {
	opts, minted, _ := h3Mint(t, 1)
	row, err := registry.Load(opts.RegistryRoot, minted.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Workdir == nil || row.BaseCommit == "" {
		t.Fatalf("minted MCP row lacks workdir/base_commit: %+v", row)
	}
	if _, err := registry.Update(opts.RegistryRoot, minted.EngagementID, func(current *registry.Row) error {
		current.BaseCommit = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(*row.Workdir, "pre-resume-work.txt"), []byte("legacy lane work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "pre-resume-work.txt"}, {"commit", "-q", "-m", "move legacy lane before resume"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = *row.Workdir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	launcher := &h3SuccessfulLauncher{&fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t), artifactContent: []byte("fixture complete answer")}}
	result, err := ResumeHire(context.Background(), minted.EngagementID, opts, launcher)
	if err != nil || result == nil || len(result.Voices) != 1 {
		t.Fatalf("ResumeHire legacy MCP row = %+v, %v", result, err)
	}
	event := lastEventDataForTest(t, opts.LogDir, minted.EngagementID, string(pevent.EngagementCaptured))
	effect, ok := event["effect_observation"].(map[string]interface{})
	if !ok || effect["basis"] != "base" || effect["added"] != float64(2) || effect["deleted"] != float64(0) {
		t.Fatalf("recovered MCP diff_shape = %+v, want +2/-0 against execution base", effect)
	}
}
func TestH3FinishUsesReservedJudgeAndCheapShortcuts(t *testing.T) {
	for successes := 0; successes <= 2; successes++ {
		t.Run(fmt.Sprint(successes), func(t *testing.T) {
			opts, res, _ := h3Mint(t, 2)
			h3Terminal(t, opts, res, successes)
			judge := &h3Judge{}
			opts.mcpJudge = judge
			r, e := FinishParent(context.Background(), opts, h3Events(t, opts), res.EngagementID)
			if errors.Is(e, gate.ErrNoneFinished) != (successes == 0) || (successes > 0 && e != nil) || r == nil {
				t.Fatal("valid finish", e)
			}
			want := 0
			if successes == 2 {
				want = 1
			}
			if judge.calls != want {
				t.Fatal("wrong reserved judge calls", judge.calls, want)
			}
			before := judge.calls
			if _, e = FinishParent(context.Background(), opts, h3Events(t, opts), res.EngagementID); e == nil || judge.calls != before {
				t.Fatal("election replay")
			}
		})
	}
}
func TestH3AuthorityRefusalDoesNotFallThroughKillCleanup(t *testing.T) {
	opts, res, ledger := h3Mint(t, 2)
	h3Terminal(t, opts, res, 2)
	opts.mcpJudge = &h3Judge{err: hireauth.Refuse("hire_capability_unavailable")}
	events := h3Events(t, opts)
	before, e := os.ReadFile(filepath.Join(opts.RegistryRoot, res.EngagementID+".json"))
	if e != nil {
		t.Fatal(e)
	}
	r, e := KillParentHire(context.Background(), opts, events, res.EngagementID, true)
	if !hireauth.IsRefusal(e) {
		t.Fatal("authority refusal lost", r, e)
	}
	p, e := registry.Load(opts.RegistryRoot, res.EngagementID)
	if e != nil || p.State != registry.StateInvoking || p.GateClaimedBy == nil {
		t.Fatal("refusal destroyed custody", p, e)
	}
	if ledger.releases != 0 {
		t.Fatal("authority released ledger", ledger.releases)
	}
	for _, v := range res.Voices {
		row, e := registry.Load(opts.RegistryRoot, v.EngagementID)
		if e != nil || row.State != registry.StateIdle || row.Workdir == nil {
			t.Fatal("authority fell through kill", e)
		}
	}
	after, _ := os.ReadFile(filepath.Join(opts.RegistryRoot, res.EngagementID+".json"))
	if string(before) == string(after) {
		t.Fatal("positive election claim missing")
	}
}
func TestH3ReservedJudgeRequiresFreshTokenAndOneUse(t *testing.T) {
	opts, res, _ := h3Mint(t, 2)
	h3Terminal(t, opts, res, 2)
	p, _ := registry.Load(opts.RegistryRoot, res.EngagementID)
	var e error
	opts, e = PrepareRecoveredHireOptions(context.Background(), p, opts)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = claimElection(opts.RegistryRoot, p.EngagementID, res.Voices[0].EngagementID, func(r *registry.Row) error { return checkHireAuthority(context.Background(), opts, r) }); e != nil {
		t.Fatal(e)
	}
	cs := []gate.Candidate{}
	for _, v := range res.Voices {
		cs = append(cs, gate.Candidate{EngagementID: v.EngagementID, Status: "success"})
	}
	mechanical := &h3Judge{}
	j := &reservedJudge{opts: opts, mechanical: mechanical}
	if _, _, e = j.Judge(context.Background(), cs); !hireauth.IsRefusal(e) || mechanical.calls != 0 {
		t.Fatal("restored marker became permit", e)
	}
	j.attempt = &electionAttempt{parent: p.EngagementID, claimant: res.Voices[0].EngagementID}
	if _, _, e = j.Judge(context.Background(), cs); e != nil || mechanical.calls != 1 {
		t.Fatal("fresh attempt positive", e)
	}
	if _, _, e = j.Judge(context.Background(), cs); !hireauth.IsRefusal(e) || mechanical.calls != 1 {
		t.Fatal("judge replay", e)
	}
}
func TestH3MissingFamilyRefusesBeforeClaimAndRedispatch(t *testing.T) {
	opts, res, ledger := h3Mint(t, 2)
	os.Remove(filepath.Join(opts.RegistryRoot, res.Voices[1].EngagementID+".json"))
	p, _ := registry.Load(opts.RegistryRoot, res.EngagementID)
	if _, e := FinishParent(context.Background(), opts, h3Events(t, opts), res.EngagementID); !hireauth.IsRefusal(e) {
		t.Fatal("missing family accepted", e)
	}
	p2, _ := registry.Load(opts.RegistryRoot, res.EngagementID)
	if p2.GateClaimedBy != nil || p.State != p2.State || ledger.releases != 0 {
		t.Fatal("partial plan mutated")
	}
	if _, e := RedispatchParentHire(context.Background(), opts, &fakeLauncher{seat: "codex"}, h3Events(t, opts), res.EngagementID); !hireauth.IsRefusal(e) {
		t.Fatal("MCP redispatch accepted", e)
	}
}
func TestH3MCPReapersPreserveCustody(t *testing.T) {
	opts, res, ledger := h3Mint(t, 2)
	h3Terminal(t, opts, res, 0)
	p := res.EngagementID
	before, _ := os.ReadFile(filepath.Join(opts.RegistryRoot, p+".json"))
	s, e := reaper.SweepParentedHires(reaper.ParentSweepOptions{RegistryRoot: opts.RegistryRoot, Bead: ledger})
	if e != nil || len(s.Entries) != 1 || s.Entries[0].Detail != "mcp_hire_cleanup_unsupported" {
		t.Fatal(s, e)
	}
	a, _ := os.ReadFile(filepath.Join(opts.RegistryRoot, p+".json"))
	if string(a) != string(before) || ledger.releases != 0 {
		t.Fatal("MCP reaper mutated")
	}
	rows := map[string][]byte{}
	for _, v := range res.Voices {
		rows[v.EngagementID], _ = os.ReadFile(filepath.Join(opts.RegistryRoot, v.EngagementID+".json"))
	}
	reapOpts := reaper.WorktreeReapOptions{RepoRoot: opts.RepoRoot, RegistryRoot: opts.RegistryRoot, WorktreeRoot: opts.WorktreeRoot, ArchiveRoot: opts.ArchiveRoot, EnvelopeRoot: opts.EnvelopeRoot, BaseRef: "HEAD"}
	if unproved, e := reaper.ReapEngagementWorktrees(context.Background(), reapOpts); e != nil || unproved.Removed != 0 || unproved.Skipped != 2 {
		t.Fatal("terminal MCP worktrees without a worker-stopped fact were not skipped", unproved, e)
	}
	for _, v := range res.Voices {
		if e := supervisor.RecordWorkerStopped(opts.RegistryRoot, v.EngagementID, time.Now()); e != nil {
			t.Fatal(e)
		}
	}
	w, e := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{RepoRoot: opts.RepoRoot, RegistryRoot: opts.RegistryRoot, WorktreeRoot: opts.WorktreeRoot, ArchiveRoot: opts.ArchiveRoot, EnvelopeRoot: opts.EnvelopeRoot, BaseRef: "HEAD"})
	if e != nil || w.Removed != 2 || w.Preserved != 0 {
		t.Fatal("terminal MCP worktrees were not reaped", w, e)
	}
	for id, before := range rows {
		after, _ := os.ReadFile(filepath.Join(opts.RegistryRoot, id+".json"))
		if string(after) != string(before) {
			t.Fatalf("worktree reap rewrote MCP custody row %s", id)
		}
	}
}
func TestH3MCPReapSkipsTerminalVoicesWithoutConfirmedStop(t *testing.T) {
	opts, res, _ := h3Mint(t, 2)
	h3Terminal(t, opts, res, 2)
	live, killed := res.Voices[0].EngagementID, res.Voices[1].EngagementID
	writeTestLease(t, opts.RegistryRoot, live, os.Getpid())
	if e := supervisor.RecordWorkerStopped(opts.RegistryRoot, live, time.Now()); e != nil {
		t.Fatal(e)
	}
	env := successEnvelope(t)
	env.EngagementID, env.Turn, env.Status, env.Response = killed, 2, envelope.StatusError, nil
	env.Error = &envelope.Error{Code: "terminalized", Message: "hire: parent killed by operator"}
	if _, _, e := envelope.Store(opts.EnvelopeRoot, env); e != nil {
		t.Fatal(e)
	}
	w, e := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{RepoRoot: opts.RepoRoot, RegistryRoot: opts.RegistryRoot, WorktreeRoot: opts.WorktreeRoot, ArchiveRoot: opts.ArchiveRoot, EnvelopeRoot: opts.EnvelopeRoot, BaseRef: "HEAD"})
	if e != nil || w.Removed != 0 || w.Skipped != 2 {
		t.Fatal("MCP worktree reap removed a voice whose worker may still run", w, e)
	}
	for _, entry := range w.Entries {
		if entry.Code != "live" {
			t.Fatalf("entry = %+v", entry)
		}
	}
}
func TestH3MCPReapWaitsForTheWorkerStoppedFact(t *testing.T) {
	opts, minted, _ := h3Mint(t, 1)
	id := minted.EngagementID
	l := &h3SuccessfulLauncher{&fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t), artifactContent: []byte("fixture complete answer")}}
	reached, release := make(chan struct{}), make(chan struct{})
	workerStopHook = func(stopping string) {
		if stopping == id {
			close(reached)
			<-release
		}
	}
	t.Cleanup(func() { workerStopHook = nil })
	done := make(chan error, 1)
	go func() {
		_, e := ResumeHire(context.Background(), id, opts, l)
		done <- e
	}()
	<-reached
	if e := os.Remove(filepath.Join(opts.RegistryRoot, id+".lease.json")); e != nil {
		t.Fatal(e)
	}
	reapOpts := reaper.WorktreeReapOptions{RepoRoot: opts.RepoRoot, RegistryRoot: opts.RegistryRoot, WorktreeRoot: opts.WorktreeRoot, ArchiveRoot: opts.ArchiveRoot, EnvelopeRoot: opts.EnvelopeRoot, BaseRef: "HEAD"}
	during, e := reaper.ReapEngagementWorktrees(context.Background(), reapOpts)
	if e != nil || during.Removed != 0 || len(during.Entries) != 1 || during.Entries[0].Code != "live" || !strings.Contains(during.Entries[0].Reason, "no record that its worker stopped") {
		close(release)
		<-done
		t.Fatalf("reap before the worker published its stop = %+v %v", during, e)
	}
	close(release)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	after, e := reaper.ReapEngagementWorktrees(context.Background(), reapOpts)
	if e != nil || len(after.Entries) != 1 || after.Entries[0].Code == "live" {
		t.Fatalf("reap after the worker stopped = %+v %v", after, e)
	}
}
func TestH3VoiceClaimConcurrentCalls(t *testing.T) {
	opts, res, _ := h3Mint(t, 1)
	row, _ := registry.Load(opts.RegistryRoot, res.EngagementID)
	opts, e := PrepareRecoveredHireOptions(context.Background(), row, opts)
	if e != nil {
		t.Fatal(e)
	}
	var mu sync.Mutex
	wins := 0
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := registry.Update(opts.RegistryRoot, row.EngagementID, func(r *registry.Row) error {
				if e := checkHireAuthority(context.Background(), opts, r); e != nil {
					return e
				}
				if r.State != registry.StateMinting {
					return errors.New("already claimed")
				}
				r.State = registry.StateInvoking
				return nil
			})
			if e == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatal("voice claims", wins)
	}
}

func TestH3ReaperPreservesPlainParentWithMCPChildren(t *testing.T) {
	opts, res, ledger := h3Mint(t, 2)
	h3Terminal(t, opts, res, 0)
	p, e := registry.Load(opts.RegistryRoot, res.EngagementID)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(p)
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(opts.RegistryRoot, p.EngagementID+".json")
	if e = os.WriteFile(path, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = registry.TrustAll(opts.RegistryRoot); e != nil {
		t.Fatal(e)
	}
	plain, e := registry.Load(opts.RegistryRoot, p.EngagementID)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := registry.MCPAdmissionOf(plain); ok {
		t.Fatal("plain parent fixture did not lose marker")
	}
	s, e := reaper.SweepParentedHires(reaper.ParentSweepOptions{RegistryRoot: opts.RegistryRoot, Bead: ledger})
	if e != nil || len(s.Entries) != 1 || s.Entries[0].Detail != "mcp_hire_cleanup_unsupported" {
		t.Fatal("mixed family not preserved", s, e)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(raw) || ledger.releases != 0 {
		t.Fatal("mixed family mutated/released")
	}
}

type h3SuccessfulLauncher struct{ *fakeLauncher }

func (l *h3SuccessfulLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	if e.Workdir == nil {
		return nil, errors.New("fixture workdir absent")
	}
	if err := os.WriteFile(filepath.Join(*e.Workdir, "fixture-work.txt"), []byte("fixture captured work"), 0600); err != nil {
		return nil, err
	}
	return l.fakeLauncher.Invoke(ctx, e, brief)
}
func TestH3SuccessfulWorkerCapturesAndReturnsVerifiedBody(t *testing.T) {
	opts, minted, _ := h3Mint(t, 1)
	l := &h3SuccessfulLauncher{&fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t), artifactContent: []byte("fixture complete answer")}}
	r, e := ResumeHire(context.Background(), minted.EngagementID, opts, l)
	if e != nil || r == nil || len(r.Voices) != 1 {
		t.Fatal("successful worker", r, e)
	}
	v := r.Voices[0]
	if v.Failed || v.Refused || v.Envelope == nil || v.Envelope.Status != envelope.StatusSuccess || !v.Capture.Captured {
		t.Fatal("worker did not capture successful work", v.Capture, v.CaptureError)
	}
	row, e := registry.Load(opts.RegistryRoot, minted.EngagementID)
	if e != nil || row.State != registry.StateIdle {
		t.Fatal("terminal result", e)
	}
	page, e := (resultread.Reader{RegistryRoot: opts.RegistryRoot, EnvelopeRoot: opts.EnvelopeRoot, BlobRoot: opts.BlobRoot}).ReadPage(resultread.PageQuery{Selection: resultread.Selection{ID: row.EngagementID, Turn: 1}, MaxBytes: 65536})
	if e != nil || !page.DigestVerified || page.Text != "fixture complete answer" {
		t.Fatal("canonical body", page, e)
	}
}

func TestH3PlainCLIFamilyIgnoresUnrelatedCorruptPool(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	opts.Voices = 2
	res, e := MintHire(context.Background(), opts, &fakeLauncher{seat: "codex"})
	if e != nil {
		t.Fatal(e)
	}
	h3Terminal(t, opts, res, 2)
	if e = os.WriteFile(filepath.Join(opts.RegistryRoot, ".ask-admissions.state"), []byte("{corrupt"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = (askbudget.Service{}).LookupPlan(context.Background(), opts.RegistryRoot, res.EngagementID); e == nil {
		t.Fatal("corrupt pool control did not refuse")
	}
	opts.Judge = &h3Judge{}
	r, e := FinishParent(context.Background(), opts, h3Events(t, opts), res.EngagementID)
	if e != nil || r == nil {
		t.Fatal("ordinary CLI incorrectly depended on unrelated quota", e)
	}
}

type h3SelectiveFence struct {
	*fakeLauncher
	allow, calls int
}

func (l *h3SelectiveFence) Fence(r fence.Request) (fence.Profile, error) {
	l.calls++
	if l.calls > l.allow {
		return fence.Profile{}, errors.New("fixture fence refusal")
	}
	return l.fakeLauncher.Fence(r)
}
func TestH3CanonicalTurnZeroRefusalsRemainCandidates(t *testing.T) {
	for _, successes := range []int{0, 1, 2} {
		t.Run(fmt.Sprint(successes), func(t *testing.T) {
			n := successes + 1
			if successes == 0 {
				n = 2
			}
			launcher := &h3SelectiveFence{fakeLauncher: &fakeLauncher{seat: "codex"}, allow: successes}
			opts, res, ledger := h3MintWithLauncher(t, n, launcher)
			if successes == 0 {
				if !res.Refused || res.Planned.Grant.ChargedUnits != 3 {
					t.Fatal("all refused custody", res)
				}
				row, e := registry.Load(opts.RegistryRoot, res.Planned.Grant.PlanID)
				if e != nil || row.State != registry.StateError || row.Turns != 0 {
					t.Fatal(row, e)
				}
				return
			}
			h3Terminal(t, opts, res, successes)
			judge := &h3Judge{}
			opts.mcpJudge = judge
			r, e := FinishParent(context.Background(), opts, h3Events(t, opts), res.EngagementID)
			if e != nil || r == nil {
				t.Fatal("canonical turn0 refusal stranded parent", e)
			}
			want := 0
			if successes == 2 {
				want = 1
			}
			if judge.calls != want || ledger.releases != 0 || res.Planned.Grant.ChargedUnits != n+1 {
				t.Fatal("wrong judge/charge/cleanup", judge.calls, res.Planned.Grant.ChargedUnits)
			}
			v, e := registry.Load(opts.RegistryRoot, res.Voices[len(res.Voices)-1].EngagementID)
			if e != nil || v.Turns != 0 {
				t.Fatal("refused candidate turn changed", v, e)
			}
		})
	}
}
func TestH3FreshRuntimeOverridesAmbientRunnerAndKeepsLauncherActor(t *testing.T) {
	opts, req := plannedFixture(t, 1)
	ledger := &h3ActorLedger{}
	opts.BeadActor = "launcher/actor"
	opts.BeadRunner = &mintLedgerProbe{}
	req.PrepareRuntime = plannedRuntime(t, ledger)
	r, e := MintPlannedHire(context.Background(), opts, &fakeLauncher{seat: "codex"}, req)
	if e != nil || r == nil || ledger.creates != 1 || ledger.claims != 1 || ledger.actor != "launcher/actor" {
		t.Fatal("fresh runtime runner or launcher actor not consumed", r, e, ledger)
	}
	row, e := registry.Load(opts.RegistryRoot, r.EngagementID)
	if e != nil || row.BeadActor != "launcher/actor" {
		t.Fatal("row does not record the launcher actor", row, e)
	}
}

func TestPlannedHireRefusesWithoutLauncherActor(t *testing.T) {
	opts, req := plannedFixture(t, 1)
	ledger := &h3ActorLedger{}
	opts.BeadActor = ""
	req.PrepareRuntime = plannedRuntime(t, ledger)
	_, e := MintPlannedHire(context.Background(), opts, &fakeLauncher{seat: "codex"}, req)
	if !hireauth.IsRefusal(e) || e.Error() != bead.ActorRequiredCode || ledger.creates != 0 {
		t.Fatal("missing actor not refused before any tracker write", e, ledger)
	}
}

type h3ActorLedger struct {
	mintLedgerProbe
	actor string
}

func (l *h3ActorLedger) Claim(ctx context.Context, id, actor string) error {
	l.actor = actor
	return l.mintLedgerProbe.Claim(ctx, id, actor)
}
func TestH3FreshRuntimeRejectsMismatchedStateRoot(t *testing.T) {
	opts, req := plannedFixture(t, 1)
	ledger := &mintLedgerProbe{}
	base := plannedRuntime(t, ledger)
	req.PrepareRuntime = func(ctx context.Context, c PlannedHireContext) (*hireauth.Runtime, error) {
		c.RegistryRoot = filepath.Join(c.RegistryRoot, "wrong")
		return base(ctx, c)
	}
	r, e := MintPlannedHire(context.Background(), opts, &fakeLauncher{seat: "codex"}, req)
	if !hireauth.IsRefusal(e) || r != nil || ledger.creates != 0 {
		t.Fatal("mismatched runtime started", r, e)
	}
	if _, e = os.Stat(opts.RegistryRoot); !os.IsNotExist(e) {
		t.Fatal("state root mutated before runtime identity refusal")
	}
}
func TestH3DirectSharedInvokeRejectsRawOptions(t *testing.T) {
	opts, res, _ := h3Mint(t, 1)
	row, e := registry.Load(opts.RegistryRoot, res.EngagementID)
	if e != nil {
		t.Fatal(e)
	}
	prep := &hirePrep{row: row, workdir: *row.Workdir, effectiveBrief: "fixture", granted: row.Fence}
	l := &fakeLauncher{seat: "codex", invokeErr: errors.New("fake driver failure")}
	opts.BaseRef = row.BaseCommit
	if _, e = invokeHireVoice(context.Background(), opts, l, h3Events(t, opts), prep); !hireauth.IsRefusal(e) {
		t.Fatal("direct shared invoke bypassed bound runtime", e)
	}
	after, _ := registry.Load(opts.RegistryRoot, row.EngagementID)
	if after.State != registry.StateMinting || l.capturedBrief != "" {
		t.Fatal("direct shared invoke effects")
	}
}
func TestH3ClaimCrashGapDoesNotReplayJudge(t *testing.T) {
	opts, res, _ := h3Mint(t, 2)
	h3Terminal(t, opts, res, 2)
	parent, e := registry.Load(opts.RegistryRoot, res.EngagementID)
	if e != nil {
		t.Fatal(e)
	}
	opts, e = PrepareRecoveredHireOptions(context.Background(), parent, opts)
	if e != nil {
		t.Fatal(e)
	}
	owner := res.Voices[0].EngagementID
	if _, e = claimElection(opts.RegistryRoot, parent.EngagementID, owner, func(r *registry.Row) error { return checkHireAuthority(context.Background(), opts, r) }); e != nil {
		t.Fatal(e)
	}
	judge := &h3Judge{}
	opts.mcpJudge = judge
	if _, e = FinishParent(context.Background(), opts, h3Events(t, opts), parent.EngagementID); e == nil || judge.calls != 0 {
		t.Fatal("claimed crash gap replayed judge", e, judge.calls)
	}
	p, _ := registry.Load(opts.RegistryRoot, parent.EngagementID)
	if p.State != registry.StateInvoking || p.GateClaimedBy == nil || *p.GateClaimedBy != owner {
		t.Fatal("claim was reset")
	}
}
func TestH3InvalidCandidateNeverJudgesOrCleansUp(t *testing.T) {
	for _, mode := range []string{"oversize", "digest", "missing", "utf8"} {
		t.Run(mode, func(t *testing.T) {
			opts, res, ledger := h3Mint(t, 2)
			h3Terminal(t, opts, res, 2)
			id := res.Voices[0].EngagementID
			env, e := loadLatestEnvelope(opts.EnvelopeRoot, id)
			if e != nil {
				t.Fatal(e)
			}
			switch mode {
			case "missing":
				os.Remove(env.Response.BlobPath)
			case "digest":
				os.WriteFile(env.Response.BlobPath, []byte("altered"), 0600)
			case "oversize", "utf8":
				body := []byte{0xff}
				if mode == "oversize" {
					body = make([]byte, (2<<20)+1)
				}
				ref, e := blob.Write(opts.BlobRoot, body)
				if e != nil {
					t.Fatal(e)
				}
				env.Response = &envelope.Response{BlobPath: ref.Path, SHA256: ref.SHA256, Bytes: ref.Bytes, Store: blob.StoreName}
				if _, _, e = envelope.Store(opts.EnvelopeRoot, env); e != nil {
					t.Fatal(e)
				}
			}
			judge := &h3Judge{}
			opts.mcpJudge = judge
			if _, e = FinishParent(context.Background(), opts, h3Events(t, opts), res.EngagementID); !hireauth.IsRefusal(e) {
				t.Fatal("invalid candidate accepted", mode, e)
			}
			p, _ := registry.Load(opts.RegistryRoot, res.EngagementID)
			if judge.calls != 0 || ledger.releases != 0 || p.State != registry.StateInvoking {
				t.Fatal("invalid input caused paid/cleanup effects")
			}
		})
	}
}
func TestH3RefusedLoserHasTruthfulRetirement(t *testing.T) {
	l := &h3SelectiveFence{fakeLauncher: &fakeLauncher{seat: "codex"}, allow: 1}
	opts, res, _ := h3MintWithLauncher(t, 2, l)
	h3Terminal(t, opts, res, 1)
	r, e := FinishParent(context.Background(), opts, h3Events(t, opts), res.EngagementID)
	if e != nil {
		t.Fatal(e)
	}
	id := res.Voices[1].EngagementID
	v, e := registry.Load(opts.RegistryRoot, id)
	if e != nil {
		t.Fatal(e)
	}
	var files []string
	filepath.WalkDir(opts.ArchiveRoot, func(p string, d os.DirEntry, e error) error {
		if e == nil && !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	t.Logf("refused loser state=%s retiredAt=%v archivedResult=%v artifactFiles=%v workdir=%v", v.State, v.RetiredAt, r.ArchivedLosers[id], files, v.Workdir)
	if v.State != registry.StateRetired || v.RetireReason == nil || v.RetiredAt == nil || r.ArchivedLosers[id] == nil {
		t.Fatal("refused loser archive did not produce a recorded schema-valid retirement")
	}
}
func TestH3InvalidLedgerAcknowledgementKeepsAttemptedUnknownCustody(t *testing.T) {
	opts, req := plannedFixture(t, 1)
	root := t.TempDir()
	log := filepath.Join(root, "operations")
	exe := fakecli.Install(t, root, "bd", fakecli.Config{
		Stdout:    `{"id":"--unclaim"}`,
		Record:    &fakecli.Record{Path: log, Append: true, Args: "space"},
		Responses: []fakecli.Response{fakecli.ForArg(2, "show", `[{"id":"fixture-parent"}]`, 0)},
	})
	opts.ParentBeadID = "fixture-parent"
	req.PrepareRuntime = func(ctx context.Context, c PlannedHireContext) (*hireauth.Runtime, error) {
		return hireauth.Prepare(ctx, hireauth.Config{RepositoryRoot: c.Execution.RepositoryRoot, RegistryRoot: c.RegistryRoot, WorktreeRoot: c.WorktreeRoot, ArchiveRoot: c.Execution.ArchiveRoot, BlobRoot: c.BlobRoot, EnvelopeRoot: c.EnvelopeRoot, LogDir: c.LogDir, Dependencies: &hireauth.Dependencies{CleanRelease: func() bool { return true }, LookPath: func(string) (string, error) { return exe, nil }}}, c.Execution)
	}
	launcher := &mintFenceProbe{fakeLauncher: &fakeLauncher{seat: "codex"}}
	res, e := MintPlannedHire(context.Background(), opts, launcher, req)
	if e == nil || res == nil || res.Planned == nil {
		t.Fatal("invalid acknowledgement started", res, e)
	}
	c := res.Planned
	if c.BeadCreate != MintUnknown || c.BeadClaim != MintUnattempted || c.BeadID != "" || c.Reservation != MintConfirmed || c.Grant == nil || c.Grant.ChargedUnits != 1 || launcher.calls != 0 {
		t.Fatal("ack failure custody fabricated", c, launcher.calls)
	}
	b, e := os.ReadFile(log)
	if e != nil || strings.Count(string(b), "\n") != 2 || strings.Contains(string(b), "dep add") || strings.Contains(string(b), "update") {
		t.Fatal("invalid acknowledgement caused followups", string(b), e)
	}
	if g, e := req.Service.LookupPlan(context.Background(), opts.RegistryRoot, req.Plan.ID); e != nil || g == nil || g.Grant.ChargedUnits != 1 {
		t.Fatal("admission lost after unknown create", g, e)
	}
}
func TestH3MissingParentRefusesBeforeAdmissionOrCreate(t *testing.T) {
	opts, req := plannedFixture(t, 1)
	root := t.TempDir()
	log := filepath.Join(root, "operations")
	exe := fakecli.Install(t, root, "bd", fakecli.Config{
		Record: &fakecli.Record{Path: log, Append: true, ArgIndex: fakecli.Arg(2)},
		Responses: []fakecli.Response{
			fakecli.ForArg(2, "show", "[]", 1),
			fakecli.ForArg(2, "create", `{"id":"fixture-created"}`, 0),
			fakecli.ForArg(2, "dep", "", 2),
		},
	})
	opts.ParentBeadID = "fixture-missing-parent"
	req.PrepareRuntime = func(ctx context.Context, c PlannedHireContext) (*hireauth.Runtime, error) {
		return hireauth.Prepare(ctx, hireauth.Config{RepositoryRoot: c.Execution.RepositoryRoot, RegistryRoot: c.RegistryRoot, WorktreeRoot: c.WorktreeRoot, ArchiveRoot: c.Execution.ArchiveRoot, BlobRoot: c.BlobRoot, EnvelopeRoot: c.EnvelopeRoot, LogDir: c.LogDir, Dependencies: &hireauth.Dependencies{CleanRelease: func() bool { return true }, LookPath: func(string) (string, error) { return exe, nil }}}, c.Execution)
	}
	res, e := MintPlannedHire(context.Background(), opts, &fakeLauncher{seat: "codex"}, req)
	if e == nil {
		t.Fatal("missing parent accepted", res)
	}
	b, _ := os.ReadFile(log)
	grant, lookupErr := req.Service.LookupPlan(context.Background(), opts.RegistryRoot, req.Plan.ID)
	t.Logf("parent query/creation operations=%q retainedGrant=%v lookupError=%v result=%v", string(b), grant != nil, lookupErr, res != nil)
	if strings.Contains(string(b), "create\n") || strings.Contains(string(b), "dep\n") {
		t.Error("missing parent caused ledger creation/dependency effects")
	}
	if lookupErr != nil || grant != nil {
		t.Error("missing parent consumed admission")
	}
}

func TestH3OptionalParentReadPrecedesReservation(t *testing.T) {
	for _, parent := range []string{"", "fixture-parent"} {
		t.Run(parent, func(t *testing.T) {
			opts, req := plannedFixture(t, 1)
			root := t.TempDir()
			log := filepath.Join(root, "operations")
			exe := fakecli.Install(t, root, "bd", fakecli.Config{
				Record: &fakecli.Record{Path: log, Append: true, ArgIndex: fakecli.Arg(2)},
				Responses: []fakecli.Response{
					fakecli.ForArg(2, "show", `[{"id":"fixture-parent"}]`, 0),
					fakecli.ForArg(2, "create", `{"id":"fixture-created"}`, 0),
				},
			})
			opts.ParentBeadID = parent
			req.PrepareRuntime = func(ctx context.Context, c PlannedHireContext) (*hireauth.Runtime, error) {
				return hireauth.Prepare(ctx, hireauth.Config{RepositoryRoot: c.Execution.RepositoryRoot, RegistryRoot: c.RegistryRoot, WorktreeRoot: c.WorktreeRoot, ArchiveRoot: c.Execution.ArchiveRoot, BlobRoot: c.BlobRoot, EnvelopeRoot: c.EnvelopeRoot, LogDir: c.LogDir, Dependencies: &hireauth.Dependencies{CleanRelease: func() bool { return true }, LookPath: func(string) (string, error) { return exe, nil }}}, c.Execution)
			}
			res, e := MintPlannedHire(context.Background(), opts, &fakeLauncher{seat: "codex"}, req)
			if e != nil || res == nil || res.Planned.Grant == nil {
				t.Fatal("valid parent/no parent failed", res, e)
			}
			b, _ := os.ReadFile(log)
			want := "create\nupdate\n"
			if parent != "" {
				want = "show\ncreate\ndep\nupdate\n"
			}
			if string(b) != want {
				t.Fatal("parent lookup ordering/no-parent query", string(b), want)
			}
		})
	}
}

func TestH3ParentReadFailuresRemainPreAdmission(t *testing.T) {
	for _, mode := range []string{"not-found", "mismatch", "corrupt", "oversize", "canceled", "canceled during the read"} {
		t.Run(mode, func(t *testing.T) {
			opts, req := plannedFixture(t, 1)
			root := t.TempDir()
			log := filepath.Join(root, "operations")
			cfg := fakecli.Config{ExitCode: 1, Record: &fakecli.Record{Path: log, Append: true, ArgIndex: fakecli.Arg(2)}}
			switch mode {
			case "mismatch":
				cfg = fakecli.Config{Stdout: `[{"id":"other"}]`, Record: cfg.Record}
			case "corrupt":
				cfg = fakecli.Config{Stdout: "{invalid", Record: cfg.Record}
			case "oversize":
				cfg = fakecli.Config{StdoutBytes: 65537, Record: cfg.Record}
			case "canceled during the read":
				cfg = fakecli.Config{Sleep: true, Record: cfg.Record}
			}
			exe := fakecli.Install(t, root, "bd", cfg)
			opts.ParentBeadID = "fixture-parent"
			req.PrepareRuntime = func(ctx context.Context, c PlannedHireContext) (*hireauth.Runtime, error) {
				return hireauth.Prepare(ctx, hireauth.Config{RepositoryRoot: c.Execution.RepositoryRoot, RegistryRoot: c.RegistryRoot, WorktreeRoot: c.WorktreeRoot, ArchiveRoot: c.Execution.ArchiveRoot, BlobRoot: c.BlobRoot, EnvelopeRoot: c.EnvelopeRoot, LogDir: c.LogDir, Dependencies: &hireauth.Dependencies{CleanRelease: func() bool { return true }, LookPath: func(string) (string, error) { return exe, nil }}}, c.Execution)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch mode {
			case "canceled":
				cancel()
			case "canceled during the read":
				go func() {
					for ctx.Err() == nil {
						if b, _ := os.ReadFile(log); strings.HasSuffix(string(b), "\n") {
							cancel()
						}
						time.Sleep(10 * time.Millisecond)
					}
				}()
			}
			launch := &mintFenceProbe{fakeLauncher: &fakeLauncher{seat: "codex"}}
			res, e := MintPlannedHire(ctx, opts, launch, req)
			if e == nil || res != nil || launch.calls != 0 {
				t.Fatal("failed parent query acquired custody/effects", res, e, launch.calls)
			}
			b, _ := os.ReadFile(log)
			if mode != "canceled" && string(b) != "show\n" {
				t.Fatal("not a single read-only parent query", string(b))
			}
			if mode == "canceled" && len(b) != 0 {
				t.Fatal("canceled query started", string(b))
			}
			for _, p := range []string{opts.RegistryRoot, opts.LogDir, opts.BlobRoot, opts.WorktreeRoot, opts.EnvelopeRoot} {
				if _, e := os.Stat(p); !os.IsNotExist(e) {
					t.Fatal("parent refusal created hire output", p, e)
				}
			}
		})
	}
}

func TestAGeminiHireOverMCPIsFoundWhereItsWorktreeWasMoved(t *testing.T) {
	opts, req := plannedFixture(t, 2)
	opts.Seat = "gemini"
	named, moved := opts.WorktreeRoot, filepath.Join(t.TempDir(), "worktrees")
	opts.WorktreeRoot = moved
	prepare := req.PrepareRuntime
	var cfg hireauth.Config
	req.PrepareRuntime = func(ctx context.Context, c PlannedHireContext) (*hireauth.Runtime, error) {
		r, err := prepare(ctx, c)
		if err == nil {
			cfg = r.Config()
		}
		return r, err
	}
	res, err := MintPlannedHire(t.Context(), opts, &fakeLauncher{seat: "gemini"}, req)
	if err != nil {
		t.Fatal(err)
	}
	cfg.WorktreeRoot, opts.MCPConfig = named, &cfg
	t.Setenv("PEERROBOTS_DIR", "/set/since")
	before := outsideTemp
	t.Cleanup(func() { outsideTemp = before })
	recover := func(to string) error {
		outsideTemp = func(root string, getenv func(string) string) string {
			if root != named || getenv("PEERROBOTS_DIR") != "" {
				return root
			}
			return to
		}
		row, err := registry.Load(opts.RegistryRoot, res.EngagementID)
		if err != nil {
			t.Fatal(err)
		}
		got, err := PrepareRecoveredHireOptions(t.Context(), row, opts)
		if err != nil {
			return err
		}
		return got.binding.Runtime().Recheck(t.Context())
	}
	if err := recover(moved); err != nil {
		t.Errorf("a moved worktree: %v", err)
	}
	if err := recover(named); !hireauth.IsRefusal(err) {
		t.Errorf("a worktree in neither place: %v", err)
	}
	for _, v := range res.Voices {
		if _, err := registry.Update(opts.RegistryRoot, v.EngagementID, func(row *registry.Row) error { row.Seat = "codex"; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if err := recover(moved); !hireauth.IsRefusal(err) {
		t.Errorf("another agent's worktree in Gemini's place: %v", err)
	}
}
