package reaper

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func markNewer(t *testing.T, root, id string) []byte {
	t.Helper()
	path := filepath.Join(root, id+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	newer := bytes.Replace(data, []byte(`"`+registry.SchemaVersion+`"`), []byte(`"3.99.0", "later_field": true`), 1)
	if bytes.Equal(newer, data) {
		t.Fatalf("%s has no version to raise", id)
	}
	if err := os.WriteFile(path, newer, 0o600); err != nil {
		t.Fatal(err)
	}
	return newer
}

func TestSweepsLeaveNewerJobsAlone(t *testing.T) {
	root := t.TempDir()
	log, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	mixed := writeParentSweepParent(t, root, nil, "bead-newer")
	voice := writeParentSweepVoice(t, root, mixed, registry.StateInvoking)
	if _, err := registry.Update(root, mixed, func(r *registry.Row) error {
		r.Voices, r.VoiceEngagementIDs = 1, []string{voice}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	writeExpiredLease(t, root, voice, 999999)
	panel := writeAskPlanSweepParent(t, root)
	solo := &registry.Row{EngagementSchemaVersion: registry.SchemaVersion, EngagementID: "eng_newer_solo", Seat: "codex", State: registry.StateInvoking}
	if err := registry.Create(root, solo); err != nil {
		t.Fatal(err)
	}
	writeExpiredLease(t, root, solo.EngagementID, 999999)
	saved := map[string][]byte{}
	for _, id := range []string{voice, panel, solo.EngagementID} {
		saved[id] = markNewer(t, root, id)
	}
	if saved[mixed], err = os.ReadFile(filepath.Join(root, mixed+".json")); err != nil {
		t.Fatal(err)
	}

	hires, err := SweepParentedHires(ParentSweepOptions{RegistryRoot: root, Host: "test-host", Probe: deadProbe, Stderr: log})
	if err != nil {
		t.Fatal(err)
	}
	kept := false
	for _, entry := range hires.Entries {
		kept = kept || (entry.ParentEngagementID == mixed && entry.Outcome == ParentSweepSkipped && strings.Contains(entry.Detail, "newer peer"))
	}
	if !kept {
		t.Errorf("hire with a newer copy: %+v", hires.Entries)
	}
	panels, err := SweepAskPlans(AskPlanSweepOptions{RegistryRoot: root, Host: "test-host", Probe: deadProbe, Stderr: log})
	if err != nil || len(panels.Errors) != 0 || len(panels.Entries) != 0 {
		t.Errorf("panels: %+v %v", panels, err)
	}
	alone, err := SweepStrandedInvocations(StrandedInvocationSweepOptions{RegistryRoot: root, Host: "test-host", Probe: deadProbe, Stderr: log})
	if err != nil || len(alone.Errors) != 0 || len(alone.Terminalized) != 0 {
		t.Errorf("single jobs: %+v %v", alone, err)
	}
	for id, want := range saved {
		if got, err := os.ReadFile(filepath.Join(root, id+".json")); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s changed: %v %s", id, err, got)
		}
	}
	notes, err := os.ReadFile(log.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{mixed, panel, solo.EngagementID} {
		if !strings.Contains(string(notes), "kept "+id+": a newer peer saved this job") {
			t.Errorf("no reason given for keeping %s: %s", id, notes)
		}
	}
}
