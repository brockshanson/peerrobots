package engage

import (
	"context"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

var siteLimits = map[string]string{"read": role.ReadWorktree, "write": "scratch", "net": "[go.dev]", "secrets": "none"}

func TestOnlyARoleOpensSites(t *testing.T) {
	opts := testOpts(t, "question")
	opts.BudgetGetenv = policyEnv(t, map[string]string{"net": "[go.dev, x.com]"})
	l := webLauncher(t, true)
	opts.Role = testRole(t, siteLimits, "")
	result, err := Ask(context.Background(), opts, l)
	if err != nil || l.starts != 1 || l.without != 0 {
		t.Fatalf("starts=%d without sites=%d err=%v", l.starts, l.without, err)
	}
	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil || !slices.Equal(row.NetSites, []string{"go.dev"}) || !slices.Equal(fence.SitesOnly(row.Fence[fence.SlatNet]), row.NetSites) {
		t.Fatalf("row %+v err %v", row, err)
	}
	opts.BudgetGetenv = policyEnv(t, map[string]string{"net": "anything"})
	opts.Role = testRole(t, map[string]string{"write": "scratch", "net": "anything"}, "")
	if result, err = Ask(context.Background(), opts, l); err != nil || l.starts != 2 || len(l.sites) != 0 {
		t.Fatalf("net: anything: starts=%d sites=%v err=%v", l.starts, l.sites, err)
	}
	if row, err = registry.Load(opts.RegistryRoot, result.EngagementID); err != nil || len(row.NetSites) != 0 || row.FenceRequest[fence.SlatNet] != "deny" {
		t.Fatalf("net: anything opened the network: row %+v err %v", row, err)
	}
	opts.Role = nil
	if result, err = Ask(context.Background(), opts, l); err != nil || l.starts != 3 || len(l.sites) != 0 {
		t.Fatalf("with no role: starts=%d sites=%v err=%v", l.starts, l.sites, err)
	}
	if row, err = registry.Load(opts.RegistryRoot, result.EngagementID); err != nil || len(row.NetSites) != 0 {
		t.Fatalf("row %+v err %v", row, err)
	}
}

func TestSitesThatCannotBeHeldStopTheLaunch(t *testing.T) {
	opts := testOpts(t, "question")
	opts.Role = testRole(t, siteLimits, "")
	shut := webLauncher(t, true)
	shut.shut = "this seat says why"
	_, err := Ask(context.Background(), opts, shut)
	wantRefusal(t, err, role.CodeNeedUnmet, "net")
	if shut.starts != 0 || !strings.Contains(err.Error(), "this seat says why") {
		t.Fatalf("starts=%d err=%v", shut.starts, err)
	}
	wantAbsent(t, opts.RegistryRoot, opts.ScratchRoot)

	minted, err := MintAsk(opts, webLauncher(t, true))
	if err != nil {
		t.Fatal(err)
	}
	refused, err := ResumeAsk(context.Background(), minted.EngagementID, opts, shut)
	if err != nil || shut.starts != 0 || refused.Envelope.Status != envelope.StatusRefused || !strings.Contains(refused.Envelope.Error.Message, "this seat says why") {
		t.Fatalf("a worker that cannot hold the list started %d times, got %+v, err %v", shut.starts, refused, err)
	}
}

func TestSitesAreAppliedByWhicheverProcessLaunches(t *testing.T) {
	opts := testOpts(t, "question")
	opts.Role = testRole(t, siteLimits, "")
	minted, err := MintAsk(opts, webLauncher(t, true))
	if err != nil {
		t.Fatal(err)
	}
	worker := webLauncher(t, true)
	if _, err := ResumeAsk(context.Background(), minted.EngagementID, opts, worker); err != nil || worker.starts != 1 || worker.without != 0 {
		t.Fatalf("ask worker: starts=%d without sites=%d err=%v", worker.starts, worker.without, err)
	}

	hire := testHireOptsWithResolvedBase(t, gitTestRepo(t))
	hire.Role = testRole(t, map[string]string{"read": role.ReadWorktree, "write": "worktree", "net": "[go.dev]", "secrets": "none"}, "")
	fresh := func() *jobLimitLauncher { return &jobLimitLauncher{readLimitLauncher: webLauncher(t, true)} }
	job, err := MintHire(context.Background(), hire, fresh())
	if err != nil {
		t.Fatal(err)
	}
	hired := fresh()
	if _, err := ResumeHire(context.Background(), job.EngagementID, hire, hired); err != nil || hired.starts != 1 || hired.without != 0 {
		t.Fatalf("hire worker: starts=%d without sites=%d err=%v", hired.starts, hired.without, err)
	}

	nudge := testNudgeOptions(t.TempDir())
	nudge.Getenv = policyEnv(t, map[string]string{"read": role.ReadWorktree})
	id, workdir := "before", filepath.Join(t.TempDir(), "scratch")
	row := nudgeTestRow("eng_nudge_sites", "codex", &registry.ContinuationRef{Kind: "conversation", ID: &id, Scope: envelope.ScopeAnySession}, &workdir)
	row.FenceRequest, row.NetSites = DefaultAskRequest(), []string{"go.dev"}
	if err := registry.Create(nudge.RegistryRoot, row); err != nil {
		t.Fatal(err)
	}
	nudged := webLauncher(t, true)
	nudge.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return nudged, model, effort, nil
	}
	if _, err := Nudge(context.Background(), row.EngagementID, "follow up", nudge); err != nil || !slices.Equal(nudged.sites, []string{"go.dev"}) || !nudged.limited {
		t.Fatalf("nudge: sites=%v limited=%v err=%v", nudged.sites, nudged.limited, err)
	}
}
