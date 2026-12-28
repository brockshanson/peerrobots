package status

import (
	"encoding/json"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"strings"
	"testing"
	"time"
)

func TestWaveJActivityAndEffectAdmission(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_wave_j", registry.StateInvoking)
	writeRow(t, dir, row)
	post := waveIData("post", map[string]interface{}{"binary": "rg", "argc": 2}, 0)
	post["effect_observation"] = map[string]interface{}{"availability": "available", "observed_at": "2026-10-17T10:00:02Z", "last_effect_at": "2026-10-17T09:42:00Z", "added": 120, "deleted": 14}
	logDir := writeEvents(t, dir, eventLine(row.EngagementID, "tool_use_post", "2026-10-17T10:00:02Z", post)+eventLine(row.EngagementID, "lease_renewed", "2026-10-17T10:00:04Z", nil))
	report, err := Query(Options{RegistryRoot: dir, LogDir: logDir, EngagementID: row.EngagementID, Now: func() time.Time { return time.Date(2026, 10, 17, 10, 0, 6, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	f := report.Freshness
	if f.LastActivityAt != "2026-10-17T10:00:02Z" || f.LastEffectAt != "2026-10-17T09:42:00Z" || !f.EffectKnown || f.EffectAdded != 120 || f.EffectDeleted != 14 {
		t.Fatalf("independent clocks/admitted shape vacuous %+v", f)
	}
	raw, err := FormatJSON(report)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, `"diff_added": 120`) || !strings.Contains(raw, `"last_activity_at": "2026-10-17T10:00:02Z"`) {
		t.Fatalf("capsule omitted facts %s", raw)
	}
	for _, render := range allRenderings(t, report) {
		if strings.Contains(render, "CANARY") {
			t.Fatalf("evidence leaked %s", render)
		}
	}
}
func TestWaveJEffectBoundaryUncertainty(t *testing.T) {
	d := &engagementDigest{}
	h := admittedEvent{eventType: "lease_renewed", timestamp: "2026-10-17T10:00:04Z"}
	absorb := func(v interface{}) int {
		raw, _ := json.Marshal(map[string]interface{}{"effect_observation": v})
		return d.absorbEffect(h, raw)
	}
	if n := absorb(map[string]interface{}{"availability": "available", "observed_at": "2026-10-17T10:00:02Z", "last_effect_at": "2026-10-17T10:00:03Z", "added": 120, "deleted": 14}); n != 1 || d.effect.Added != nil {
		t.Fatal("future effect admitted", d.effect)
	}
	if n := absorb(map[string]interface{}{"availability": "available", "observed_at": "2026-10-17T10:00:02Z", "last_effect_at": "2026-10-17T09:42:00Z", "added": 120, "deleted": 14}); n != 0 || d.effect.Added == nil {
		t.Fatal("positive failed", d.effect)
	}
	if n := absorb(map[string]interface{}{"availability": "unavailable", "observed_at": "2026-10-17T10:00:04Z"}); n != 0 || d.effect.Added != nil || d.effect.LastEffectAt != "" {
		t.Fatal("failure laundered zero/clock", d.effect)
	}
	if d.lastActivity != "" {
		t.Fatal("lease became tool activity")
	}
	for _, v := range []interface{}{map[string]interface{}{"availability": "suppressed", "observed_at": "CANARY"}, map[string]interface{}{"availability": "CANARY", "added": 1, "deleted": 2}, map[string]interface{}{"availability": "available", "observed_at": "2026-10-17T10:00:02Z", "added": -1, "deleted": 2}, map[string]interface{}{"availability": "available", "observed_at": "CANARY", "added": 1, "deleted": 2}} {
		if absorb(v) != 1 {
			t.Fatal("malformed effect accepted", v)
		}
	}
	if name, ok := admitToolName("CANARY/instruction"); ok || name != Unadmitted {
		t.Fatalf("rejected surrogate leaked %q", name)
	}
}
