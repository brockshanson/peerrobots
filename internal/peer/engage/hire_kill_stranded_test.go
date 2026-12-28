package engage

import (
	"context"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestKillParentHire_RetiresSoloStrandedRow(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}

	id := "eng_stranded_solo"
	row := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            id,
		Name:                    "stranded-" + id,
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "process",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisNoInvocation,
		CreatedAt:               time.Now().UTC().Format(time.RFC3339),
	}
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("registry.Create: %v", err)
	}

	result, err := KillParentHire(context.Background(), opts, events, id, false)
	if err != nil {
		t.Fatalf("KillParentHire: %v", err)
	}
	if result.Outcome != "error" || result.NoOp {
		t.Fatalf("expected outcome=error NoOp=false, got %+v", result)
	}
	if len(result.Warnings) != 0 {
		t.Fatalf("expected no warnings for a solo row with no voices, got %+v", result.Warnings)
	}

	reloaded, err := registry.Load(opts.RegistryRoot, id)
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	if reloaded.State != registry.StateError {
		t.Fatalf("row state = %s, want a terminal state (error) after kill", reloaded.State)
	}
}
