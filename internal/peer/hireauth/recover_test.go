package hireauth

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestRecoverRefusesRecordsThatDisagree(t *testing.T) {
	cfg, execution, _ := runtimeFixture(t)
	const at, beadID = "2026-12-29T00:00:00Z", "fixture-1"
	otherLimit := func(a *registry.MCPAdmission) { a.Grant.Limit++ }
	otherBase := func(a *registry.MCPAdmission) { a.Execution.BaseRef = "main" }
	for name, tc := range map[string]struct {
		role   string
		change func(*registry.MCPAdmission)
	}{
		"matching records":           {},
		"parent admission":           {"parent", otherLimit},
		"parent repository settings": {"parent", otherBase},
		"voice admission":            {"voice_1", otherLimit},
		"voice repository settings":  {"voice_1", otherBase},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := cfg
			cfg.RegistryRoot = t.TempDir()
			ids := make([]string, 4)
			for i := range ids {
				var err error
				if ids[i], err = idgen.NewEngagementID(); err != nil {
					t.Fatal(err)
				}
			}
			plan, voices := ids[0], ids[1:3]
			save := func(role string, row registry.Row, admission registry.MCPAdmission) *registry.Row {
				t.Helper()
				held := beadID
				row.EngagementSchemaVersion, row.Name, row.Verb = registry.SchemaVersion, "fixture", "hire"
				row.Seat, row.DriverTier, row.Tenure, row.Integration = "codex", "process", "bounded", "none"
				row.State, row.CreatedAt, row.BeadID = registry.StateInvoking, at, &held
				row.Fence = fence.DegenerateProfile()
				row.Brief = registry.BriefRef{SHA256: strings.Repeat("a", 64), Path: "brief", Bytes: 1}
				admission.Origin, admission.Execution = "mcp_hire", execution
				admission.Grant = admissionrecord.PlanGrant{
					GrantVersion: 1, PlanID: plan, Kind: admissionrecord.KindHire, AdmittedAt: at,
					Mode: "enforced", Limit: 24, WindowSeconds: 3600, CountAfter: 3, ChargedUnits: 3,
					CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope,
					Slots: []admissionrecord.Slot{{ID: voices[0], Role: "voice_0"}, {ID: voices[1], Role: "voice_1"}, {ID: ids[3], Role: "judge"}},
				}
				if role == tc.role {
					tc.change(&admission)
				}
				stored, err := registry.WithMCPAdmission(&row, admission)
				if err != nil {
					t.Fatal(err)
				}
				if err := registry.Create(cfg.RegistryRoot, stored); err != nil {
					t.Fatal(err)
				}
				return stored
			}
			save("parent", registry.Row{EngagementID: plan, Voices: 2, VoiceEngagementIDs: voices, FenceBasis: fence.BasisNoInvocation}, registry.MCPAdmission{RowRole: "parent"})
			var first *registry.Row
			for i, role := range []string{"voice_0", "voice_1"} {
				workdir := filepath.Join(cfg.WorktreeRoot, voices[i])
				row := save(role, registry.Row{EngagementID: voices[i], ParentEngagementID: &plan, Workdir: &workdir, FenceBasis: fence.BasisApplied}, registry.MCPAdmission{RowRole: "voice", VoiceIndex: &i})
				if i == 0 {
					first = row
				}
			}
			binding, err := Recover(context.Background(), cfg, first)
			if tc.role == "" {
				if err != nil || binding == nil {
					t.Fatalf("matching records were refused: %v", err)
				}
			} else if !IsRefusal(err) {
				t.Fatalf("a different %s was accepted: %v", name, err)
			}
		})
	}
}
