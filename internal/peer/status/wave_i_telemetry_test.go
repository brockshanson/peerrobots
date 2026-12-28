package status

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func waveIData(stage string, summary interface{}, exit interface{}) map[string]interface{} {
	d := toolData("command_execution", "wave_i", stage, "CANARY_RAW_COMMAND /tmp/CANARY_PATH")
	if summary != nil {
		d["command_summary"] = summary
	}
	if exit != nil {
		d["exit_code"] = exit
	}
	d["outcome"] = "CANARY_PROSE_SUCCESS"
	d["output"] = map[string]interface{}{"preview": "CANARY_OUTPUT"}
	return d
}

func waveIQuery(t *testing.T, summary interface{}, exit interface{}) *Report {
	t.Helper()
	dir := t.TempDir()
	row := baseRow("eng_wave_i", registry.StateInvoking)
	writeRow(t, dir, row)
	logDir := writeEvents(t, dir,
		eventLine(row.EngagementID, "tool_use_pre", "2026-10-17T10:00:01.100Z", waveIData("pre", summary, nil))+
			eventLine(row.EngagementID, "tool_use_post", "2026-10-17T10:00:01.375Z", waveIData("post", summary, exit)))
	r, err := Query(Options{RegistryRoot: dir, LogDir: logDir, EngagementID: row.EngagementID, Now: func() time.Time { return time.Date(2026, 10, 17, 10, 0, 2, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestWaveIStatusPositiveAdmission(t *testing.T) {
	r := waveIQuery(t, map[string]interface{}{"binary": "rg", "argc": 2, "path": "/tmp/CANARY_PATH", "text": "CANARY_PROSE"}, 0)
	c := r.Snapshots[0].RecentCalls[0]
	if c.CommandBinary != "rg" || c.ArgumentCount == nil || *c.ArgumentCount != 2 || c.Outcome != "exit_zero" || !c.DurationKnown || c.DurationMilliseconds != 275 || c.DurationSeconds != 0 {
		t.Fatalf("admission vacuous: %+v", c)
	}
	for _, s := range allRenderings(t, r) {
		if strings.Contains(s, "CANARY") {
			t.Fatal("raw event crossed", s)
		}
	}
	detail := FormatDetail(r)
	if !strings.Contains(detail, "rg argc=2 (0.275s, outcome exit_zero)") {
		t.Fatal(detail)
	}
	raw, err := FormatJSON(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"command_binary": "rg"`, `"argument_count": 2`, `"duration_milliseconds": 275`, `"duration_seconds": 0`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("missing %s in %s", want, raw)
		}
	}
	zero := waveIQuery(t, map[string]interface{}{"binary": "pwd", "argc": 0}, 17)
	if zero.Snapshots[0].RecentCalls[0].Outcome != "exit_nonzero" {
		t.Fatal("nonzero exit not admitted")
	}
	raw, _ = FormatJSON(zero)
	if !strings.Contains(raw, `"argument_count": 0`) {
		t.Fatal("zero argc disappeared", raw)
	}
}

func TestWaveIStatusHostileAdmission(t *testing.T) {
	for _, summary := range []interface{}{
		map[string]interface{}{"binary": "CANARY", "argc": 0},
		map[string]interface{}{"binary": "/tmp/git", "argc": 0},
		map[string]interface{}{"binary": "rg", "argc": -1},
		map[string]interface{}{"binary": "rg", "argc": 4097},
		map[string]interface{}{"binary": "rg", "argc": "CANARY"},
		map[string]interface{}{"binary": "rg", "argc": 0.5},
		map[string]interface{}{"binary": "rg"}, "CANARY",
	} {
		r := waveIQuery(t, summary, "CANARY_EXIT")
		c := r.Snapshots[0].RecentCalls[0]
		if c.CommandBinary != "other" || c.ArgumentCount != nil || c.Outcome != OutcomeUnobserved || r.EventFieldsRejected < 1 {
			t.Fatalf("hostile summary admitted: %+v rejected=%d", c, r.EventFieldsRejected)
		}
		for _, s := range allRenderings(t, r) {
			if strings.Contains(s, "CANARY") || strings.Contains(s, "/tmp/git") {
				t.Fatal("hostile bytes leaked", s)
			}
		}
	}
	for _, exit := range []interface{}{"0", 0.5, -1, 256, true, map[string]interface{}{"success": true}} {
		r := waveIQuery(t, map[string]interface{}{"binary": "git", "argc": 0}, exit)
		if c := r.Snapshots[0].RecentCalls[0]; c.Outcome != OutcomeUnobserved || c.CommandBinary != "git" || r.EventFieldsRejected != 1 {
			t.Fatalf("unverified outcome=%+v rejects=%d", c, r.EventFieldsRejected)
		}
	}
	for _, exit := range []json.RawMessage{nil, json.RawMessage("null")} {
		outcome, ok := admitOutcome(exit)
		if outcome != OutcomeUnobserved || !ok {
			t.Fatal("absent exit invented")
		}

		var candidate interface{}
		if exit != nil {
			candidate = exit
		}
		r := waveIQuery(t, map[string]interface{}{"binary": "git", "argc": 0}, candidate)
		if c := r.Snapshots[0].RecentCalls[0]; c.Outcome != OutcomeUnobserved || r.EventFieldsRejected != 0 {
			t.Fatalf("omitted/null exit invented at Query boundary: %+v rejects=%d", c, r.EventFieldsRejected)
		}
	}
}

func TestWaveIStatusActivePrecisionAndVersions(t *testing.T) {
	d := engagementDigest{pending: map[string]observedCall{}}
	a, _ := admit("tool_use_pre", "2026-10-17T10:00:01.100Z")
	raw, _ := json.Marshal(waveIData("pre", map[string]interface{}{"binary": "git", "argc": 0}, nil))
	if d.absorb(a, raw) != 0 {
		t.Fatal("valid pre rejected")
	}
	var s Snapshot
	d.apply(&s, time.Date(2026, 10, 17, 10, 0, 1, 350000000, time.UTC), -1, nil)
	if !s.ActiveToolPresent || s.ActiveTool.DurationMilliseconds != 250 || activeToolLabel(&s) != "git argc=0 (0.250s)" {
		t.Fatalf("active precision %+v", s.ActiveTool)
	}
	v := s.StatusVersion()
	s.ActiveTool.DurationMilliseconds++
	if s.StatusVersion() != v {
		t.Fatal("clock alone changed material version")
	}
	n := 1
	s.ActiveTool.ArgumentCount = &n
	if s.StatusVersion() == v {
		t.Fatal("argument count not versioned")
	}
	v = s.StatusVersion()
	s.ActiveTool.CommandBinary = "rg"
	if s.StatusVersion() == v {
		t.Fatal("binary not versioned")
	}
	s.ActiveToolPresent = false
	s.RecentCalls = []ToolCall{{Name: "command_execution", CommandBinary: "git", ArgumentCount: &n, DurationKnown: true, DurationMilliseconds: 250, Outcome: "exit_zero"}}
	v = s.StatusVersion()
	s.RecentCalls[0].DurationMilliseconds++
	if s.StatusVersion() == v {
		t.Fatal("completed precise duration not versioned")
	}
	for _, change := range []func(*ToolCall){
		func(c *ToolCall) { c.CommandBinary = "rg" }, func(c *ToolCall) { x := 2; c.ArgumentCount = &x },
		func(c *ToolCall) { c.ArgumentCount = nil }, func(c *ToolCall) { c.Outcome = "exit_nonzero" },
	} {
		before := s.StatusVersion()
		change(&s.RecentCalls[0])
		if s.StatusVersion() == before {
			t.Fatal("material completed call not versioned")
		}
	}
	for _, pair := range [][2]string{{"", "2026-10-17T10:00:01Z"}, {Unadmitted, "x"}, {"2026-10-17T10:00:02Z", "2026-10-17T10:00:01Z"}} {
		if _, ok := durationMilliseconds(pair[0], pair[1]); ok {
			t.Fatal("invented duration", pair)
		}
	}
}
