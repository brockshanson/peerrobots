package registry

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestAskPlanCodecExactKeysAndLegacyCompatibility(t *testing.T) {
	g := admissionrecord.PlanGrant{GrantVersion: 2, Kind: admissionrecord.KindAskPlan, PlanID: "eng_parent", RequestSHA256: strings.Repeat("a", 64), AdmittedAt: "2026-10-17T00:00:00Z", Mode: "enforced", Limit: 24, WindowSeconds: 3600, CountBefore: 0, CountAfter: 2, CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope, ChargedUnits: 2, Slots: []admissionrecord.Slot{{ID: "eng_one", Role: "ask_0"}, {ID: "eng_two", Role: "ask_1"}}}
	row := Row{EngagementID: g.PlanID, Verb: "ask", CreatedAt: g.AdmittedAt, ParentKind: "ask", AskPlanGrant: &g, AskPlanRole: "parent", FenceBasis: fence.BasisNoInvocation, VoiceEngagementIDs: []string{"eng_one", "eng_two"}}
	raw, e := EncodeStoredRow(&row)
	if e != nil {
		t.Fatal(e)
	}
	if got, e := DecodeStoredRow(raw); e != nil || got == nil {
		t.Fatal("positive canonical control", e)
	}
	for _, key := range []string{"ask_plan_grant", "ask_plan_role", "parent_kind", "engagement_id", "created_at", "voice_engagement_ids"} {
		t.Run(key, func(t *testing.T) {
			var m map[string]json.RawMessage
			json.Unmarshal(raw, &m)
			m[strings.ToUpper(key)] = m[key]
			delete(m, key)
			b, _ := json.Marshal(m)
			if got, e := DecodeStoredRow(b); e == nil || got != nil {
				t.Fatal("case variant accepted", key)
			}
		})
	}
	for _, where := range []string{"row", "grant", "slot", "brief", "fence_request"} {
		t.Run(where, func(t *testing.T) {
			var m map[string]interface{}
			json.Unmarshal(raw, &m)
			switch where {
			case "row":
				m["unexpected"] = true
			case "grant":
				m["ask_plan_grant"].(map[string]interface{})["unexpected"] = true
			case "slot":
				m["ask_plan_grant"].(map[string]interface{})["slots"].([]interface{})[0].(map[string]interface{})["unexpected"] = true
			case "brief":
				m["brief"].(map[string]interface{})["unexpected"] = true
			case "fence_request":
				m["fence_request"] = map[string]interface{}{"unexpected": true}
			}
			b, _ := json.Marshal(m)
			if got, e := DecodeStoredRow(b); e == nil || got != nil {
				t.Fatal("unknown bound key accepted", where)
			}
		})
	}
	legacy := []byte(`{"engagement_id":"eng_legacy","verb":"ask","future_legacy_field":true}`)
	if got, e := DecodeStoredRow(legacy); e != nil || got == nil || got.EngagementID != "eng_legacy" {
		t.Fatal("legacy compatibility", e)
	}
}
