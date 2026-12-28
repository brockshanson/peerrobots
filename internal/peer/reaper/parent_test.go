package reaper

import (
	"context"
	"strings"

	"encoding/json"
	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func writeParentSweepVoice(t *testing.T, registryRoot, parentID string, state registry.State) string {
	t.Helper()
	id, err := idgen.NewEngagementID()
	if err != nil {
		t.Fatalf("mint voice id: %v", err)
	}
	parentCopy := parentID
	row := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            id,
		Name:                    "voice-" + id[len(id)-6:],
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "process",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   state,
		Brief:                   registry.BriefRef{SHA256: "0000000000000000000000000000000000000000000000000000000000000000", Path: "/dev/null", Bytes: 0},
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisApplied,
		ParentEngagementID:      &parentCopy,
		CreatedAt:               time.Now().UTC().Format(time.RFC3339),
	}
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatalf("create voice row: %v", err)
	}
	return id
}

func writeParentSweepParent(t *testing.T, registryRoot string, voiceIDs []string, beadID string) string {
	t.Helper()
	id, err := idgen.NewEngagementID()
	if err != nil {
		t.Fatalf("mint parent id: %v", err)
	}
	beadIDCopy := beadID
	row := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            id,
		Name:                    "parent-" + id[len(id)-6:],
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "process",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Brief:                   registry.BriefRef{SHA256: "1111111111111111111111111111111111111111111111111111111111111111", Path: "/dev/null", Bytes: 0},
		BeadID:                  &beadIDCopy,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisNoInvocation,
		Voices:                  len(voiceIDs),
		VoiceEngagementIDs:      voiceIDs,
		CreatedAt:               time.Now().UTC().Format(time.RFC3339),
	}
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatalf("create parent row: %v", err)
	}
	return id
}

func writeAskPlanSweepParent(t *testing.T, registryRoot string) string {
	t.Helper()
	parentID, err := idgen.NewEngagementID()
	if err != nil {
		t.Fatalf("mint ask parent id: %v", err)
	}
	childID, err := idgen.NewEngagementID()
	if err != nil {
		t.Fatalf("mint ask child id: %v", err)
	}
	createdAt := time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
	grant := admissionrecord.PlanGrant{
		RequestSHA256: strings.Repeat("a", 64),
		GrantVersion:  2,
		PlanID:        parentID,
		Kind:          admissionrecord.KindAskPlan,
		AdmittedAt:    createdAt,
		Mode:          "enforced",
		Limit:         24,
		WindowSeconds: 3600,
		CountAfter:    1,
		CountUnit:     admissionrecord.CountUnit,
		PoolScope:     admissionrecord.PoolScope,
		ChargedUnits:  1,
		Slots:         []admissionrecord.Slot{{ID: childID, Role: "ask_0"}},
	}
	row := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            parentID,
		Name:                    "ask-plan-" + parentID[len(parentID)-6:],
		Verb:                    "ask",
		Seat:                    "orchestrator",
		DriverTier:              "process",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Brief:                   registry.BriefRef{SHA256: strings.Repeat("1", 64), Path: "/dev/null"},
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisNoInvocation,
		CreatedAt:               createdAt,
		ParentKind:              "ask",
		VoiceEngagementIDs:      []string{childID},
		Voices:                  1,
		AskPlanGrant:            &grant,
		AskPlanRole:             "parent",
	}
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatalf("create ask parent row: %v", err)
	}
	return parentID
}

func writeExpiredLease(t *testing.T, dir, engagementID string, pid int) {
	t.Helper()
	l := supervisor.Lease{
		LeaseSchemaVersion: supervisor.LeaseSchemaVersion,
		EngagementID:       engagementID,
		Pid:                pid,
		Host:               "test-host",
		ClockSource:        "wall",
		RenewedAt:          time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339),
		LeaseExpiresAt:     time.Now().Add(-1 * time.Hour).UTC().Format(time.RFC3339),
		LeaseTTLSeconds:    60,
		RenewalCount:       1,
	}
	data, err := json.Marshal(l)
	if err != nil {
		t.Fatalf("marshal lease: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, engagementID+".lease.json"), data, 0o644); err != nil {
		t.Fatalf("write lease: %v", err)
	}
}

func deadProbe(int) bool { return false }

func TestSweepParentedHires_IgnoresRegistrySidecars(t *testing.T) {
	registryRoot := filepath.Join(t.TempDir(), "registry")
	parentID := writeParentSweepParent(t, registryRoot, nil, "bead-1")
	for _, name := range []string{parentID + ".lease.json", parentID + ".json.tmp"} {
		if err := os.WriteFile(filepath.Join(registryRoot, name), []byte("{}"), 0o644); err != nil {
			t.Fatalf("write sidecar %s: %v", name, err)
		}
	}
	var loadedIDs []string
	loadRow := func(root, id string) (*registry.Row, error) {
		loadedIDs = append(loadedIDs, id)
		return registry.Load(root, id)
	}

	result, err := SweepParentedHires(ParentSweepOptions{
		RegistryRoot: registryRoot,
		Probe:        deadProbe,
		Host:         "test-host",
		Stderr:       devNullFile(t),
		loadRow:      loadRow,
	})
	if err != nil {
		t.Fatalf("SweepParentedHires: %v", err)
	}
	if result.Visited != 1 || len(result.Entries) != 1 || result.Entries[0].ParentEngagementID != parentID {
		t.Fatalf("sidecars surfaced as rows: %+v", result)
	}
	if len(loadedIDs) != 1 || loadedIDs[0] != parentID {
		t.Fatalf("loaded registry filenames as rows: %v", loadedIDs)
	}
}

type removeOnReleaseRunner struct {
	bead.NoopRunner
	path    string
	removed bool
}

func (r *removeOnReleaseRunner) Release(context.Context, string, string, string) error {
	err := os.Remove(r.path)
	r.removed = err == nil
	return err
}

func TestSweepParentedHires_IgnoresDisappearedCachedLeaseSidecar(t *testing.T) {
	registryRoot := filepath.Join(t.TempDir(), "registry")
	parentID := writeParentSweepParent(t, registryRoot, nil, "bead-f06")
	voiceID := writeParentSweepVoice(t, registryRoot, parentID, registry.StateError)
	if _, err := registry.Update(registryRoot, parentID, func(row *registry.Row) error {
		row.VoiceEngagementIDs = []string{voiceID}
		row.Voices = 1
		return nil
	}); err != nil {
		t.Fatalf("set parent voice: %v", err)
	}

	leasePath := filepath.Join(registryRoot, "eng_zzz.lease.json")
	if err := os.WriteFile(leasePath, []byte("{}\n"), 0o644); err != nil {
		t.Fatalf("write lease sidecar: %v", err)
	}
	runner := &removeOnReleaseRunner{path: leasePath}
	result, err := SweepParentedHires(ParentSweepOptions{
		RegistryRoot: registryRoot,
		Stderr:       devNullFile(t),
		Bead:         runner,
		BeadActor:    "f06-regression",
	})
	if !runner.removed {
		t.Fatal("fixture did not remove the cached lease sidecar while sweeping the earlier parent")
	}
	if err != nil {
		t.Fatalf("cached lease sidecar was treated as a registry row after removal: %v", err)
	}
	if result.Visited != 1 || len(result.Entries) != 1 || result.Entries[0].ParentEngagementID != parentID {
		t.Fatalf("unexpected sweep result: %+v", result)
	}
}

func TestSweepParentedHires_RowVanishedAfterReadDirDoesNotAbort(t *testing.T) {
	registryRoot := filepath.Join(t.TempDir(), "registry")
	vanishedID := writeParentSweepParent(t, registryRoot, nil, "bead-1")
	healthyID := writeParentSweepParent(t, registryRoot, nil, "bead-2")
	deleted := false
	loadRow := func(root, id string) (*registry.Row, error) {
		if id == vanishedID && !deleted {
			deleted = true
			if err := os.Remove(filepath.Join(root, id+".json")); err != nil {
				t.Fatalf("remove row before load: %v", err)
			}
		}
		return registry.Load(root, id)
	}

	result, err := SweepParentedHires(ParentSweepOptions{
		RegistryRoot: registryRoot,
		Probe:        deadProbe,
		Host:         "test-host",
		Stderr:       devNullFile(t),
		loadRow:      loadRow,
	})
	if err != nil {
		t.Fatalf("vanished row aborted sweep: %v", err)
	}
	if !deleted {
		t.Fatal("test seam did not remove the row")
	}
	if result.Visited != 1 || len(result.Entries) != 1 || result.Entries[0].ParentEngagementID != healthyID {
		t.Fatalf("healthy sibling was not swept after vanished row: %+v", result)
	}
}

func TestSweepAskPlans_RowVanishedAfterReadDirDoesNotAbort(t *testing.T) {
	registryRoot := filepath.Join(t.TempDir(), "registry")
	firstID := writeAskPlanSweepParent(t, registryRoot)
	secondID := writeAskPlanSweepParent(t, registryRoot)
	vanishedID, healthyID := firstID, secondID
	if vanishedID > healthyID {
		vanishedID, healthyID = healthyID, vanishedID
	}
	deleted := false
	loadRow := func(root, id string) (*registry.Row, error) {
		if id == vanishedID && !deleted {
			deleted = true
			if err := os.Remove(filepath.Join(root, id+".json")); err != nil {
				t.Fatalf("remove ask row before load: %v", err)
			}
		}
		return registry.Load(root, id)
	}

	result, err := SweepAskPlans(AskPlanSweepOptions{
		RegistryRoot: registryRoot,
		Probe:        deadProbe,
		Host:         "test-host",
		Stderr:       devNullFile(t),
		loadRow:      loadRow,
	})
	if err != nil {
		t.Fatalf("vanished ask row aborted sweep: %v", err)
	}
	if !deleted {
		t.Fatal("test seam did not remove the ask row")
	}
	if result.Visited != 1 {
		t.Fatalf("healthy ask sibling was not swept after vanished row: %+v", result)
	}
	if len(result.Errors) != 0 {
		t.Fatalf("vanished ask row was reported as an error: %+v", result.Errors)
	}
	if _, err := registry.Load(registryRoot, healthyID); err != nil {
		t.Fatalf("healthy ask sibling disappeared: %v", err)
	}
}

func TestSweepParentedHires_CorruptRowDoesNotAbort(t *testing.T) {
	registryRoot := filepath.Join(t.TempDir(), "registry")
	healthyID := writeParentSweepParent(t, registryRoot, nil, "bead-1")
	const corruptID = "000-corrupt"
	if err := os.WriteFile(filepath.Join(registryRoot, corruptID+".json"), []byte("{not json"), 0o644); err != nil {
		t.Fatalf("write corrupt row: %v", err)
	}
	stderr, err := os.CreateTemp(t.TempDir(), "parent-sweep-stderr")
	if err != nil {
		t.Fatalf("create stderr capture: %v", err)
	}
	t.Cleanup(func() { stderr.Close() })

	result, err := SweepParentedHires(ParentSweepOptions{
		RegistryRoot: registryRoot,
		Probe:        deadProbe,
		Host:         "test-host",
		Stderr:       stderr,
	})
	if err != nil {
		t.Fatalf("corrupt row aborted sweep: %v", err)
	}
	if result.Visited != 1 {
		t.Fatalf("healthy sibling was not visited: %+v", result)
	}
	var corruptEntry, healthyEntry bool
	for _, entry := range result.Entries {
		switch entry.ParentEngagementID {
		case corruptID:
			corruptEntry = entry.Outcome == ParentSweepLoadError && entry.Detail != ""
		case healthyID:
			healthyEntry = true
		}
	}
	if !corruptEntry || !healthyEntry {
		t.Fatalf("corrupt and healthy row outcomes not both reported: %+v", result.Entries)
	}
	stderrBytes, err := os.ReadFile(stderr.Name())
	if err != nil {
		t.Fatalf("read stderr capture: %v", err)
	}
	if stderrText := string(stderrBytes); !strings.Contains(stderrText, corruptID) || !strings.Contains(stderrText, "could not read") {
		t.Fatalf("stderr did not report corrupt row: %q", stderrText)
	}
}

func TestSweepParentedHires_PartialAbandonment_Preserves(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")

	parentID := writeParentSweepParent(t, registryRoot, nil, "bead-1")
	voiceA := writeParentSweepVoice(t, registryRoot, parentID, registry.StateIdle)
	voiceB := writeParentSweepVoice(t, registryRoot, parentID, registry.StateInvoking)
	if _, err := registry.Update(registryRoot, parentID, func(p *registry.Row) error {
		p.VoiceEngagementIDs = []string{voiceA, voiceB}
		return nil
	}); err != nil {
		t.Fatalf("set voice ids: %v", err)
	}
	writeExpiredLease(t, registryRoot, voiceB, 999999)

	result, err := SweepParentedHires(ParentSweepOptions{
		RegistryRoot: registryRoot,
		Probe:        deadProbe,
		Host:         "test-host",
		Stderr:       devNullFile(t),
	})
	if err != nil {
		t.Fatalf("SweepParentedHires: %v", err)
	}
	if result.Visited != 1 {
		t.Fatalf("expected 1 parent visited, got %d", result.Visited)
	}
	entry := result.Entries[0]
	if entry.Outcome != ParentSweepPreservedElectable {
		t.Fatalf("expected PRESERVED outcome, got %q (%s)", entry.Outcome, entry.Detail)
	}
	if len(entry.TerminalizedVoices) != 1 || entry.TerminalizedVoices[0] != voiceB {
		t.Fatalf("expected voice %s terminalized, got %v", voiceB, entry.TerminalizedVoices)
	}

	bReload, err := registry.Load(registryRoot, voiceB)
	if err != nil {
		t.Fatalf("load voice B: %v", err)
	}
	if bReload.State != registry.StateError {
		t.Fatalf("expected voice B terminalized to error, got %q", bReload.State)
	}

	parentReload, err := registry.Load(registryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parentReload.State != registry.StateInvoking {
		t.Fatalf("expected parent left at invoking (PRESERVED, not terminalized), got %q", parentReload.State)
	}
}

func TestSweepParentedHires_AllAbandoned_Errors(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")

	parentID := writeParentSweepParent(t, registryRoot, nil, "bead-1")
	voiceA := writeParentSweepVoice(t, registryRoot, parentID, registry.StateInvoking)
	voiceB := writeParentSweepVoice(t, registryRoot, parentID, registry.StateInvoking)
	if _, err := registry.Update(registryRoot, parentID, func(p *registry.Row) error {
		p.VoiceEngagementIDs = []string{voiceA, voiceB}
		return nil
	}); err != nil {
		t.Fatalf("set voice ids: %v", err)
	}
	writeExpiredLease(t, registryRoot, voiceA, 999998)
	writeExpiredLease(t, registryRoot, voiceB, 999999)

	result, err := SweepParentedHires(ParentSweepOptions{
		RegistryRoot: registryRoot,
		Probe:        deadProbe,
		Host:         "test-host",
		Stderr:       devNullFile(t),
	})
	if err != nil {
		t.Fatalf("SweepParentedHires: %v", err)
	}
	entry := result.Entries[0]
	if entry.Outcome != ParentSweepAllAbandonedErrored {
		t.Fatalf("expected all-abandoned-errored outcome, got %q (%s)", entry.Outcome, entry.Detail)
	}
	parentReload, err := registry.Load(registryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parentReload.State != registry.StateError {
		t.Fatalf("expected parent state error, got %q", parentReload.State)
	}
}

func TestSweepParentedHires_StillRunning_Skipped(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")

	parentID := writeParentSweepParent(t, registryRoot, nil, "bead-1")
	voiceA := writeParentSweepVoice(t, registryRoot, parentID, registry.StateIdle)
	voiceB := writeParentSweepVoice(t, registryRoot, parentID, registry.StateInvoking)
	if _, err := registry.Update(registryRoot, parentID, func(p *registry.Row) error {
		p.VoiceEngagementIDs = []string{voiceA, voiceB}
		return nil
	}); err != nil {
		t.Fatalf("set voice ids: %v", err)
	}

	result, err := SweepParentedHires(ParentSweepOptions{
		RegistryRoot: registryRoot,
		Probe:        deadProbe,
		Host:         "test-host",
		Stderr:       devNullFile(t),
	})
	if err != nil {
		t.Fatalf("SweepParentedHires: %v", err)
	}
	entry := result.Entries[0]
	if entry.Outcome != ParentSweepStillRunning {
		t.Fatalf("expected still_running outcome, got %q (%s)", entry.Outcome, entry.Detail)
	}
	parentReload, err := registry.Load(registryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parentReload.State != registry.StateInvoking {
		t.Fatalf("expected parent left at invoking, got %q", parentReload.State)
	}
}

func devNullFile(t *testing.T) *os.File {
	t.Helper()
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open devnull: %v", err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

type releaseRecordingRunner struct {
	bead.NoopRunner
	released []string
}

func (r *releaseRecordingRunner) Release(_ context.Context, id, _ string, comment string) error {
	r.released = append(r.released, id+": "+comment)
	return nil
}

func TestSweepParentedHires_AllAbandoned_ReleasesBead(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	parentID := writeParentSweepParent(t, registryRoot, nil, "bead-7")
	voiceA := writeParentSweepVoice(t, registryRoot, parentID, registry.StateInvoking)
	if _, err := registry.Update(registryRoot, parentID, func(p *registry.Row) error {
		p.VoiceEngagementIDs = []string{voiceA}
		return nil
	}); err != nil {
		t.Fatalf("set voice ids: %v", err)
	}
	writeExpiredLease(t, registryRoot, voiceA, 999997)
	runner := &releaseRecordingRunner{}
	if _, err := SweepParentedHires(ParentSweepOptions{
		RegistryRoot: registryRoot,
		Probe:        deadProbe,
		Host:         "test-host",
		Stderr:       devNullFile(t),
		Bead:         runner,
	}); err != nil {
		t.Fatalf("SweepParentedHires: %v", err)
	}
	if len(runner.released) != 1 || !strings.HasPrefix(runner.released[0], "bead-7: ") {
		t.Fatalf("expected exactly one release of bead-7, got %v", runner.released)
	}
}

func TestSweepParentedHires_AllAbandoned_LocalOnlyRowNeverFalselyClaimsRelease(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	parentID := writeParentSweepParent(t, registryRoot, nil, "bead-local-1")
	if _, err := registry.Update(registryRoot, parentID, func(p *registry.Row) error {
		p.Ledger = registry.LedgerSkippedDevBuild
		return nil
	}); err != nil {
		t.Fatalf("mark parent local-only: %v", err)
	}
	voiceA := writeParentSweepVoice(t, registryRoot, parentID, registry.StateInvoking)
	if _, err := registry.Update(registryRoot, parentID, func(p *registry.Row) error {
		p.VoiceEngagementIDs = []string{voiceA}
		return nil
	}); err != nil {
		t.Fatalf("set voice ids: %v", err)
	}
	writeExpiredLease(t, registryRoot, voiceA, 999996)

	stderr, err := os.CreateTemp(t.TempDir(), "parent-sweep-stderr")
	if err != nil {
		t.Fatalf("create stderr capture: %v", err)
	}
	t.Cleanup(func() { stderr.Close() })
	runner := &releaseRecordingRunner{}
	if _, err := SweepParentedHires(ParentSweepOptions{
		RegistryRoot: registryRoot,
		Probe:        deadProbe,
		Host:         "test-host",
		Stderr:       stderr,
		Bead:         runner,
	}); err != nil {
		t.Fatalf("SweepParentedHires: %v", err)
	}
	if len(runner.released) != 0 {
		t.Fatalf("local-only row must never reach the shared bead runner, got %v", runner.released)
	}
	stderrBytes, err := os.ReadFile(stderr.Name())
	if err != nil {
		t.Fatalf("read stderr capture: %v", err)
	}
	if stderrText := string(stderrBytes); strings.Contains(stderrText, "released") {
		t.Fatalf("stderr falsely claimed a release that never happened: %q", stderrText)
	}
}

func TestSweepParentedHires_LocalOnlyPreservesTrackedHire(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	parentID := writeParentSweepParent(t, registryRoot, nil, "bead-tracked-1")
	voiceA := writeParentSweepVoice(t, registryRoot, parentID, registry.StateInvoking)
	if _, err := registry.Update(registryRoot, parentID, func(p *registry.Row) error {
		p.VoiceEngagementIDs = []string{voiceA}
		return nil
	}); err != nil {
		t.Fatalf("set voice ids: %v", err)
	}
	writeExpiredLease(t, registryRoot, voiceA, 999995)

	runner := &releaseRecordingRunner{}
	result, err := SweepParentedHires(ParentSweepOptions{
		RegistryRoot: registryRoot,
		Probe:        deadProbe,
		Host:         "test-host",
		Stderr:       devNullFile(t),
		Bead:         runner,
		LocalOnly:    true,
	})
	if err != nil {
		t.Fatalf("SweepParentedHires: %v", err)
	}
	if len(result.Entries) != 1 || result.Entries[0].Outcome != ParentSweepSkipped {
		t.Fatalf("expected a tracked hire to be preserved under --local-only, got %+v", result.Entries)
	}
	if len(runner.released) != 0 {
		t.Fatalf("local-only sweep must never release a bead it cannot see, got %v", runner.released)
	}
	parentReload, err := registry.Load(registryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parentReload.State != registry.StateInvoking {
		t.Fatalf("tracked hire must be left untouched under --local-only, got state %q", parentReload.State)
	}
}

func TestSweepParentedHires_NoRegistryYetIsNothingToDo(t *testing.T) {
	result, err := SweepParentedHires(ParentSweepOptions{RegistryRoot: filepath.Join(t.TempDir(), "never-created"), Host: "test-host", Stderr: devNullFile(t)})
	if err != nil || result == nil || result.Visited != 0 {
		t.Fatalf("sweep of a project with no engagements = %+v, %v", result, err)
	}
}
