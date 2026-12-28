// hire_redispatch_test.go pins that redispatch re-claims the bead and
// stamps lineage both ways, plus three properties: (1) redispatch on a
// decided parent is refused with no registry write, (2) redispatch
// re-claims the bead and stamps RedispatchOf/parent_ids, (3) only
// unresolved voices are respawned — a healthy/idle voice is not. Also
// covers strict-decode of a pre-3.3.0 row and a redispatch-of-a-redispatch
// chain (RedispatchOf points at the immediately-prior parent, never
// flattened to the original).
package engage

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func writeLiveTestLease(t *testing.T, dir, id string) {
	t.Helper()
	host, err := os.Hostname()
	if err != nil {
		t.Fatalf("hostname: %v", err)
	}
	l := supervisor.Lease{
		LeaseSchemaVersion: supervisor.LeaseSchemaVersion,
		EngagementID:       id,
		Pid:                os.Getpid(),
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

func registryRowFilesForTest(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read registry root %s: %v", root, err)
	}
	var names []string
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".json" {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestRedispatchParentHire_RefusedOnDecidedParent(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	opts, err := normalizeHireOptions(opts, false)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events := newTestEvents(t, opts)
	launcher := &fakeLauncher{}

	parentID := mintTestParent(t, opts, "bead-1", 1)
	winnerID := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{winnerID})
	winnerCopy := winnerID
	sourceCopy := "single-success"
	if _, err := registry.Update(opts.RegistryRoot, parentID, func(p *registry.Row) error {
		p.State = registry.StateIdle
		p.WinnerEngagementID = &winnerCopy
		p.GateSource = &sourceCopy
		return nil
	}); err != nil {
		t.Fatalf("decide parent: %v", err)
	}

	before, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent before: %v", err)
	}
	beforeJSON, _ := json.Marshal(before)
	rowsBefore := registryRowFilesForTest(t, opts.RegistryRoot)

	_, err = RedispatchParentHire(context.Background(), opts, launcher, events, parentID)
	if err == nil {
		t.Fatal("expected RedispatchParentHire to refuse a decided parent")
	}
	if !errors.Is(err, ErrRedispatchDecided) {
		t.Fatalf("expected ErrRedispatchDecided in the chain, got %v", err)
	}

	after, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent after: %v", err)
	}
	afterJSON, _ := json.Marshal(after)
	if string(beforeJSON) != string(afterJSON) {
		t.Fatalf("a refused redispatch wrote to the old parent row:\nbefore: %s\nafter:  %s", beforeJSON, afterJSON)
	}
	rowsAfter := registryRowFilesForTest(t, opts.RegistryRoot)
	if len(rowsAfter) != len(rowsBefore) {
		t.Fatalf("a refused redispatch created new registry row(s): before=%v after=%v", rowsBefore, rowsAfter)
	}
	if len(runner.claims) != 0 {
		t.Fatalf("expected zero bead claims on refusal, got %v", runner.claims)
	}
}

func TestRedispatchParentHire_RefusesLegacyParentWithoutBaseCommitBeforeClaim(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	opts, err := normalizeHireOptions(opts, false)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events := newTestEvents(t, opts)
	parentID := mintTestParent(t, opts, "bead-1", 1)
	voiceID := mintTerminalVoice(t, opts, parentID, registry.StateError)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{voiceID})
	if _, err := registry.Update(opts.RegistryRoot, parentID, func(parent *registry.Row) error {
		parent.State = registry.StateError
		parent.BaseCommit = ""
		return nil
	}); err != nil {
		t.Fatalf("make a pre-custody terminal parent: %v", err)
	}
	rowsBefore := registryRowFilesForTest(t, opts.RegistryRoot)

	_, err = RedispatchParentHire(context.Background(), opts, &fakeLauncher{}, events, parentID)
	if err == nil || !strings.Contains(err.Error(), "predates base_commit custody; re-hire") {
		t.Fatalf("RedispatchParentHire error = %v, want legacy-base custody refusal", err)
	}
	rowsAfter := registryRowFilesForTest(t, opts.RegistryRoot)
	if len(rowsAfter) != len(rowsBefore) {
		t.Fatalf("legacy custody refusal created registry rows: before=%v after=%v", rowsBefore, rowsAfter)
	}
	if len(runner.claims) != 0 {
		t.Fatalf("legacy custody refusal claimed the bead: %v", runner.claims)
	}
}

func TestRedispatchParentHire_RefusedOnLiveParent(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	opts, err := normalizeHireOptions(opts, false)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events := newTestEvents(t, opts)
	launcher := &fakeLauncher{}

	parentID := mintTestParent(t, opts, "bead-1", 1)
	liveID := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{liveID})
	// A lease naming THIS test process's own pid AND the real hostname:
	// supervisor.Evaluate's own host-match guard (Lease.Host != currentHost
	// -> StateUnknownLiveness, never StateInvoking) means writeTestLease's
	// hardcoded "test-host" would NOT read as live here — this test needs
	// the genuine host, so it writes its own lease rather than reusing that
	// helper.
	writeLiveTestLease(t, opts.RegistryRoot, liveID)
	// Force the PARENT terminal (StateError) so the first guard
	// (old.State.Terminal()) passes and only the second guard
	// (per-voice isVoiceProcessLive) can refuse — the voice's own row stays
	// `invoking` (mintTerminalVoice's state above), which is what makes it
	// eligible to evaluate as process-live at all.
	if _, err := registry.Update(opts.RegistryRoot, parentID, func(p *registry.Row) error {
		p.State = registry.StateError
		return nil
	}); err != nil {
		t.Fatalf("force parent terminal: %v", err)
	}

	before, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent before: %v", err)
	}
	beforeJSON, _ := json.Marshal(before)
	rowsBefore := registryRowFilesForTest(t, opts.RegistryRoot)

	_, err = RedispatchParentHire(context.Background(), opts, launcher, events, parentID)
	if err == nil {
		t.Fatal("expected RedispatchParentHire to refuse a parent with a still-live voice")
	}
	if !errors.Is(err, ErrRedispatchNotTerminal) {
		t.Fatalf("expected ErrRedispatchNotTerminal in the chain, got %v", err)
	}
	if !strings.Contains(err.Error(), "still looks process-live") {
		t.Fatalf("expected the LIVE-VOICE refusal reason, got a different ErrRedispatchNotTerminal message: %v", err)
	}

	after, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent after: %v", err)
	}
	afterJSON, _ := json.Marshal(after)
	if string(beforeJSON) != string(afterJSON) {
		t.Fatalf("a refused redispatch wrote to the old parent row:\nbefore: %s\nafter:  %s", beforeJSON, afterJSON)
	}
	rowsAfter := registryRowFilesForTest(t, opts.RegistryRoot)
	if len(rowsAfter) != len(rowsBefore) {
		t.Fatalf("a refused redispatch created new registry row(s): before=%v after=%v", rowsBefore, rowsAfter)
	}
	if len(runner.claims) != 0 {
		t.Fatalf("expected zero bead claims on refusal, got %v", runner.claims)
	}
}

func TestRedispatchParentHire_RefusedOnInvokingParentDeadVoice(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	opts, err := normalizeHireOptions(opts, false)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events := newTestEvents(t, opts)
	launcher := &fakeLauncher{}

	parentID := mintTestParent(t, opts, "bead-1", 1)
	deadID := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{deadID})

	_, err = RedispatchParentHire(context.Background(), opts, launcher, events, parentID)
	if err == nil {
		t.Fatal("expected RedispatchParentHire to refuse a still-invoking parent")
	}
	if !errors.Is(err, ErrRedispatchNotTerminal) {
		t.Fatalf("expected ErrRedispatchNotTerminal in the chain, got %v", err)
	}
	if len(runner.claims) != 0 {
		t.Fatalf("expected zero bead claims on refusal, got %v", runner.claims)
	}
}

func TestRedispatchParentHire_ReclaimsBeadAndStampsLineage(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	opts, err := normalizeHireOptions(opts, false)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events := newTestEvents(t, opts)
	launcher := &fakeLauncher{}

	parentID := mintTestParent(t, opts, "bead-1", 3)
	v1 := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	v2 := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	v3 := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{v1, v2, v3})

	if _, err := KillParentHire(context.Background(), opts, events, parentID, false); err != nil {
		t.Fatalf("KillParentHire: %v", err)
	}
	if len(runner.released) != 1 {
		t.Fatalf("expected KILL to release the bead once, got %v", runner.released)
	}
	titlesBefore := len(runner.titles)

	result, err := RedispatchParentHire(context.Background(), opts, launcher, events, parentID)
	if err != nil {
		t.Fatalf("RedispatchParentHire: %v", err)
	}

	if len(runner.claims) != 1 || runner.claims[0] != "bead-1" {
		t.Fatalf("expected exactly one Claim(bead-1), got %v", runner.claims)
	}
	if len(runner.titles) != titlesBefore {
		t.Fatalf("expected no new bead Create (bead re-claimed, not re-created), titles now %v", runner.titles)
	}
	if result.BeadID != "bead-1" {
		t.Fatalf("expected reused bead id bead-1, got %q", result.BeadID)
	}

	newParent, err := registry.Load(opts.RegistryRoot, result.ParentEngagementID)
	if err != nil {
		t.Fatalf("load new parent: %v", err)
	}
	if newParent.RedispatchOf == nil || *newParent.RedispatchOf != parentID {
		t.Fatalf("expected RedispatchOf=%s, got %+v", parentID, newParent.RedispatchOf)
	}
	if len(newParent.VoiceEngagementIDs) != 3 {
		t.Fatalf("expected 3 fresh voices minted, got %d: %v", len(newParent.VoiceEngagementIDs), newParent.VoiceEngagementIDs)
	}
	for _, id := range newParent.VoiceEngagementIDs {
		if id == v1 || id == v2 || id == v3 {
			t.Fatalf("redispatch voice id %s reused an OLD voice's engagement id", id)
		}
	}

	briefBytes, err := os.ReadFile(newParent.Brief.Path)
	if err != nil {
		t.Fatalf("read new parent brief: %v", err)
	}
	if string(briefBytes) != "parent brief" {
		t.Fatalf("expected replayed brief %q, got %q", "parent brief", string(briefBytes))
	}

	parentIDs := lastEventParentIDsForTest(t, opts.LogDir, result.ParentEngagementID, string(pevent.EngagementStarted))
	if len(parentIDs) != 1 || parentIDs[0] != parentID {
		t.Fatalf("expected engagement_started parent_ids=[%s], got %v", parentID, parentIDs)
	}
}

func TestRedispatchParentHire_PreservesStoredDevBuildLedgerWithoutBuildRecord(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	if opts.Build != nil {
		t.Fatal("fixture must exercise a library caller without build facts")
	}
	opts, err := normalizeHireOptions(opts, false)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events := newTestEvents(t, opts)
	launcher := &fakeLauncher{}

	parentID := mintTestParent(t, opts, "noop-bead", 1)
	if _, err := registry.Update(opts.RegistryRoot, parentID, func(row *registry.Row) error {
		row.Ledger = registry.LedgerSkippedDevBuild
		return nil
	}); err != nil {
		t.Fatalf("set stored parent ledger: %v", err)
	}
	voiceID := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{voiceID})
	if _, err := KillParentHire(context.Background(), opts, events, parentID, false); err != nil {
		t.Fatalf("KillParentHire: %v", err)
	}

	result, err := RedispatchParentHire(context.Background(), opts, launcher, events, parentID)
	if err != nil {
		t.Fatalf("RedispatchParentHire: %v", err)
	}
	newParent, err := registry.Load(opts.RegistryRoot, result.ParentEngagementID)
	if err != nil {
		t.Fatalf("load redispatched parent: %v", err)
	}
	if newParent.Ledger != registry.LedgerSkippedDevBuild {
		t.Fatalf("redispatched parent ledger = %q, want %q", newParent.Ledger, registry.LedgerSkippedDevBuild)
	}
	if len(newParent.VoiceEngagementIDs) != 1 {
		t.Fatalf("redispatched voice ids = %v, want exactly one", newParent.VoiceEngagementIDs)
	}
	newVoice, err := registry.Load(opts.RegistryRoot, newParent.VoiceEngagementIDs[0])
	if err != nil {
		t.Fatalf("load redispatched voice: %v", err)
	}
	if newVoice.Ledger != registry.LedgerSkippedDevBuild {
		t.Fatalf("redispatched voice ledger = %q, want %q", newVoice.Ledger, registry.LedgerSkippedDevBuild)
	}
}

func TestRedispatchParentHire_StartedEventUsesStoredLedgerMode(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Build = &BuildRecord{
		Stamped: true,
		Release: true,
		Version: "test",
		Ledger:  string(registry.LedgerSharedBeads),
	}
	opts, err := normalizeHireOptions(opts, false)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events := newTestEvents(t, opts)
	launcher := &fakeLauncher{}

	parentID := mintTestParent(t, opts, "noop-bead", 1)
	if _, err := registry.Update(opts.RegistryRoot, parentID, func(row *registry.Row) error {
		row.Ledger = registry.LedgerSkippedDevBuild
		return nil
	}); err != nil {
		t.Fatalf("set stored parent ledger: %v", err)
	}
	voiceID := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{voiceID})
	if _, err := KillParentHire(context.Background(), opts, events, parentID, false); err != nil {
		t.Fatalf("KillParentHire: %v", err)
	}

	result, err := RedispatchParentHire(context.Background(), opts, launcher, events, parentID)
	if err != nil {
		t.Fatalf("RedispatchParentHire: %v", err)
	}
	started := lastEventDataForTest(t, opts.LogDir, result.ParentEngagementID, string(pevent.EngagementStarted))
	if got, want := started["ledger"], string(registry.LedgerSkippedDevBuild); got != want {
		t.Fatalf("engagement_started.data.ledger = %q, want stored ledger mode %q", got, want)
	}
}

func TestRedispatchParentHire_OnlyRespawnsUnresolvedVoices(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	opts, err := normalizeHireOptions(opts, false)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events := newTestEvents(t, opts)
	launcher := &fakeLauncher{}

	parentID := mintTestParent(t, opts, "bead-1", 2)
	healthyID := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	stuckID := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{healthyID, stuckID})

	if _, err := KillParentHire(context.Background(), opts, events, parentID, false); err != nil {
		t.Fatalf("KillParentHire: %v", err)
	}
	healthyAfterKill, err := registry.Load(opts.RegistryRoot, healthyID)
	if err != nil {
		t.Fatalf("load healthy voice: %v", err)
	}
	if healthyAfterKill.State != registry.StateIdle {
		t.Fatalf("KILL must never touch an already-idle voice, got state=%q", healthyAfterKill.State)
	}

	result, err := RedispatchParentHire(context.Background(), opts, launcher, events, parentID)
	if err != nil {
		t.Fatalf("RedispatchParentHire: %v", err)
	}
	newParent, err := registry.Load(opts.RegistryRoot, result.ParentEngagementID)
	if err != nil {
		t.Fatalf("load new parent: %v", err)
	}
	if len(newParent.VoiceEngagementIDs) != 1 {
		t.Fatalf("expected exactly 1 respawned voice (the unresolved one), got %d: %v", len(newParent.VoiceEngagementIDs), newParent.VoiceEngagementIDs)
	}
}

func TestRedispatchParentHire_ChainsToImmediatelyPriorParent(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	opts, err := normalizeHireOptions(opts, false)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events := newTestEvents(t, opts)
	launcher := &fakeLauncher{}

	originalID := mintTestParent(t, opts, "bead-1", 1)
	v1 := mintTerminalVoice(t, opts, originalID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, originalID, []string{v1})
	if _, err := KillParentHire(context.Background(), opts, events, originalID, false); err != nil {
		t.Fatalf("KillParentHire (original): %v", err)
	}

	first, err := RedispatchParentHire(context.Background(), opts, launcher, events, originalID)
	if err != nil {
		t.Fatalf("RedispatchParentHire (first): %v", err)
	}
	if len(first.Voices) != 1 {
		t.Fatalf("expected 1 voice on first redispatch, got %+v", first.Voices)
	}
	if _, err := KillParentHire(context.Background(), opts, events, first.ParentEngagementID, false); err != nil {
		t.Fatalf("KillParentHire (first redispatch): %v", err)
	}

	second, err := RedispatchParentHire(context.Background(), opts, launcher, events, first.ParentEngagementID)
	if err != nil {
		t.Fatalf("RedispatchParentHire (second): %v", err)
	}
	secondParent, err := registry.Load(opts.RegistryRoot, second.ParentEngagementID)
	if err != nil {
		t.Fatalf("load second parent: %v", err)
	}
	if secondParent.RedispatchOf == nil || *secondParent.RedispatchOf != first.ParentEngagementID {
		t.Fatalf("expected chain to point at immediately-prior parent %s, got %+v", first.ParentEngagementID, secondParent.RedispatchOf)
	}
	if secondParent.RedispatchOf != nil && *secondParent.RedispatchOf == originalID {
		t.Fatalf("chain must not be flattened to the original parent %s", originalID)
	}
}

func TestRegistryRow_StrictDecode_PreRedispatchRowUnaffected(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts, err := normalizeHireOptions(opts, false)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	parentID := mintTestParent(t, opts, "bead-1", 1)
	row, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load pre-redispatch row: %v", err)
	}
	if row.RedispatchOf != nil {
		t.Fatalf("expected RedispatchOf nil on a row never touched by redispatch, got %+v", row.RedispatchOf)
	}
	if row.EngagementSchemaVersion != registry.SchemaVersion {
		t.Fatalf("expected schema version %s, got %s", registry.SchemaVersion, row.EngagementSchemaVersion)
	}
}

func lastEventParentIDsForTest(t *testing.T, logDir, engagementID, wantType string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(logDir, pevent.StreamFile))
	if err != nil {
		t.Fatalf("read event stream: %v", err)
	}
	var last []string
	for _, line := range splitLines(data) {
		if len(line) == 0 {
			continue
		}
		var ev pevent.Event
		if err := json.Unmarshal(line, &ev); err != nil {
			t.Fatalf("decode event line %q: %v", line, err)
		}
		if ev.EngagementID == engagementID && ev.EventType == wantType {
			last = ev.ParentIDs
		}
	}
	return last
}
