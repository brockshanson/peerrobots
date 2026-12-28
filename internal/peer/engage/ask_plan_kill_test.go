package engage

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func writeLocalDeadLease(t *testing.T, dir, id string) {
	t.Helper()
	host, err := os.Hostname()
	if err != nil {
		t.Fatalf("hostname: %v", err)
	}
	l := supervisor.Lease{
		LeaseSchemaVersion: supervisor.LeaseSchemaVersion,
		EngagementID:       id,
		Pid:                999999,
		Host:               host,
		ClockSource:        "test",
		RenewedAt:          time.Now().UTC().Format(time.RFC3339),
		LeaseExpiresAt:     time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		LeaseTTLSeconds:    3600,
		RenewalCount:       1,
	}
	data, err := json.Marshal(&l)
	if err != nil {
		t.Fatalf("marshal lease: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".lease.json"), data, 0o644); err != nil {
		t.Fatalf("write lease: %v", err)
	}
}

func TestAskKill_LastPlanChildSettlesThePlanParent(t *testing.T) {
	base := testOpts(t, "plan child")
	okEnv := &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel("gpt-5.6-terra"),
		Usage:           envelope.UnreportedUsage(),
	}
	launchers := []driver.Launcher{
		&fakeLauncher{seat: "codex", invokeEnv: okEnv},
		&fakeLauncher{seat: "codex", invokeEnv: okEnv},
	}
	options := []AskOptions{base, base}
	options[1].Request = "second child"
	plan, err := MintAskPlan(context.Background(), options, launchers)
	if err != nil {
		t.Fatalf("MintAskPlan: %v", err)
	}
	first, second := plan.Children[0].EngagementID, plan.Children[1].EngagementID

	if _, err := ResumeAsk(context.Background(), first, plan.Options[0], launchers[0]); err != nil {
		t.Fatalf("ResumeAsk first child: %v", err)
	}
	if _, err := registry.Update(base.RegistryRoot, second, func(r *registry.Row) error {
		r.State = registry.StateInvoking
		return nil
	}); err != nil {
		t.Fatalf("advance second child: %v", err)
	}
	writeLocalDeadLease(t, base.RegistryRoot, second)

	events, err := pevent.NewWriter(base.LogDir, base.SessionID, base.RunID)
	if err != nil {
		t.Fatalf("event writer: %v", err)
	}
	res, err := KillAsk(plan.Options[1], events, second)
	if err != nil {
		t.Fatalf("KillAsk: %v", err)
	}
	if res.Outcome != "cancelled" {
		t.Fatalf("kill outcome = %+v, want cancelled", res)
	}
	parent, err := registry.Load(base.RegistryRoot, plan.ParentID)
	if err != nil {
		t.Fatalf("load plan parent: %v", err)
	}
	if parent.State != registry.StateIdle {
		t.Fatalf("plan parent state = %s after its last running child was cancelled, want idle (one child succeeded)", parent.State)
	}
}

func TestAskPlan_MintsAfterClockStepBack(t *testing.T) {
	base := testOpts(t, "q")
	admittedAt := time.Date(2026, 10, 17, 1, 2, 3, 0, time.UTC)
	base.BudgetClock = func() time.Time { return admittedAt.Add(-30 * time.Second) }
	okEnv := &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel("gpt-5.6-terra"),
		Usage:           envelope.UnreportedUsage(),
	}
	ahead := base
	ahead.BudgetClock = func() time.Time { return admittedAt }
	if _, err := MintAskContext(context.Background(), ahead, &fakeLauncher{seat: "codex", invokeEnv: okEnv}); err != nil {
		t.Fatalf("admission while the clock ran ahead: %v", err)
	}
	launchers := []driver.Launcher{&fakeLauncher{seat: "codex", invokeEnv: okEnv}, &fakeLauncher{seat: "codex", invokeEnv: okEnv}}
	plan, err := MintAskPlan(context.Background(), []AskOptions{base, base}, launchers)
	if err != nil {
		t.Fatalf("MintAskPlan after a clock step-back: %v", err)
	}
	ids := []string{plan.ParentID}
	for _, child := range plan.Children {
		ids = append(ids, child.EngagementID)
	}
	for _, id := range ids {
		row, err := registry.Load(base.RegistryRoot, id)
		if err != nil {
			t.Fatalf("load plan row %s: %v", id, err)
		}
		if want := admittedAt.Format(time.RFC3339); row.CreatedAt != want {
			t.Errorf("row %s created_at = %q, want admission high-water mark %q", id, row.CreatedAt, want)
		}
	}
}

func TestAskPlan_RejectsRowBeyondAdmissionHighWater(t *testing.T) {
	base := testOpts(t, "q")
	admittedAt := time.Date(2026, 10, 17, 1, 2, 3, 0, time.UTC)
	base.BudgetClock = func() time.Time { return admittedAt.Add(-30 * time.Second) }
	ahead := base
	clock := admittedAt
	ahead.BudgetClock = func() time.Time {
		now := clock
		clock = admittedAt.Add(time.Second)
		return now
	}
	launcher := &fakeLauncher{seat: "codex"}
	prior, err := MintAskContext(context.Background(), ahead, launcher)
	if err != nil {
		t.Fatalf("mint before the clock stepped back: %v", err)
	}
	row, err := registry.Load(base.RegistryRoot, prior.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if want := admittedAt.Add(time.Second).Format(time.RFC3339); row.CreatedAt != want {
		t.Fatalf("fixture row timestamp = %q, want %q", row.CreatedAt, want)
	}
	_, err = MintAskPlan(context.Background(), []AskOptions{base, base}, []driver.Launcher{launcher, launcher})
	if code := askbudget.Code(err); code != "budget_evidence_invalid" {
		t.Fatalf("plan with future row evidence = %q (%v), want budget_evidence_invalid", code, err)
	}
}
