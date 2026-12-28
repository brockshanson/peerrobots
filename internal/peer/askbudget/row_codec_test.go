package askbudget

import (
	"context"
	"encoding/json"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func storedPlanFixture(t *testing.T, root string) PlanGrant {
	t.Helper()
	var g PlanGrant
	for _, name := range []string{"valid-parent-two.json", "valid-voice-two-0.json"} {
		b, e := os.ReadFile(filepath.Join("..", "registry", "testdata", "mcp_storage", name))
		if e != nil {
			t.Fatal(e)
		}
		row, e := registry.DecodeStoredRow(b)
		if e != nil {
			t.Fatal(e)
		}
		a, _ := registry.MCPAdmissionOf(row)
		g = a.Grant
		if e = os.WriteFile(filepath.Join(root, row.EngagementID+".json"), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	tickets := []Ticket{}
	for i, slot := range g.Slots {
		tickets = append(tickets, Ticket{ID: slot.ID, Kind: KindHire, Units: 1, AdmittedAt: g.AdmittedAt, Mode: g.Mode, Limit: g.Limit, WindowSeconds: g.WindowSeconds, CountBefore: g.CountBefore + i, CountAfter: g.CountBefore + i + 1, PlanID: g.PlanID, Role: slot.Role})
	}
	b, _ := json.Marshal(state{Version: 2, HighWater: g.AdmittedAt, Plans: []PlanGrant{g}, Tickets: tickets})
	if e := os.WriteFile(filepath.Join(root, stateName), b, 0600); e != nil {
		t.Fatal(e)
	}
	return g
}
func TestCanonicalStoredPlanDiskUnionAndRetention(t *testing.T) {
	root := t.TempDir()
	g := storedPlanFixture(t, root)
	now, _ := time.Parse(time.RFC3339, g.AdmittedAt)
	r, e := os.OpenRoot(root)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	rows, bindings, e := loadRows(context.Background(), r, &scanBudget{bounds: defaultLimits})
	if e != nil || len(rows) != 2 || len(bindings) != 2 {
		t.Fatal(rows, bindings, e)
	}
	if !reflect.DeepEqual(bindings[g.PlanID].Grant, g) || bindings[g.PlanID].Role != "parent" || bindings[g.Slots[0].ID].Role != "voice_0" {
		t.Fatal("lost original complete grant/role", bindings)
	}
	s := Service{Clock: func() time.Time { return now.Add(time.Second) }}
	d, e := s.Admit(context.Background(), root, req("eng_after_plan"), policy(4))
	if e != nil || d.CountBefore != 3 || d.CountAfter != 4 || d.ChargedUnits != 1 {
		t.Fatal(d, e)
	}
	d, e = s.Admit(context.Background(), root, req("eng_denied"), policy(4))
	requireCode(t, e, "budget_exceeded")
	if d.ChargedUnits != 0 || d.CountBefore != 4 {
		t.Fatal(d)
	}
	b, _ := json.Marshal(state{Version: 2, HighWater: stamp(now.Add(MaxWindowSeconds * time.Second)), Plans: []PlanGrant{}, Tickets: []Ticket{}})
	if e = os.WriteFile(filepath.Join(root, stateName), b, 0600); e != nil {
		t.Fatal(e)
	}
	s.Clock = func() time.Time { return now.Add(MaxWindowSeconds * time.Second) }
	d, e = s.Admit(context.Background(), root, req("eng_after_retention"), policy(4))
	if e != nil || d.CountBefore != 0 {
		t.Fatal(d, e)
	}
	_, e = s.Admit(context.Background(), root, req(g.Slots[1].ID), policy(4))
	requireCode(t, e, "budget_already_admitted")
}
func TestCanonicalStoredPlanDiskRefusalNoRewrite(t *testing.T) {
	for _, bad := range []string{"missing_plan", "conflicting_grant", "filename", "corrupt"} {
		t.Run(bad, func(t *testing.T) {
			root := t.TempDir()
			g := storedPlanFixture(t, root)
			now, _ := time.Parse(time.RFC3339, g.AdmittedAt)
			path := filepath.Join(root, g.PlanID+".json")
			switch bad {
			case "missing_plan":
				b, _ := json.Marshal(state{Version: 2, HighWater: g.AdmittedAt, Plans: []PlanGrant{}, Tickets: []Ticket{}})
				os.WriteFile(filepath.Join(root, stateName), b, 0600)
			case "conflicting_grant":
				b, _ := os.ReadFile(path)
				var v map[string]interface{}
				json.Unmarshal(b, &v)
				gr := v["admission"].(map[string]interface{})["grant"].(map[string]interface{})
				gr["limit"] = 25
				b, _ = json.Marshal(v)
				os.WriteFile(path, b, 0600)
			case "filename":
				os.Rename(path, filepath.Join(root, "eng_wrong.json"))
			case "corrupt":
				os.WriteFile(path, []byte(`{"engagement_schema_version":{}}`), 0600)
			}
			before := stateBytes(t, root)
			_, e := (Service{Clock: func() time.Time { return now.Add(time.Second) }}).Admit(context.Background(), root, req("eng_refused"), policy(24))
			requireCode(t, e, "budget_evidence_invalid")
			if string(before) != string(stateBytes(t, root)) {
				t.Fatal("refusal rewrote state")
			}
		})
	}
}
