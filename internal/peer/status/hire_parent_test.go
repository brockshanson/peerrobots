// hire_parent_test.go covers `peer status <parent-id>` extended with a
// `hire_parent` object for a detached hire's parent row, gated on
// fence_basis == no_invocation: Query/FormatJSON's awareness of
// Voices/VoiceEngagementIDs/GateClaimedBy/WinnerEngagementID, so an
// operator looking at a stuck parent can see that voices exist instead of
// a bare `invoking` row.
package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

const testLeaseHost = "test-host"

func startLiveLease(t *testing.T, dir, engagementID string) {
	t.Helper()
	handle, _, err := supervisor.Start(supervisor.Options{
		EngagementID:  engagementID,
		DriverTier:    "cli",
		LeaseDir:      dir,
		TTL:           time.Hour,
		RenewInterval: time.Hour,
		Host:          testLeaseHost,
	})
	if err != nil {
		t.Fatalf("supervisor.Start(%s): %v", engagementID, err)
	}
	t.Cleanup(handle.Stop)
}

func hireParentFixtureRoot(t *testing.T) (root string, baseTime, now time.Time) {
	t.Helper()
	root = t.TempDir()
	baseTime = time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	now = baseTime.Add(90 * time.Minute)
	created := baseTime.Format(time.RFC3339)

	parent := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_p",
		Name:                    "hire-codex-eng_p",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisNoInvocation,
		Voices:                  3,
		VoiceEngagementIDs:      []string{"eng_v1", "eng_v2", "eng_v3"},
		CreatedAt:               created,
	}
	writeRow(t, root, parent)

	v1 := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_v1",
		Name:                    "hire-codex-eng_v1",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateIdle,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisApplied,
		ParentEngagementID:      strPtr("eng_p"),
		CreatedAt:               created,
	}
	writeRow(t, root, v1)

	v2 := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_v2",
		Name:                    "hire-codex-eng_v2",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateMinting,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisApplied,
		ParentEngagementID:      strPtr("eng_p"),
		CreatedAt:               created,
	}
	writeRow(t, root, v2)

	v3 := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_v3",
		Name:                    "hire-codex-eng_v3",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisApplied,
		ParentEngagementID:      strPtr("eng_p"),
		CreatedAt:               created,
	}
	writeRow(t, root, v3)

	startLiveLease(t, root, "eng_v3")

	return root, baseTime, now
}

func strPtr(s string) *string { return &s }

func TestQuery_HireParentGap_ClosedByLaneA(t *testing.T) {
	root, _, now := hireParentFixtureRoot(t)
	report, err := Query(Options{
		RegistryRoot: root,
		LeaseDir:     root,
		Host:         testLeaseHost,
		LogDir:       root + "/no-events-here",
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	js, err := FormatJSON(report)
	if err != nil {
		t.Fatalf("FormatJSON: %v", err)
	}
	if !strings.Contains(js, "hire_parent") {
		t.Fatalf("GAP NOT CLOSED: JSON output has no hire_parent object at all:\n%s", js)
	}
}

func findSnapshot(t *testing.T, report *Report, id string) *Snapshot {
	t.Helper()
	for i := range report.Snapshots {
		if report.Snapshots[i].EngagementID == id {
			return &report.Snapshots[i]
		}
	}
	t.Fatalf("no snapshot for %s among %d snapshots", id, len(report.Snapshots))
	return nil
}

func TestQuery_HireParentSnapshot_Shape(t *testing.T) {
	root, _, now := hireParentFixtureRoot(t)
	report, err := Query(Options{
		RegistryRoot:    root,
		LeaseDir:        root,
		Host:            testLeaseHost,
		LogDir:          root + "/no-events-here",
		Now:             func() time.Time { return now },
		IncludeTerminal: true,
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}

	parentSnap := findSnapshot(t, report, "eng_p")
	hp := parentSnap.HireParent
	if hp == nil {
		t.Fatalf("eng_p snapshot has no HireParent (fence_basis=no_invocation should populate it)")
	}
	if hp.Voices != 3 {
		t.Errorf("Voices = %d, want 3", hp.Voices)
	}
	wantIDs := []string{"eng_v1", "eng_v2", "eng_v3"}
	if len(hp.VoiceEngagementIDs) != len(wantIDs) {
		t.Fatalf("VoiceEngagementIDs = %v, want %v", hp.VoiceEngagementIDs, wantIDs)
	}
	for i, id := range wantIDs {
		if hp.VoiceEngagementIDs[i].EngagementID != id {
			t.Errorf("VoiceEngagementIDs[%d] = %s, want %s", i, hp.VoiceEngagementIDs[i].EngagementID, id)
		}
	}
	if hp.GateClaimedBy != "" {
		t.Errorf("GateClaimedBy = %q, want empty (unclaimed)", hp.GateClaimedBy)
	}
	if hp.WinnerEngagementID != "" {
		t.Errorf("WinnerEngagementID = %q, want empty (not decided)", hp.WinnerEngagementID)
	}
	if !hp.Stuck {
		t.Errorf("Stuck = false, want true (voice eng_v2 minting, no lease, past threshold, parent unclaimed)")
	}
	if !strings.Contains(hp.StuckReason, "eng_v2") {
		t.Errorf("StuckReason = %q, want it to name eng_v2", hp.StuckReason)
	}

	if len(hp.VoiceDetail) != 3 {
		t.Fatalf("VoiceDetail has %d entries, want 3", len(hp.VoiceDetail))
	}

	byID := map[string]HireVoiceDetail{}
	for _, vd := range hp.VoiceDetail {
		byID[vd.EngagementID] = vd
	}

	v1 := byID["eng_v1"]
	if !v1.Terminal {
		t.Errorf("eng_v1.Terminal = false, want true (idle)")
	}
	if v1.Branch != "hire/codex-eng_v1" {
		t.Errorf("eng_v1.Branch = %q, want hire/codex-eng_v1", v1.Branch)
	}
	if v1.LeaseStateKnown {
		t.Errorf("eng_v1.LeaseStateKnown = true, want false (terminal voices carry no lease_state)")
	}
	if v1.PIDKnown {
		t.Errorf("eng_v1.PIDKnown = true, want false (terminal, no live process)")
	}
	if v1.HasOutput {
		t.Errorf("eng_v1.HasOutput = true, want false (no envelope written in this fixture)")
	}
	if v1.FailureReason != "" {
		t.Errorf("eng_v1.FailureReason = %q, want empty (null until Lane B lands)", v1.FailureReason)
	}
	if v1.AgeSeconds != int((90 * time.Minute).Seconds()) {
		t.Errorf("eng_v1.AgeSeconds = %d, want %d", v1.AgeSeconds, int((90 * time.Minute).Seconds()))
	}

	v2 := byID["eng_v2"]
	if v2.Terminal {
		t.Errorf("eng_v2.Terminal = true, want false (minting)")
	}
	if v2.Branch != "hire/codex-eng_v2" {
		t.Errorf("eng_v2.Branch = %q, want hire/codex-eng_v2", v2.Branch)
	}
	if !v2.LeaseStateKnown || v2.LeaseState != "never_started" {
		t.Errorf("eng_v2.LeaseState = (known=%v, %q), want (true, never_started)", v2.LeaseStateKnown, v2.LeaseState)
	}
	if v2.PIDKnown {
		t.Errorf("eng_v2.PIDKnown = true, want false (never spawned)")
	}
	if v2.HasOutput {
		t.Errorf("eng_v2.HasOutput = true, want false")
	}
	if v2.AgeSeconds != int((90 * time.Minute).Seconds()) {
		t.Errorf("eng_v2.AgeSeconds = %d, want %d", v2.AgeSeconds, int((90 * time.Minute).Seconds()))
	}

	v3 := byID["eng_v3"]
	if v3.Terminal {
		t.Errorf("eng_v3.Terminal = true, want false (invoking)")
	}
	if !v3.LeaseStateKnown || v3.LeaseState != "invoking" {
		t.Errorf("eng_v3.LeaseState = (known=%v, %q), want (true, invoking) — live lease, healthy", v3.LeaseStateKnown, v3.LeaseState)
	}
	if !v3.PIDKnown {
		t.Errorf("eng_v3.PIDKnown = false, want true (live lease carries a pid)")
	}
}

func TestQuery_HireParentSnapshot_NotStuckWhenLiveVoiceRemains(t *testing.T) {
	root := t.TempDir()
	baseTime := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	now := baseTime.Add(90 * time.Minute)
	created := baseTime.Format(time.RFC3339)

	parent := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_p2",
		Name:                    "hire-codex-eng_p2",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisNoInvocation,
		Voices:                  2,
		VoiceEngagementIDs:      []string{"eng_w1", "eng_w2"},
		CreatedAt:               created,
	}
	writeRow(t, root, parent)

	w1 := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_w1",
		Name:                    "hire-codex-eng_w1",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateIdle,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisApplied,
		ParentEngagementID:      strPtr("eng_p2"),
		CreatedAt:               created,
	}
	writeRow(t, root, w1)

	w2 := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_w2",
		Name:                    "hire-codex-eng_w2",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisApplied,
		ParentEngagementID:      strPtr("eng_p2"),
		CreatedAt:               created,
	}
	writeRow(t, root, w2)
	startLiveLease(t, root, "eng_w2")

	report, err := Query(Options{
		RegistryRoot: root,
		LeaseDir:     root,
		Host:         testLeaseHost,
		LogDir:       root + "/no-events-here",
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	hp := findSnapshot(t, report, "eng_p2").HireParent
	if hp == nil {
		t.Fatalf("eng_p2 snapshot has no HireParent")
	}
	if hp.Stuck {
		t.Errorf("Stuck = true, want false — eng_w2 is genuinely alive (live pid, unexpired lease)")
	}
}

func TestFormatJSON_HireParentShape(t *testing.T) {
	root, _, now := hireParentFixtureRoot(t)
	report, err := Query(Options{
		RegistryRoot: root,
		LeaseDir:     root,
		Host:         testLeaseHost,
		LogDir:       root + "/no-events-here",
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	js, err := FormatJSON(report)
	if err != nil {
		t.Fatalf("FormatJSON: %v", err)
	}

	var decoded struct {
		Rows []struct {
			EngagementID string `json:"engagement_id"`
			HireParent   *struct {
				Voices             int      `json:"voices"`
				VoiceEngagementIDs []string `json:"voice_engagement_ids"`
				GateClaimedBy      *string  `json:"gate_claimed_by"`
				WinnerEngagementID *string  `json:"winner_engagement_id"`
				Stuck              bool     `json:"stuck"`
				StuckReason        string   `json:"stuck_reason"`
				VoiceDetail        []struct {
					EngagementID  string  `json:"engagement_id"`
					State         string  `json:"state"`
					Terminal      bool    `json:"terminal"`
					Branch        string  `json:"branch"`
					LeaseState    *string `json:"lease_state"`
					PID           *int    `json:"pid"`
					HasOutput     bool    `json:"has_output"`
					FailureReason *string `json:"failure_reason"`
					AgeSeconds    int     `json:"age_seconds"`
				} `json:"voice_detail"`
			} `json:"hire_parent,omitempty"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(js), &decoded); err != nil {
		t.Fatalf("re-decode FormatJSON output: %v\n%s", err, js)
	}

	var hp *struct {
		Voices             int      `json:"voices"`
		VoiceEngagementIDs []string `json:"voice_engagement_ids"`
		GateClaimedBy      *string  `json:"gate_claimed_by"`
		WinnerEngagementID *string  `json:"winner_engagement_id"`
		Stuck              bool     `json:"stuck"`
		StuckReason        string   `json:"stuck_reason"`
		VoiceDetail        []struct {
			EngagementID  string  `json:"engagement_id"`
			State         string  `json:"state"`
			Terminal      bool    `json:"terminal"`
			Branch        string  `json:"branch"`
			LeaseState    *string `json:"lease_state"`
			PID           *int    `json:"pid"`
			HasOutput     bool    `json:"has_output"`
			FailureReason *string `json:"failure_reason"`
			AgeSeconds    int     `json:"age_seconds"`
		} `json:"voice_detail"`
	}
	for _, r := range decoded.Rows {
		if r.EngagementID == "eng_p" {
			hp = r.HireParent
		}
	}
	if hp == nil {
		t.Fatalf("no hire_parent decoded for eng_p in:\n%s", js)
	}
	if hp.GateClaimedBy != nil {
		t.Errorf("gate_claimed_by = %v, want null", *hp.GateClaimedBy)
	}
	if hp.WinnerEngagementID != nil {
		t.Errorf("winner_engagement_id = %v, want null", *hp.WinnerEngagementID)
	}
	if !hp.Stuck {
		t.Errorf("stuck = false, want true")
	}
	if len(hp.VoiceDetail) != 3 {
		t.Fatalf("voice_detail len = %d, want 3", len(hp.VoiceDetail))
	}
	byID := map[string]int{}
	for i, vd := range hp.VoiceDetail {
		byID[vd.EngagementID] = i
	}
	v1 := hp.VoiceDetail[byID["eng_v1"]]
	if v1.LeaseState != nil {
		t.Errorf("eng_v1 lease_state = %v, want null (terminal)", *v1.LeaseState)
	}
	if v1.PID != nil {
		t.Errorf("eng_v1 pid = %v, want null", *v1.PID)
	}
	if v1.FailureReason != nil {
		t.Errorf("eng_v1 failure_reason = %v, want null", *v1.FailureReason)
	}
	v2 := hp.VoiceDetail[byID["eng_v2"]]
	if v2.LeaseState == nil || *v2.LeaseState != "never_started" {
		t.Errorf("eng_v2 lease_state = %v, want \"never_started\"", v2.LeaseState)
	}
	if v2.State != "minting" {
		t.Errorf("eng_v2 state = %q, want minting", v2.State)
	}
}

func TestFormatJSON_HireParentGolden(t *testing.T) {
	root := t.TempDir()
	baseTime := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	now := baseTime.Add(90 * time.Minute)
	created := baseTime.Format(time.RFC3339)

	parent := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_gp",
		Name:                    "hire-codex-eng_gp",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisNoInvocation,
		Voices:                  2,
		VoiceEngagementIDs:      []string{"eng_gv1", "eng_gv2"},
		CreatedAt:               created,
	}
	writeRow(t, root, parent)

	gv1 := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_gv1",
		Name:                    "hire-codex-eng_gv1",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateIdle,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisApplied,
		ParentEngagementID:      strPtr("eng_gp"),
		CreatedAt:               created,
	}
	writeRow(t, root, gv1)

	gv2 := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_gv2",
		Name:                    "hire-codex-eng_gv2",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateMinting,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisApplied,
		ParentEngagementID:      strPtr("eng_gp"),
		CreatedAt:               created,
	}
	writeRow(t, root, gv2)

	hp := buildHireParent(parent, Options{
		RegistryRoot: root,
		LeaseDir:     root,
		EnvelopeRoot: filepath.Join(root, "no-envelopes-here"),
		Probe:        supervisor.DefaultPidProbe,
		Host:         testLeaseHost,
	}, now)
	if hp == nil {
		t.Fatal("buildHireParent returned nil")
	}

	data, err := json.MarshalIndent(jsonHireParentOf(hp), "", "  ")
	if err != nil {
		t.Fatalf("MarshalIndent: %v", err)
	}
	got := string(data) + "\n"

	goldenPath := filepath.Join("testdata", "hire_parent_golden.json")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(goldenPath, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden %s: %v", goldenPath, err)
	}
	if got != string(want) {
		t.Fatalf("hire_parent JSON does not match golden %s.\ngot:\n%s\nwant:\n%s\n(re-run with UPDATE_GOLDEN=1 if this change is deliberate)", goldenPath, got, want)
	}
}

func TestBuildHireParent_StuckOnAbandonedLease(t *testing.T) {
	root := t.TempDir()
	baseTime := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	now := baseTime.Add(90 * time.Minute)
	created := baseTime.Format(time.RFC3339)

	parent := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_ap",
		Name:                    "hire-codex-eng_ap",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisNoInvocation,
		Voices:                  1,
		VoiceEngagementIDs:      []string{"eng_av1"},
		CreatedAt:               created,
	}
	writeRow(t, root, parent)

	av1 := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_av1",
		Name:                    "hire-codex-eng_av1",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisApplied,
		ParentEngagementID:      strPtr("eng_ap"),
		CreatedAt:               created,
	}
	writeRow(t, root, av1)

	lease := supervisor.Lease{
		LeaseSchemaVersion: supervisor.LeaseSchemaVersion,
		EngagementID:       "eng_av1",
		Pid:                999999,
		Host:               testLeaseHost,
		ClockSource:        "wall",
		RenewedAt:          baseTime.Format(time.RFC3339),
		LeaseExpiresAt:     baseTime.Add(10 * time.Minute).Format(time.RFC3339),
		LeaseTTLSeconds:    600,
		RenewalCount:       1,
	}
	leaseData, err := json.Marshal(lease)
	if err != nil {
		t.Fatalf("marshal fake lease: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "eng_av1.lease.json"), leaseData, 0o644); err != nil {
		t.Fatalf("write fake lease: %v", err)
	}

	deadProbe := func(pid int) bool { return false }

	hp := buildHireParent(parent, Options{
		RegistryRoot: root,
		LeaseDir:     root,
		EnvelopeRoot: filepath.Join(root, "no-envelopes-here"),
		Probe:        deadProbe,
		Host:         testLeaseHost,
	}, now)
	if hp == nil {
		t.Fatal("buildHireParent returned nil")
	}
	if len(hp.VoiceDetail) != 1 {
		t.Fatalf("VoiceDetail len = %d, want 1", len(hp.VoiceDetail))
	}
	vd := hp.VoiceDetail[0]
	if !vd.LeaseStateKnown || vd.LeaseState != string(supervisor.StateAbandoned) {
		t.Fatalf("eng_av1 lease_state = (known=%v, %q), want (true, %q)", vd.LeaseStateKnown, vd.LeaseState, supervisor.StateAbandoned)
	}
	if !hp.Stuck {
		t.Errorf("Stuck = false, want true — abandoned lease past threshold, parent unclaimed")
	}
	if hp.StuckVoiceID != "eng_av1" {
		t.Errorf("StuckVoiceID = %q, want eng_av1", hp.StuckVoiceID)
	}
}

func TestFormatDetail_HireParentVoiceLines(t *testing.T) {
	root, _, now := hireParentFixtureRoot(t)
	report, err := Query(Options{
		RegistryRoot: root,
		LeaseDir:     root,
		Host:         testLeaseHost,
		LogDir:       root + "/no-events-here",
		Now:          func() time.Time { return now },
		EngagementID: "eng_p",
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	detail := FormatDetail(report)

	if !strings.Contains(detail, "voice eng_v2: minting, no process ever spawned, 5400s (STUCK)") {
		t.Errorf("FormatDetail missing the stranded voice's line, got:\n%s", detail)
	}
	if !strings.Contains(detail, "voice eng_v1: idle, terminal, 5400s") {
		t.Errorf("FormatDetail missing the terminal voice's line, got:\n%s", detail)
	}
	if strings.Contains(detail, "voice eng_v1: idle, terminal, 5400s (STUCK)") {
		t.Errorf("FormatDetail marked the healthy terminal voice STUCK, got:\n%s", detail)
	}
	if !strings.Contains(detail, "why a voice failed: peer events <voice-id>") {
		t.Errorf("FormatDetail missing the failure_reason interim-answer note, got:\n%s", detail)
	}
}

func buildChildOnlyFixture(t *testing.T, voiceState registry.State) (root string, now time.Time) {
	t.Helper()
	root = t.TempDir()
	created := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC).Format(time.RFC3339)
	now = time.Date(2026, 9, 20, 13, 30, 0, 0, time.UTC)

	parent := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_cp", Name: "hire-codex-eng_cp", Verb: "hire", Seat: "codex", DriverTier: "cli",
		Tenure: "bounded", Integration: "none", State: registry.StateInvoking,
		Fence: fence.DegenerateProfile(), FenceBasis: fence.BasisNoInvocation,
		Voices: 1, VoiceEngagementIDs: []string{"eng_cv1"}, CreatedAt: created,
	}
	writeRow(t, root, parent)

	voice := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_cv1", Name: "hire-codex-eng_cv1", Verb: "hire", Seat: "codex", DriverTier: "cli",
		Tenure: "bounded", Integration: "none", State: voiceState,
		Fence: fence.DegenerateProfile(), FenceBasis: fence.BasisApplied,
		ParentEngagementID: strPtr("eng_cp"), CreatedAt: created,
	}
	writeRow(t, root, voice)
	return root, now
}

func queryChildOnlyFixture(t *testing.T, root string, now time.Time) *Report {
	t.Helper()
	report, err := Query(Options{
		RegistryRoot: root, LeaseDir: root, Host: testLeaseHost, LogDir: root + "/no-events-here",
		EngagementID: "eng_cp", Now: func() time.Time { return now }, IncludeTerminal: true,
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	return report
}

func TestHireParentChildOnlyChangeMovesTheParentsVersion(t *testing.T) {
	rootA, now := buildChildOnlyFixture(t, registry.StateMinting)
	before := queryChildOnlyFixture(t, rootA, now)

	rootB, _ := buildChildOnlyFixture(t, registry.StateIdle)
	after, err := Query(Options{
		RegistryRoot: rootB, LeaseDir: rootB, Host: testLeaseHost, LogDir: rootB + "/no-events-here",
		EngagementID: "eng_cp", Now: func() time.Time { return now }, IncludeTerminal: true, IfVersion: before.StatusVersion,
	})
	if err != nil {
		t.Fatal(err)
	}
	checkChangedWire(t, after, before.StatusVersion)

	if len(before.Snapshots) != 1 || len(after.Snapshots) != 1 {
		t.Fatalf("expected exactly one row per single-parent query, got %d and %d", len(before.Snapshots), len(after.Snapshots))
	}
	parentBefore, parentAfter := before.Snapshots[0], after.Snapshots[0]
	if parentBefore.State != parentAfter.State || parentBefore.LeaseState != parentAfter.LeaseState {
		t.Fatalf("fixture moved the parent's OWN row (state %s->%s, lease_state %s->%s); this test must hold those fixed",
			parentBefore.State, parentAfter.State, parentBefore.LeaseState, parentAfter.LeaseState)
	}
	if parentBefore.HireParent == nil || parentAfter.HireParent == nil {
		t.Fatal("fixture did not populate HireParent on either read")
	}
	if !parentBefore.HireParent.Stuck {
		t.Error("before: want Stuck = true (minting voice, no lease, past threshold)")
	}
	if parentAfter.HireParent.Stuck {
		t.Error("after: want Stuck = false (voice now terminal/idle)")
	}

	if before.StatusVersion == after.StatusVersion {
		t.Fatalf("a voice going minting->idle (stuck true->false) left the parent's status_version at %q; a poller using --if-version on the parent would never learn the voice resolved",
			before.StatusVersion)
	}
}

func TestHireParentAgeOnlyChangeDoesNotMoveTheParentsVersion(t *testing.T) {
	root, _ := buildChildOnlyFixture(t, registry.StateMinting)

	early := queryChildOnlyFixture(t, root, time.Date(2026, 9, 20, 13, 10, 0, 0, time.UTC))
	late := queryChildOnlyFixture(t, root, time.Date(2026, 9, 20, 14, 0, 0, 0, time.UTC))

	earlyHP, lateHP := early.Snapshots[0].HireParent, late.Snapshots[0].HireParent
	earlyVD, lateVD := earlyHP.VoiceDetail[0], lateHP.VoiceDetail[0]
	if earlyVD.AgeSeconds == lateVD.AgeSeconds {
		t.Fatal("fixture did not advance AgeSeconds; this test would prove nothing")
	}
	if !earlyHP.Stuck || !lateHP.Stuck {
		t.Fatalf("fixture did not stay past the stuck threshold (early=%v late=%v); the test must exercise StuckReason, not skip it",
			earlyHP.Stuck, lateHP.Stuck)
	}
	if earlyHP.StuckReason == lateHP.StuckReason {
		t.Fatal("StuckReason did not change with AgeSeconds; this test would prove nothing about excluding it from the digest")
	}
	if earlyVD.LeaseState != lateVD.LeaseState || earlyVD.State != lateVD.State {
		t.Fatalf("fixture crossed a voice classification (lease_state %s->%s, state %s->%s)", earlyVD.LeaseState, lateVD.LeaseState, earlyVD.State, lateVD.State)
	}

	if early.StatusVersion != late.StatusVersion {
		t.Fatalf("AgeSeconds alone (%d -> %d, StuckReason %q -> %q) moved the parent's status_version (%q -> %q) with no classification change",
			earlyVD.AgeSeconds, lateVD.AgeSeconds, earlyHP.StuckReason, lateHP.StuckReason, early.StatusVersion, late.StatusVersion)
	}
}
