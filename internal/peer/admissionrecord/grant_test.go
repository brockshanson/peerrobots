package admissionrecord

import (
	"encoding/json"
	"strings"
	"testing"
)

func grant(n int) PlanGrant {
	slots := []Slot{}
	for i := 0; i < n; i++ {
		slots = append(slots, Slot{"eng_voice_" + string(rune('0'+i)), "voice_" + string(rune('0'+i))})
	}
	id := "eng_parent"
	if n == 1 {
		id = slots[0].ID
	} else {
		slots = append(slots, Slot{"eng_judge", "judge"})
	}
	return PlanGrant{GrantVersion: 1, PlanID: id, Kind: KindHire, AdmittedAt: "2026-10-17T00:00:00Z", Mode: "enforced", Limit: 24, WindowSeconds: 3600, CountBefore: 2, CountAfter: 2 + len(slots), CountUnit: CountUnit, PoolScope: PoolScope, ChargedUnits: len(slots), Slots: slots}
}
func TestGrantCanonicalShapes(t *testing.T) {
	for n := 1; n <= 4; n++ {
		g := grant(n)
		b, _ := json.Marshal(g)
		got, e := Decode(b)
		if e != nil || got.PlanID != g.PlanID {
			t.Fatalf("voices%d: %v", n, e)
		}
	}
}
func TestGrantRejectsInvalidBindingsAndUnits(t *testing.T) {
	cases := map[string]func(*PlanGrant){"missingjudge": func(g *PlanGrant) { g.Slots = g.Slots[:2] }, "aliasparent": func(g *PlanGrant) { g.PlanID = g.Slots[0].ID }, "duplicate": func(g *PlanGrant) { g.Slots[1].ID = g.Slots[0].ID }, "order": func(g *PlanGrant) { g.Slots[0].Role = "voice_1" }, "counts": func(g *PlanGrant) { g.CountAfter++ }, "unit": func(g *PlanGrant) { g.CountUnit = "asks" }, "capacity": func(g *PlanGrant) { g.Limit = 1 }, "fraction": func(g *PlanGrant) { g.AdmittedAt = "2026-10-17T00:00:00.1Z" }, "version": func(g *PlanGrant) { g.GrantVersion = 2 }}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			g := grant(2)
			mut(&g)
			if Validate(g) == nil {
				t.Fatal("invalid immutable binding accepted")
			}
		})
	}
	g := grant(1)
	g.PlanID = "eng_other"
	if Validate(g) == nil {
		t.Fatal("singleton alias not enforced")
	}
}
func TestGrantStrictJSON(t *testing.T) {
	g := grant(2)
	b, _ := json.Marshal(g)
	s := string(b)
	for _, bad := range []string{strings.Replace(s, `"grant_version":1`, `"grant_version":1,"grant_version":1`, 1), strings.Replace(s, `"mode":"enforced",`, "", 1), strings.Replace(s, `"mode":"enforced"`, `"mode":null`, 1), strings.Replace(s, `"id":"eng_voice_0"`, `"id":"eng_voice_0","id":"eng_voice_0"`, 1), strings.Replace(s, `"mode":`, `"MODE":`, 1), strings.Replace(s, `"id":`, `"ID":`, 1), s + `{}`, strings.Replace(s, `"mode":"enforced"`, `"alien":1,"mode":"enforced"`, 1)} {
		if _, e := Decode([]byte(bad)); e == nil {
			t.Fatal("ambiguous or missing JSON accepted")
		}
	}
}
