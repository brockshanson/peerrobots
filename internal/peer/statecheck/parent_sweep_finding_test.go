package statecheck_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func baseRow(id, verb string, state registry.State) *registry.Row {
	return &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion, EngagementID: id, Name: "statecheck-" + id,
		Verb: verb, Seat: "codex", DriverTier: "process", Tenure: "bounded", Integration: "none",
		State: state, Brief: registry.BriefRef{SHA256: strings.Repeat("0", 64), Path: os.DevNull},
		Fence: fence.DegenerateProfile(), FenceBasis: fence.BasisApplied, ModelRequested: "statecheck",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
}

func replaceEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, assignment := range env {
		if !strings.HasPrefix(assignment, prefix) {
			out = append(out, assignment)
		}
	}
	return append(out, prefix+value)
}

type removeOnReleaseRunner struct {
	path    string
	removed bool
}

func (*removeOnReleaseRunner) Create(context.Context, string, string, string, string) (string, error) {
	return "statecheck-f06", nil
}
func (*removeOnReleaseRunner) Claim(context.Context, string, string) error   { return nil }
func (*removeOnReleaseRunner) Comment(context.Context, string, string) error { return nil }
func (*removeOnReleaseRunner) Close(context.Context, string, string) error   { return nil }
func (r *removeOnReleaseRunner) Release(context.Context, string, string, string) error {
	err := os.Remove(r.path)
	r.removed = err == nil
	return err
}

func TestParentSweepIgnoresDisappearedLeaseSidecar(t *testing.T) {
	root := filepath.Join(t.TempDir(), "registry")
	parentID, voiceID := "eng_000_parent", "eng_001_voice"
	beadID := "statecheck-f06"
	parent := baseRow(parentID, "hire", registry.StateInvoking)
	parent.FenceBasis = fence.BasisNoInvocation
	parent.Voices = 1
	parent.BeadID = &beadID
	if err := registry.Create(root, parent); err != nil {
		t.Fatal(err)
	}
	parentRef := parentID
	voice := baseRow(voiceID, "hire", registry.StateError)
	voice.ParentEngagementID = &parentRef
	if err := registry.Create(root, voice); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Update(root, parentID, func(row *registry.Row) error {
		row.VoiceEngagementIDs = []string{voiceID}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	leasePath := filepath.Join(root, "eng_zzz.lease.json")
	if err := os.WriteFile(leasePath, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &removeOnReleaseRunner{path: leasePath}
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	sweep, err := reaper.SweepParentedHires(reaper.ParentSweepOptions{
		RegistryRoot: root,
		Stderr:       devnull,
		Bead:         runner,
		BeadActor:    "statecheck",
	})
	if !runner.removed {
		t.Fatal("F-06 fixture did not remove the lease sidecar after ReadDir")
	}
	if err != nil {
		t.Fatalf("F-06: parent sweep failed after the lease sidecar disappeared: %v", err)
	}
	for _, e := range sweep.Entries {
		if e.Outcome == reaper.ParentSweepLoadError {
			t.Fatalf("F-06: parent sweep treated a cached .lease.json directory entry as a registry row: %+v", e)
		}
	}
}
