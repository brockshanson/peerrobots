package status

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestSks6DiffShapeSurvivesCapture(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_sks6", registry.StateIdle)
	row.Verb = "hire"
	writeRow(t, dir, row)

	running := map[string]interface{}{"turn": 1}
	running["effect_observation"] = map[string]interface{}{
		"availability": "available", "observed_at": "2026-12-10T10:00:02Z",
		"last_effect_at": "2026-12-10T09:59:50Z", "added": 937, "deleted": 692, "basis": "base",
	}
	captured := map[string]interface{}{"turn": 1, "status": "success"}
	captured["effect_observation"] = map[string]interface{}{
		"availability": "available", "observed_at": "2026-12-10T10:00:10Z",
		"last_effect_at": "2026-12-10T10:00:05Z", "added": 937, "deleted": 692, "basis": "base",
	}
	logDir := writeEvents(t, dir,
		eventLine(row.EngagementID, "tool_use_post", "2026-12-10T10:00:02Z", running)+
			eventLine(row.EngagementID, "engagement_captured", "2026-12-10T10:00:10Z", captured))

	report, err := Query(Options{RegistryRoot: dir, LogDir: logDir, EngagementID: row.EngagementID,
		Now: func() time.Time { return time.Date(2026, 12, 10, 10, 0, 12, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	f := report.Freshness
	if !f.EffectKnown || f.EffectAdded != 937 || f.EffectDeleted != 692 {
		t.Fatalf("diff_shape regressed after capture: %+v (bug report: 937/692 -> 44/0)", f)
	}
	if f.EffectBasis != "base" {
		t.Fatalf("EffectBasis = %q, want %q", f.EffectBasis, "base")
	}

	for name, out := range map[string]string{"FormatTable": FormatTable(report), "FormatDetail": FormatDetail(report)} {
		if !strings.Contains(out, "diff_shape: +937/-692") {
			t.Errorf("%s missing the captured shape:\n%s", name, out)
		}
		if !strings.Contains(out, "captured work") {
			t.Errorf("%s does not say what diff_shape measured:\n%s", name, out)
		}
	}

	raw, err := FormatJSON(report)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, `"diff_added": 937`) || !strings.Contains(raw, `"diff_basis": "base"`) {
		t.Fatalf("FormatJSON omitted the captured shape or its basis:\n%s", raw)
	}
}

func TestSks6DiffShapeDefaultsToHeadScope(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_sks6_ask", registry.StateIdle)
	writeRow(t, dir, row)

	data := map[string]interface{}{"turn": 1}
	data["effect_observation"] = map[string]interface{}{
		"availability": "available", "observed_at": "2026-12-10T10:00:02Z",
		"last_effect_at": "2026-12-10T09:59:50Z", "added": 5, "deleted": 1,
	}
	logDir := writeEvents(t, dir, eventLine(row.EngagementID, "tool_use_post", "2026-12-10T10:00:02Z", data))

	report, err := Query(Options{RegistryRoot: dir, LogDir: logDir, EngagementID: row.EngagementID,
		Now: func() time.Time { return time.Date(2026, 12, 10, 10, 0, 12, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	if !report.Freshness.EffectKnown || report.Freshness.EffectBasis != "head" {
		t.Fatalf("a basis-less producer event must admit as head-scoped: %+v", report.Freshness)
	}
	if !strings.Contains(FormatDetail(report), "uncommitted residue vs HEAD") {
		t.Fatalf("head-scoped diff_shape did not say so:\n%s", FormatDetail(report))
	}
}

func TestSks6DiffShapeRejectsBogusBasis(t *testing.T) {
	d := &engagementDigest{}
	h := admittedEvent{eventType: "tool_use_post", timestamp: "2026-12-10T10:00:02Z"}
	raw, err := json.Marshal(map[string]interface{}{
		"effect_observation": map[string]interface{}{
			"availability": "available", "observed_at": "2026-12-10T10:00:02Z", "added": 1, "deleted": 2, "basis": "CANARY",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := d.absorbEffect(h, raw); n != 1 || d.effect.Added != nil {
		t.Fatalf("bogus basis admitted: n=%d effect=%+v", n, d.effect)
	}
}
