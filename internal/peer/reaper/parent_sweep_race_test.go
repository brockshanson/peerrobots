package reaper

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestParentSweep_StepTwoNeverOverwritesADecidedParent(t *testing.T) {
	reg := filepath.Join(t.TempDir(), "registry")
	parentID := writeParentSweepParent(t, reg, nil, "bead-1")
	voiceA := writeParentSweepVoice(t, reg, parentID, registry.StateIdle)
	voiceB := writeParentSweepVoice(t, reg, parentID, registry.StateInvoking)
	claimedAt := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	sentinel := "peer-hire-finish"
	if _, err := registry.Update(reg, parentID, func(p *registry.Row) error {
		p.VoiceEngagementIDs = []string{voiceA, voiceB}
		p.Voices = 2
		p.GateClaimedBy = &sentinel
		p.GateClaimedAt = &claimedAt
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	writeExpiredLease(t, reg, voiceB, 999999)
	fired := false
	probe := func(int) bool {
		if !fired {
			fired = true
			w, src := voiceA, "judge"
			if _, err := registry.Update(reg, parentID, func(p *registry.Row) error {
				p.State = registry.StateIdle
				p.WinnerEngagementID = &w
				p.GateSource = &src
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		return false
	}
	if _, err := SweepParentedHires(ParentSweepOptions{RegistryRoot: reg, Probe: probe, Host: "test-host", Stderr: os.Stderr}); err != nil {
		t.Fatal(err)
	}
	p, err := registry.Load(reg, parentID)
	if err != nil {
		t.Fatal(err)
	}
	if p.State != registry.StateIdle {
		t.Fatalf("decided parent (winner %v) rewritten to %s by the sweep", p.WinnerEngagementID, p.State)
	}
}
