package engage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/testutil/beadtest"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func plannedFixture(t *testing.T, n int) (HireOptions, PlannedHireRequest) {
	t.Helper()
	opts := testHireOpts(t, gitTestRepo(t))
	beadtest.Trust(t, bead.SetTrust, opts.RepoRoot)
	opts.Voices = n
	opts.BaseRef = "HEAD"
	opts.Stderr = io.Discard
	opts.BeadActor = "fixture/peer-hire"
	newID := func() string {
		s, e := idgen.NewEngagementID()
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	q := askbudget.PlanRequest{Kind: askbudget.KindHire}
	for i := 0; i < n; i++ {
		q.Slots = append(q.Slots, askbudget.Slot{ID: newID(), Role: fmt.Sprintf("voice_%d", i)})
	}
	if n == 1 {
		q.ID = q.Slots[0].ID
	} else {
		q.ID = newID()
		q.Slots = append(q.Slots, askbudget.Slot{ID: newID(), Role: "judge"})
	}
	at := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	req := PlannedHireRequest{Plan: q, Service: askbudget.Service{Clock: func() time.Time { return at }}, Policy: askbudget.Policy{Limit: 24, WindowSeconds: 3600}, Now: func() time.Time { return at.Add(-time.Hour) }, PrepareRuntime: plannedRuntime(t, opts.BeadRunner)}
	return opts, req
}

type mintLedgerProbe struct {
	bead.NoopRunner
	creates, claims, releases int
	create                    func() error
	claim                     func() error
	releaseErr                error
}

func (p *mintLedgerProbe) Create(ctx context.Context, a, b, c, _ string) (string, error) {
	p.creates++
	if p.create != nil {
		if e := p.create(); e != nil {
			return "fixture-bead", e
		}
	}
	return "fixture-bead", nil
}
func (p *mintLedgerProbe) Claim(ctx context.Context, id, actor string) error {
	p.claims++
	if p.claim != nil {
		return p.claim()
	}
	return nil
}
func (p *mintLedgerProbe) Release(context.Context, string, string, string) error {
	p.releases++
	return p.releaseErr
}

type mintFenceProbe struct {
	*fakeLauncher
	before func()
	calls  int
}

func (p *mintFenceProbe) Fence(r fence.Request) (fence.Profile, error) {
	p.calls++
	if p.before != nil {
		p.before()
	}
	return p.fakeLauncher.Fence(r)
}
func TestPlannedMintOneToFourPreservesMembershipAndOriginalCustody(t *testing.T) {
	for n := 1; n <= 4; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			opts, req := plannedFixture(t, n)
			ledger := &mintLedgerProbe{}
			opts.BeadRunner = ledger
			req.PrepareRuntime = plannedRuntime(t, ledger)
			ledger.create = func() error {
				g, e := req.Service.LookupPlan(context.Background(), opts.RegistryRoot, req.Plan.ID)
				if e != nil || g == nil || g.Grant.ChargedUnits != len(req.Plan.Slots) {
					t.Fatal("ledger effect before complete durable reservation", e)
				}
				return nil
			}
			launcher := &mintFenceProbe{fakeLauncher: &fakeLauncher{seat: "codex"}}
			launcher.before = func() {
				if n > 1 {
					p, e := registry.Load(opts.RegistryRoot, req.Plan.ID)
					if e != nil {
						t.Fatal(e)
					}
					want := []string{}
					for _, s := range req.Plan.Slots {
						if s.Role != "judge" {
							want = append(want, s.ID)
						}
					}
					if !reflect.DeepEqual(p.VoiceEngagementIDs, want) {
						t.Fatal("parent first write lost complete planned list")
					}
					a, ok := registry.MCPAdmissionOf(p)
					if !ok || a.RowRole != "parent" || !reflect.DeepEqual(a.Grant.Slots, req.Plan.Slots) {
						t.Fatal("parent custody incomplete before first voice")
					}
				}
			}
			result, e := MintPlannedHire(context.Background(), opts, launcher, req)
			if e != nil || result == nil {
				t.Fatalf("planned mint: %+v %v", result, e)
			}
			c := result.Planned
			if c == nil || c.Reservation != MintConfirmed || c.Grant.ChargedUnits != len(req.Plan.Slots) || c.BeadClaim != MintConfirmed {
				t.Fatal(c)
			}
			if launcher.capturedBrief != "" || launcher.calls != n || ledger.creates != 1 || ledger.claims != 1 {
				t.Fatal("mint invocation/effect count")
			}
			for i := 0; i < n; i++ {
				slot := req.Plan.Slots[i]
				row, e := registry.Load(opts.RegistryRoot, slot.ID)
				if e != nil {
					t.Fatal(e)
				}
				a, ok := registry.MCPAdmissionOf(row)
				if !ok || a.VoiceIndex == nil || *a.VoiceIndex != i || !reflect.DeepEqual(a.Grant, *c.Grant) || a.Execution.BaseCommit != c.Execution.BaseCommit || row.CreatedAt < c.Grant.AdmittedAt {
					t.Fatal("voice original custody/time", a, row)
				}
				if c.Members[i].Row != MintConfirmed || c.Members[i].RowObservation != "present" || row.State != registry.StateMinting {
					t.Fatal(c.Members[i])
				}
				head, e := exec.Command("git", "-C", *row.Workdir, "rev-parse", "HEAD").Output()
				if e != nil || string(head) != c.Execution.BaseCommit+"\n" {
					t.Fatal("mutable base used", string(head), e)
				}
			}
			if n == 1 {
				if result.EngagementID != req.Plan.ID || len(result.Voices) != 0 {
					t.Fatal("singleton shape changed")
				}
			} else {
				if result.EngagementID != req.Plan.ID || len(result.Voices) != n || c.Members[n].Row != MintUnattempted {
					t.Fatal("multi/judge reservation shape")
				}
				if _, e := os.Stat(filepath.Join(opts.RegistryRoot, req.Plan.Slots[n].ID+".json")); !os.IsNotExist(e) {
					t.Fatal("synthetic judge row")
				}
			}
			if _, e := json.Marshal(c); e == nil {
				t.Fatal("private custody became automatic public JSON")
			}
		})
	}
}
func TestPlannedMintPreflightAndAdmissionDenialHaveNoHireEffects(t *testing.T) {
	for _, mode := range []string{"nil", "refused", "invalid-id", "capacity", "evidence"} {
		t.Run(mode, func(t *testing.T) {
			opts, req := plannedFixture(t, 2)
			ledger := &mintLedgerProbe{}
			opts.BeadRunner = ledger
			req.PrepareRuntime = plannedRuntime(t, ledger)
			launcher := &mintFenceProbe{fakeLauncher: &fakeLauncher{seat: "codex"}}
			switch mode {
			case "nil":
				req.PrepareRuntime = nil
			case "refused":
				req.PrepareRuntime = func(_ context.Context, c PlannedHireContext) (*hireauth.Runtime, error) {
					r, e := plannedRuntime(t, ledger)(context.Background(), c)
					if e != nil {
						t.Fatal(e)
					}
					return r, errors.New("release unavailable")
				}
			case "invalid-id":
				req.Plan.Slots[0].ID = "eng_bad"
			case "capacity":
				req.Policy.Limit = 1
			case "evidence":
				if err := os.MkdirAll(opts.RegistryRoot, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(opts.RegistryRoot, ".ask-admissions.state"), []byte("corrupt-owned-evidence"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			res, e := MintPlannedHire(context.Background(), opts, launcher, req)
			if e == nil {
				t.Fatal("invalid/refused mint accepted")
			}
			if ledger.creates+ledger.claims+launcher.calls != 0 {
				t.Fatal("preflight had hire effects")
			}
			for _, p := range []string{opts.LogDir, opts.BlobRoot, opts.WorktreeRoot, opts.EnvelopeRoot} {
				if _, e := os.Stat(p); !os.IsNotExist(e) {
					t.Fatal("hire output created before admission", p)
				}
			}
			if (mode == "capacity" || mode == "evidence") && (res == nil || res.Planned.Reservation != MintNotReserved || res.Planned.Grant != nil) {
				t.Fatal("denial custody")
			}
			if mode == "evidence" {
				if askbudget.Code(e) != "budget_evidence_invalid" {
					t.Fatal("wrong typed evidence failure", e)
				}
				raw, err := os.ReadFile(filepath.Join(opts.RegistryRoot, ".ask-admissions.state"))
				if err != nil || string(raw) != "corrupt-owned-evidence" {
					t.Fatal("failed admission rewrote evidence", err)
				}
			}
			if mode != "capacity" && mode != "evidence" {
				if _, e := os.Stat(opts.RegistryRoot); !os.IsNotExist(e) {
					t.Fatal("preflight created quota root")
				}
			}
		})
	}
}
func TestPlannedMintRefusalAndHardFailureKeepPartialCustody(t *testing.T) {
	for _, mode := range []string{"refused", "claim", "brief", "event", "row_collision", "row_corrupt"} {
		t.Run(mode, func(t *testing.T) {
			opts, req := plannedFixture(t, 1)
			ledger := &mintLedgerProbe{releaseErr: errors.New("release uncertain")}
			opts.BeadRunner = ledger
			req.PrepareRuntime = plannedRuntime(t, ledger)
			launcher := &mintFenceProbe{fakeLauncher: &fakeLauncher{seat: "codex"}}
			switch mode {
			case "refused":
				launcher.fenceErr = fence.Violation{Slat: fence.SlatLedger, Requested: "write", CeilingMode: "none"}
			case "claim":
				ledger.claim = func() error { return errors.New("claim uncertain") }
			case "brief":
				ledger.claim = func() error { return os.WriteFile(opts.BlobRoot, []byte("blocked"), 0600) }
			case "row_collision":
				ledger.claim = func() error {
					return registry.Create(opts.RegistryRoot, &registry.Row{EngagementID: req.Plan.ID, Name: "foreign-fixture", Verb: "hire", Seat: "codex", State: registry.StateMinting})
				}
			case "row_corrupt":
				ledger.claim = func() error {
					return os.WriteFile(filepath.Join(opts.RegistryRoot, req.Plan.ID+".json"), []byte("{broken"), 0600)
				}
			case "event":
				launcher.before = func() {
					if e := os.Mkdir(filepath.Join(opts.LogDir, "events.jsonl"), 0700); e != nil {
						t.Fatal(e)
					}
				}
			}
			result, e := MintPlannedHire(context.Background(), opts, launcher, req)
			if result == nil || result.Planned == nil {
				t.Fatal("hard mint lost custody", e)
			}
			c := result.Planned
			if c.Reservation != MintConfirmed || c.BeadID != "fixture-bead" || c.Grant == nil {
				t.Fatal(c)
			}
			if mode == "refused" {
				if e != nil || !result.Refused || !c.Members[0].FenceRefused || c.Members[0].ObservedState != registry.StateError {
					t.Fatal("refusal custody", c, e)
				}
				row, e := registry.Load(opts.RegistryRoot, req.Plan.ID)
				if e != nil {
					t.Fatal(e)
				}
				if _, ok := registry.MCPAdmissionOf(row); !ok {
					t.Fatal("refused row omitted original grant")
				}
			} else {
				if e == nil {
					t.Fatal("injected failure not hit")
				}
				if mode == "claim" {
					if c.BeadClaim != MintUnknown || c.BeadRelease != MintUnattempted {
						t.Fatal("claim/release invented", c)
					}
				} else {
					if c.BeadRelease != MintUnknown {
						t.Fatal("failed cleanup reported confirmed", c)
					}
					if mode == "brief" && (c.Members[0].Worktree != MintConfirmed || c.Members[0].Row != MintUnattempted) {
						t.Fatal("worktree survivor lost")
					}
					if mode == "row_collision" && (c.Members[0].Row != MintUnknown || c.Members[0].RowObservation != "conflicting") {
						t.Fatal("foreign row reported as own survivor", c.Members[0])
					}
					if mode == "row_corrupt" && (c.Members[0].Row != MintUnknown || c.Members[0].RowObservation != "unavailable") {
						t.Fatal("corrupt row reported as missing or own survivor", c.Members[0])
					}
					if mode == "event" && (c.Members[0].Row != MintConfirmed || c.Members[0].RowObservation != "present") {
						t.Fatal("row created/event failed custody lost", c)
					}
				}
			}
			lookup, le := req.Service.LookupPlan(context.Background(), opts.RegistryRoot, req.Plan.ID)
			if le != nil || lookup == nil || lookup.Grant.ChargedUnits != 1 {
				t.Fatal("failure refunded reservation", le)
			}
		})
	}
}

func TestPlannedMintPinsBaseAndCopiesTrustedContext(t *testing.T) {
	opts, req := plannedFixture(t, 2)
	original := append([]askbudget.Slot(nil), req.Plan.Slots...)
	checked := false
	req.PrepareRuntime = func(ctx context.Context, c PlannedHireContext) (*hireauth.Runtime, error) {
		runtime, e := plannedRuntime(t, opts.BeadRunner)(ctx, c)
		if e != nil {
			return nil, e
		}
		checked = true
		if !plannedCommit.MatchString(c.Execution.BaseCommit) || c.Plan.ID != req.Plan.ID || c.Voices != 2 || c.Seat != "codex" {
			t.Fatal("trusted context incomplete")
		}
		c.Plan.Slots[0].ID = "eng_corrupted_callback_copy"
		c.Execution.BaseCommit = "changed"
		return runtime, nil
	}
	req.afterAdmission = func() {
		grant, e := req.Service.LookupPlan(context.Background(), opts.RegistryRoot, req.Plan.ID)
		if e != nil || grant == nil || grant.Grant.PlanID != req.Plan.ID {
			t.Fatalf("planned admission was not durable before moving HEAD: grant=%+v err=%v", grant, e)
		}
		if e := os.WriteFile(filepath.Join(opts.RepoRoot, "moved.txt"), []byte("ref moved"), 0600); e != nil {
			t.Fatal(e)
		}
		for _, args := range [][]string{{"add", "moved.txt"}, {"-c", "core.hooksPath=/dev/null", "commit", "-qm", "move configured HEAD"}} {
			cmd := exec.Command("git", args...)
			cmd.Dir = opts.RepoRoot
			if b, e := cmd.CombinedOutput(); e != nil {
				t.Fatal(e, string(b))
			}
		}
	}
	launcher := &mintFenceProbe{fakeLauncher: &fakeLauncher{seat: "codex"}}
	result, e := MintPlannedHire(context.Background(), opts, launcher, req)
	if e != nil || result == nil {
		t.Fatal(e)
	}
	if !checked || !reflect.DeepEqual(result.Planned.Plan.Slots, original) {
		t.Fatal("callback mutated immutable plan")
	}
	current, e := exec.Command("git", "-C", opts.RepoRoot, "rev-parse", "HEAD").Output()
	if e != nil || string(current) == result.Planned.Execution.BaseCommit+"\n" {
		t.Fatal("moving-ref positive control did not move")
	}
	for _, member := range result.Planned.Members {
		if member.Role == "judge" {
			continue
		}
		row, e := registry.Load(opts.RegistryRoot, member.ID)
		if e != nil || row.BaseCommit != result.Planned.Execution.BaseCommit {
			t.Fatalf("planned row %s base_commit = %q, want admission base %q (err=%v)", member.ID, row.BaseCommit, result.Planned.Execution.BaseCommit, e)
		}
		head, e := exec.Command("git", "-C", member.Workdir, "rev-parse", "HEAD").Output()
		if e != nil || string(head) != result.Planned.Execution.BaseCommit+"\n" {
			t.Fatal("siblings minted from mutable ref", e)
		}
	}
}
func TestPlannedMintPartialSiblingFailurePreservesFullPlan(t *testing.T) {
	opts, req := plannedFixture(t, 3)
	ledger := &mintLedgerProbe{releaseErr: errors.New("release uncertain")}
	opts.BeadRunner = ledger
	req.PrepareRuntime = plannedRuntime(t, ledger)
	launcher := &mintFenceProbe{fakeLauncher: &fakeLauncher{seat: "codex"}}
	launcher.before = func() {
		if launcher.calls == 1 {
			if e := os.WriteFile(filepath.Join(opts.WorktreeRoot, req.Plan.Slots[1].ID), []byte("block second worktree"), 0600); e != nil {
				t.Fatal(e)
			}
		}
	}
	result, e := MintPlannedHire(context.Background(), opts, launcher, req)
	if e == nil || result == nil || result.Planned == nil {
		t.Fatal("hard partial failure lost custody", e)
	}
	c := result.Planned
	if c.FailureStage != "voice_worktree" || c.BeadRelease != MintUnknown || c.ParentObservation != "present" || c.ParentState != registry.StateError {
		t.Fatal("parent partial facts", c)
	}
	if c.Members[0].Row != MintConfirmed || c.Members[0].RowObservation != "present" || c.Members[0].ObservedState != registry.StateMinting {
		t.Fatal("first surviving row hidden", c.Members[0])
	}
	if c.Members[1].Worktree != MintUnknown || c.Members[1].Row != MintUnattempted || c.Members[1].RowObservation != "missing" || c.Members[2].Worktree != MintUnattempted || c.Members[3].Worktree != MintUnattempted {
		t.Fatal("attempted/unknown vs unattempted plan slots", c.Members)
	}
	parent, pe := registry.Load(opts.RegistryRoot, req.Plan.ID)
	if pe != nil || len(parent.VoiceEngagementIDs) != 3 {
		t.Fatal("partial plan list shrunk", pe)
	}
	a, ok := registry.MCPAdmissionOf(parent)
	if !ok || a.Grant.ChargedUnits != 4 || !reflect.DeepEqual(a.Grant.Slots, req.Plan.Slots) {
		t.Fatal("original reservation lost")
	}
	if launcher.capturedBrief != "" || launcher.calls != 1 || ledger.releases != 1 {
		t.Fatal("partial mint auto-started/retried")
	}
}

func TestPlannedMintExplicitOffRetainsOriginalChargeOnPartialFailure(t *testing.T) {
	for _, partial := range []bool{false, true} {
		t.Run(fmt.Sprint(partial), func(t *testing.T) {
			opts, req := plannedFixture(t, 2)
			req.Policy.Off = true
			req.Policy.Limit = 1
			ledger := &mintLedgerProbe{}
			opts.BeadRunner = ledger
			req.PrepareRuntime = plannedRuntime(t, ledger)
			if partial {
				ledger.claim = func() error { return errors.New("claim unknown") }
			}
			result, e := MintPlannedHire(context.Background(), opts, &fakeLauncher{seat: "codex"}, req)
			if result == nil || result.Planned == nil || result.Planned.Grant == nil {
				t.Fatal("off original custody missing", e)
			}
			c := result.Planned
			if c.Grant.Mode != "off" || c.Decision.Enforced || c.Grant.ChargedUnits != 3 || c.Grant.CountAfter != 3 || c.Reservation != MintConfirmed {
				t.Fatal("off misreported or reservation lost", c)
			}
			if partial != (e != nil) {
				t.Fatal("partial control not hit", e)
			}
			stored, se := req.Service.LookupPlan(context.Background(), opts.RegistryRoot, req.Plan.ID)
			if se != nil || stored == nil || !reflect.DeepEqual(stored.Grant, *c.Grant) {
				t.Fatal("off grant not retained", se)
			}
			if !partial {
				for i := 0; i < 2; i++ {
					row, re := registry.Load(opts.RegistryRoot, req.Plan.Slots[i].ID)
					if re != nil {
						t.Fatal(re)
					}
					a, ok := registry.MCPAdmissionOf(row)
					if !ok || a.Grant.Mode != "off" {
						t.Fatal("durable off provenance lost")
					}
				}
			}
		})
	}
}

func TestPlannedAdmissionErrorCustodyCategories(t *testing.T) {
	for _, code := range []string{"budget_exceeded", "budget_config_invalid", "budget_evidence_invalid", "budget_io_error", "budget_deadline_exceeded", "budget_already_admitted"} {
		for _, uncertain := range []bool{false, true} {
			for _, wrapped := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/uncertain_%t/wrapped_%t", code, uncertain, wrapped), func(t *testing.T) {
					var err error = &askbudget.Error{Code: code, Uncertain: uncertain}
					if wrapped {
						err = fmt.Errorf("owned context: %w", err)
					}
					want := MintNotReserved
					if uncertain {
						want = MintUnknown
					}
					if got := plannedAdmissionFailure(err); got != want {
						t.Fatal("typed canonical uncertainty lost", got, want)
					}
				})
			}
		}
	}
	if got := plannedAdmissionFailure(errors.New("untyped unknown boundary")); got != MintUnknown {
		t.Fatal("untyped failure invented known outcome", got)
	}
}

func TestPlannedMintDuplicatePreservesOriginalCustodyWithoutNewEffects(t *testing.T) {
	opts, req := plannedFixture(t, 2)
	ledger := &mintLedgerProbe{}
	opts.BeadRunner = ledger
	req.PrepareRuntime = plannedRuntime(t, ledger)
	launcher := &mintFenceProbe{fakeLauncher: &fakeLauncher{seat: "codex"}}
	first, err := MintPlannedHire(context.Background(), opts, launcher, req)
	if err != nil || first == nil || first.Planned == nil || first.Planned.Grant == nil {
		t.Fatal("known original mint positive", err)
	}
	before, err := os.ReadFile(filepath.Join(opts.RegistryRoot, ".ask-admissions.state"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := MintPlannedHire(context.Background(), opts, launcher, req)
	if askbudget.Code(err) != "budget_already_admitted" || second == nil || second.Planned == nil || second.Planned.Reservation != MintNotReserved || second.Planned.Grant != nil {
		t.Fatal("duplicate invented fresh reservation or grant", second, err)
	}
	if ledger.creates != 1 || ledger.claims != 1 || ledger.releases != 0 || launcher.calls != 2 || launcher.capturedBrief != "" {
		t.Fatal("duplicate had new mint/provider effects", ledger, launcher.calls)
	}
	after, err := os.ReadFile(filepath.Join(opts.RegistryRoot, ".ask-admissions.state"))
	if err != nil || string(before) != string(after) {
		t.Fatal("duplicate changed original admission", err)
	}
	original, err := req.Service.LookupPlan(context.Background(), opts.RegistryRoot, req.Plan.ID)
	if err != nil || original == nil || !reflect.DeepEqual(original.Grant, *first.Planned.Grant) {
		t.Fatal("duplicate lost original custody", err)
	}
}

func plannedRuntime(t *testing.T, runner bead.Runner) func(context.Context, PlannedHireContext) (*hireauth.Runtime, error) {
	t.Helper()
	exe := fakecli.Install(t, t.TempDir(), "fake-bd", fakecli.Config{ExitCode: 99})
	return func(ctx context.Context, c PlannedHireContext) (*hireauth.Runtime, error) {
		return hireauth.Prepare(ctx, hireauth.Config{RepositoryRoot: c.Execution.RepositoryRoot, RegistryRoot: c.RegistryRoot, WorktreeRoot: c.WorktreeRoot, ArchiveRoot: c.Execution.ArchiveRoot, BlobRoot: c.BlobRoot, EnvelopeRoot: c.EnvelopeRoot, LogDir: c.LogDir, Dependencies: &hireauth.Dependencies{CleanRelease: func() bool { return true }, LookPath: func(string) (string, error) { return exe, nil }, Runner: func(string, string) (bead.Runner, error) { return runner, nil }}}, c.Execution)
	}
}
