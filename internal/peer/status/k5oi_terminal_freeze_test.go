package status

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestK5oi_TerminalRowFreezesElapsedAndDropsActiveTool(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_k5oi_idle", registry.StateIdle)
	row.CreatedAt = "2026-12-11T10:00:00Z"
	writeRow(t, dir, row)

	logDir := writeEvents(t, dir,
		eventLine("eng_k5oi_idle", "tool_use_pre", "2026-12-11T10:00:15Z", toolData("bash", "tu_stale", "pre", "sleep 60")),
	)

	now1 := time.Date(2026, 12, 11, 10, 1, 0, 0, time.UTC)
	now2 := time.Date(2026, 12, 11, 10, 10, 0, 0, time.UTC)

	r1, err := Query(Options{
		RegistryRoot: dir,
		LogDir:       logDir,
		EngagementID: "eng_k5oi_idle",
		Now:          func() time.Time { return now1 },
	})
	if err != nil {
		t.Fatalf("Query(now1): %v", err)
	}
	r2, err := Query(Options{
		RegistryRoot: dir,
		LogDir:       logDir,
		EngagementID: "eng_k5oi_idle",
		Now:          func() time.Time { return now2 },
	})
	if err != nil {
		t.Fatalf("Query(now2): %v", err)
	}

	s1 := r1.Snapshots[0]
	s2 := r2.Snapshots[0]

	if s1.ActiveToolPresent || s2.ActiveToolPresent {
		t.Fatalf("terminal row reported ActiveToolPresent (now1=%v, now2=%v), want false", s1.ActiveToolPresent, s2.ActiveToolPresent)
	}
	if !s1.ElapsedKnown || s1.ElapsedSeconds != 15 {
		t.Fatalf("now1 Elapsed = (%d, known=%v), want (15, true) frozen at last event 10:00:15Z", s1.ElapsedSeconds, s1.ElapsedKnown)
	}
	if !s2.ElapsedKnown || s2.ElapsedSeconds != 15 {
		t.Fatalf("now2 Elapsed = (%d, known=%v), want (15, true) frozen at last event 10:00:15Z", s2.ElapsedSeconds, s2.ElapsedKnown)
	}
	if len(s1.RecentCalls) != 1 || s1.RecentCalls[0].Outcome != OutcomeUnobserved || s1.RecentCalls[0].DurationKnown {
		t.Fatalf("RecentCalls = %+v, want 1 unfinished call with OutcomeUnobserved and DurationKnown=false", s1.RecentCalls)
	}

	for i, rep := range []*Report{r1, r2} {
		rawJSON, err := FormatJSON(rep)
		if err != nil {
			t.Fatalf("FormatJSON[%d]: %v", i, err)
		}
		var doc struct {
			Rows []map[string]interface{} `json:"rows"`
		}
		if err := json.Unmarshal([]byte(rawJSON), &doc); err != nil {
			t.Fatalf("unmarshal JSON[%d]: %v", i, err)
		}
		if len(doc.Rows) != 1 {
			t.Fatalf("JSON[%d] rows = %d, want 1", i, len(doc.Rows))
		}
		if _, hasActive := doc.Rows[0]["active_tool"]; hasActive {
			t.Fatalf("JSON[%d] unexpectedly emitted active_tool on terminal row: %s", i, rawJSON)
		}
		if got, ok := doc.Rows[0]["elapsed_seconds"].(float64); !ok || int(got) != 15 {
			t.Fatalf("JSON[%d] elapsed_seconds = %v, want 15", i, doc.Rows[0]["elapsed_seconds"])
		}
		assertUnfinishedJSONCall(t, doc.Rows[0], rawJSON)

		detail := FormatDetail(rep)
		if strings.Contains(detail, "active_tool:") {
			t.Fatalf("FormatDetail[%d] unexpectedly emitted active_tool:\n%s", i, detail)
		}
		if !strings.Contains(detail, "elapsed=15s") || strings.Contains(detail, "elapsed:") {
			t.Fatalf("FormatDetail[%d] did not keep frozen elapsed only in its compact summary:\n%s", i, detail)
		}

		table := FormatTable(rep)
		lines := strings.Split(table, "\n")
		toolCol := -1
		for idx, col := range strings.Fields(lines[0]) {
			if col == "tool" {
				toolCol = idx
				break
			}
		}
		if toolCol < 0 {
			t.Fatalf("FormatTable[%d] missing tool header:\n%s", i, table)
		}
		var rowLine string
		for _, line := range lines[1:] {
			if strings.Contains(line, "eng_k5oi_idle") {
				rowLine = line
				break
			}
		}
		if rowLine == "" {
			t.Fatalf("FormatTable[%d] missing row eng_k5oi_idle:\n%s", i, table)
		}
		if strings.Contains(rowLine, "bash") {
			t.Fatalf("FormatTable[%d] unexpectedly rendered stale tool in table row: %q", i, rowLine)
		}
		fields := strings.Fields(rowLine)
		if toolCol >= len(fields) || fields[toolCol] != "—" {
			t.Fatalf("FormatTable[%d] tool column = %v (idx %d), want — in %q", i, fields, toolCol, rowLine)
		}
	}
}

func TestK5oi_NonTerminalRowStillReportsActiveToolAndGrowingElapsed(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_k5oi_live", registry.StateInvoking)
	row.CreatedAt = "2026-12-11T10:00:00Z"
	writeRow(t, dir, row)

	logDir := writeEvents(t, dir,
		eventLine("eng_k5oi_live", "tool_use_pre", "2026-12-11T10:00:15Z", toolData("bash", "tu_live", "pre", "sleep 60")),
	)

	now1 := time.Date(2026, 12, 11, 10, 1, 0, 0, time.UTC)
	r1, err := Query(Options{
		RegistryRoot: dir,
		LogDir:       logDir,
		EngagementID: "eng_k5oi_live",
		Now:          func() time.Time { return now1 },
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	s := r1.Snapshots[0]
	if !s.ActiveToolPresent {
		t.Fatal("non-terminal row ActiveToolPresent = false, want true")
	}
	if !s.ElapsedKnown || s.ElapsedSeconds != 60 {
		t.Fatalf("non-terminal row Elapsed = (%d, known=%v), want (60, true)", s.ElapsedSeconds, s.ElapsedKnown)
	}

	rSkew, err := Query(Options{
		RegistryRoot: dir,
		LogDir:       logDir,
		EngagementID: "eng_k5oi_live",
		Now:          func() time.Time { return time.Date(2026, 12, 11, 9, 59, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("Query(skew): %v", err)
	}
	if rSkew.Snapshots[0].ElapsedKnown {
		t.Fatalf("skewed non-terminal ElapsedKnown = true, want false when CreatedAt > Now")
	}
}

func TestK5oi_StateErrorKeepsUnfinishedToolInRecentCalls(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_k5oi_err", registry.StateError)
	row.CreatedAt = "2026-12-11T10:00:00Z"
	writeRow(t, dir, row)

	logDir := writeEvents(t, dir,
		eventLine("eng_k5oi_err", "tool_use_pre", "2026-12-11T10:00:15Z", toolData("bash", "tu_err", "pre", "go test ./..."))+
			eventLine("eng_k5oi_err", "engagement_failed", "2026-12-11T10:00:25Z", map[string]interface{}{"reason": "crash"}),
	)

	now := time.Date(2026, 12, 11, 10, 5, 0, 0, time.UTC)
	rep, err := Query(Options{
		RegistryRoot: dir,
		LogDir:       logDir,
		EngagementID: "eng_k5oi_err",
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	s := rep.Snapshots[0]
	if s.ActiveToolPresent {
		t.Fatal("StateError row reported ActiveToolPresent = true, want false")
	}
	if !s.ElapsedKnown || s.ElapsedSeconds != 25 {
		t.Fatalf("StateError Elapsed = (%d, known=%v), want (25, true)", s.ElapsedSeconds, s.ElapsedKnown)
	}
	if len(s.RecentCalls) != 1 {
		t.Fatalf("RecentCalls len = %d, want 1", len(s.RecentCalls))
	}
	c := s.RecentCalls[0]
	if c.Name != "bash" || c.Outcome != OutcomeUnobserved || c.DurationKnown || c.CompletedAt != "" {
		t.Fatalf("unfinished call = %+v, want bash with OutcomeUnobserved, DurationKnown=false, CompletedAt=\"\"", c)
	}

	rawJSON, err := FormatJSON(rep)
	if err != nil {
		t.Fatalf("FormatJSON: %v", err)
	}
	var doc struct {
		Rows []map[string]interface{} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &doc); err != nil {
		t.Fatalf("unmarshal JSON: %v", err)
	}
	if len(doc.Rows) != 1 {
		t.Fatalf("JSON rows = %d, want 1", len(doc.Rows))
	}
	assertUnfinishedJSONCall(t, doc.Rows[0], rawJSON)
}

func TestK5oi_StateRetiredLateLeaseStateChangedDoesNotExtendElapsed(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_k5oi_ret", registry.StateRetired)
	row.CreatedAt = "2026-12-11T10:00:00Z"
	writeRow(t, dir, row)

	logDir := writeEvents(t, dir,
		eventLine("eng_k5oi_ret", "engagement_captured", "2026-12-11T10:00:20Z", nil)+
			eventLine("eng_k5oi_ret", "lease_state_changed", "2026-12-11T12:00:00Z", nil),
	)

	now := time.Date(2026, 12, 11, 12, 5, 0, 0, time.UTC)
	rep, err := Query(Options{
		RegistryRoot: dir,
		LogDir:       logDir,
		EngagementID: "eng_k5oi_ret",
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	s := rep.Snapshots[0]
	if !s.ElapsedKnown || s.ElapsedSeconds != 20 {
		t.Fatalf("StateRetired Elapsed = (%d, known=%v), want (20, true) frozen at engagement_captured", s.ElapsedSeconds, s.ElapsedKnown)
	}
}

func TestK5oi_TrailingInvalidTimestampPreservesElapsed(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_k5oi_badts", registry.StateIdle)
	row.CreatedAt = "2026-12-11T10:00:00Z"
	writeRow(t, dir, row)

	logDir := writeEvents(t, dir,
		eventLine("eng_k5oi_badts", "tool_use_pre", "2026-12-11T10:00:15Z", toolData("bash", "tu_1", "pre", "ls"))+
			eventLine("eng_k5oi_badts", "lease_renewed", "not-a-timestamp", nil),
	)

	now := time.Date(2026, 12, 11, 10, 5, 0, 0, time.UTC)
	rep, err := Query(Options{
		RegistryRoot: dir,
		LogDir:       logDir,
		EngagementID: "eng_k5oi_badts",
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	s := rep.Snapshots[0]
	if !s.ElapsedKnown || s.ElapsedSeconds != 15 {
		t.Fatalf("Elapsed = (%d, known=%v), want (15, true) preserved across trailing invalid timestamp", s.ElapsedSeconds, s.ElapsedKnown)
	}
}

func TestK5oi_TerminalRowWithNoEventsOrSkewedEndReportsElapsedUnknown(t *testing.T) {
	t.Run("no events", func(t *testing.T) {
		dir := t.TempDir()
		row := baseRow("eng_k5oi_empty", registry.StateIdle)
		row.CreatedAt = "2026-12-11T10:00:00Z"
		writeRow(t, dir, row)
		logDir := writeEvents(t, dir, "")

		rep, err := Query(Options{
			RegistryRoot: dir,
			LogDir:       logDir,
			EngagementID: "eng_k5oi_empty",
			Now:          func() time.Time { return time.Date(2026, 12, 11, 10, 5, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		if rep.Snapshots[0].ElapsedKnown {
			t.Fatalf("ElapsedKnown = true, want false when terminal row has no events")
		}
	})

	t.Run("end before created_at", func(t *testing.T) {
		dir := t.TempDir()
		row := baseRow("eng_k5oi_skew", registry.StateIdle)
		row.CreatedAt = "2026-12-11T10:00:30Z"
		writeRow(t, dir, row)
		logDir := writeEvents(t, dir,
			eventLine("eng_k5oi_skew", "engagement_captured", "2026-12-11T10:00:10Z", nil),
		)

		rep, err := Query(Options{
			RegistryRoot: dir,
			LogDir:       logDir,
			EngagementID: "eng_k5oi_skew",
			Now:          func() time.Time { return time.Date(2026, 12, 11, 10, 5, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		if rep.Snapshots[0].ElapsedKnown {
			t.Fatalf("ElapsedKnown = true (ElapsedSeconds=%d), want false when end < CreatedAt", rep.Snapshots[0].ElapsedSeconds)
		}
	})
}

func assertUnfinishedJSONCall(t *testing.T, row map[string]interface{}, rawJSON string) {
	t.Helper()
	calls, ok := row["recent_calls"].([]interface{})
	if !ok || len(calls) != 1 {
		t.Fatalf("JSON recent_calls = %v, want 1 call in %s", row["recent_calls"], rawJSON)
	}
	call, ok := calls[0].(map[string]interface{})
	if !ok {
		t.Fatalf("JSON recent_calls[0] has unexpected type %T in %s", calls[0], rawJSON)
	}
	if call["outcome"] != OutcomeUnobserved {
		t.Fatalf("JSON recent_calls[0].outcome = %v, want %q", call["outcome"], OutcomeUnobserved)
	}
	if _, hasCompletedAt := call["completed_at"]; hasCompletedAt {
		t.Fatalf("JSON recent_calls[0] unexpectedly emitted completed_at: %v", call["completed_at"])
	}
	if _, hasDuration := call["duration_seconds"]; hasDuration {
		t.Fatalf("JSON recent_calls[0] unexpectedly emitted duration_seconds: %v", call["duration_seconds"])
	}
	if call["name"] != OtherToolFact {
		t.Fatalf("JSON recent_calls[0].name = %v, want %q", call["name"], OtherToolFact)
	}
}

func TestK5oi_RecentCallsMergesAndCapsChronologically(t *testing.T) {
	t.Run("unfinished before completed stays oldest first", func(t *testing.T) {
		dir := t.TempDir()
		row := baseRow("eng_k5oi_order", registry.StateError)
		row.CreatedAt = "2026-12-11T10:00:00Z"
		writeRow(t, dir, row)

		logDir := writeEvents(t, dir,
			eventLine("eng_k5oi_order", "tool_use_pre", "2026-12-11T10:00:15Z", toolData("bash", "tu_unfin", "pre", "sleep 5"))+
				eventLine("eng_k5oi_order", "tool_use_pre", "2026-12-11T10:00:18Z", toolData("ls", "tu_done", "pre", "ls"))+
				eventLine("eng_k5oi_order", "tool_use_post", "2026-12-11T10:00:20Z", toolData("ls", "tu_done", "post", "ls")),
		)
		rep, err := Query(Options{
			RegistryRoot: dir,
			LogDir:       logDir,
			EngagementID: "eng_k5oi_order",
			Now:          func() time.Time { return time.Date(2026, 12, 11, 10, 5, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		calls := rep.Snapshots[0].RecentCalls
		if len(calls) != 2 || calls[0].Name != "bash" || calls[1].Name != "ls" {
			t.Fatalf("RecentCalls = %+v, want [bash (10:00:15), ls (10:00:18)]", calls)
		}
	})

	t.Run("old unfinished dropped when completed buffer is full", func(t *testing.T) {
		dir := t.TempDir()
		row := baseRow("eng_k5oi_cap", registry.StateError)
		row.CreatedAt = "2026-12-11T10:00:00Z"
		writeRow(t, dir, row)

		lines := eventLine("eng_k5oi_cap", "tool_use_pre", "2026-12-11T10:00:05Z", toolData("old_unfinished", "tu_0", "pre", "x")) +
			eventLine("eng_k5oi_cap", "tool_use_pre", "2026-12-11T10:01:00Z", toolData("c1", "tu_1", "pre", "c1")) +
			eventLine("eng_k5oi_cap", "tool_use_post", "2026-12-11T10:01:05Z", toolData("c1", "tu_1", "post", "c1")) +
			eventLine("eng_k5oi_cap", "tool_use_pre", "2026-12-11T10:02:00Z", toolData("c2", "tu_2", "pre", "c2")) +
			eventLine("eng_k5oi_cap", "tool_use_post", "2026-12-11T10:02:05Z", toolData("c2", "tu_2", "post", "c2")) +
			eventLine("eng_k5oi_cap", "tool_use_pre", "2026-12-11T10:03:00Z", toolData("c3", "tu_3", "pre", "c3")) +
			eventLine("eng_k5oi_cap", "tool_use_post", "2026-12-11T10:03:05Z", toolData("c3", "tu_3", "post", "c3")) +
			eventLine("eng_k5oi_cap", "tool_use_pre", "2026-12-11T10:04:00Z", toolData("c4", "tu_4", "pre", "c4")) +
			eventLine("eng_k5oi_cap", "tool_use_post", "2026-12-11T10:04:05Z", toolData("c4", "tu_4", "post", "c4")) +
			eventLine("eng_k5oi_cap", "tool_use_pre", "2026-12-11T10:05:00Z", toolData("c5", "tu_5", "pre", "c5")) +
			eventLine("eng_k5oi_cap", "tool_use_post", "2026-12-11T10:05:05Z", toolData("c5", "tu_5", "post", "c5"))

		logDir := writeEvents(t, dir, lines)
		rep, err := Query(Options{
			RegistryRoot: dir,
			LogDir:       logDir,
			EngagementID: "eng_k5oi_cap",
			Now:          func() time.Time { return time.Date(2026, 12, 11, 10, 6, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		calls := rep.Snapshots[0].RecentCalls
		if len(calls) != recentCallLimit {
			t.Fatalf("len(RecentCalls) = %d, want %d", len(calls), recentCallLimit)
		}
		want := []string{"c1", "c2", "c3", "c4", "c5"}
		for i, name := range want {
			if calls[i].Name != name {
				t.Fatalf("RecentCalls[%d].Name = %q, want %q (all=%+v)", i, calls[i].Name, name, calls)
			}
		}
	})

	t.Run("completed out of start order retains the newest starts", func(t *testing.T) {
		dir := t.TempDir()
		row := baseRow("eng_k5oi_completion_order", registry.StateError)
		row.CreatedAt = "2026-12-11T10:00:00Z"
		writeRow(t, dir, row)

		lines := eventLine("eng_k5oi_completion_order", "tool_use_pre", "2026-12-11T10:00:00Z", toolData("a", "tu_a", "pre", "a")) +
			eventLine("eng_k5oi_completion_order", "tool_use_pre", "2026-12-11T10:01:00Z", toolData("b", "tu_b", "pre", "b")) +
			eventLine("eng_k5oi_completion_order", "tool_use_pre", "2026-12-11T10:02:00Z", toolData("c", "tu_c", "pre", "c")) +
			eventLine("eng_k5oi_completion_order", "tool_use_pre", "2026-12-11T10:03:00Z", toolData("d", "tu_d", "pre", "d")) +
			eventLine("eng_k5oi_completion_order", "tool_use_pre", "2026-12-11T10:04:00Z", toolData("e", "tu_e", "pre", "e")) +
			eventLine("eng_k5oi_completion_order", "tool_use_pre", "2026-12-11T10:05:00Z", toolData("f", "tu_f", "pre", "f")) +
			eventLine("eng_k5oi_completion_order", "tool_use_post", "2026-12-11T10:06:00Z", toolData("b", "tu_b", "post", "b")) +
			eventLine("eng_k5oi_completion_order", "tool_use_post", "2026-12-11T10:07:00Z", toolData("c", "tu_c", "post", "c")) +
			eventLine("eng_k5oi_completion_order", "tool_use_post", "2026-12-11T10:08:00Z", toolData("d", "tu_d", "post", "d")) +
			eventLine("eng_k5oi_completion_order", "tool_use_post", "2026-12-11T10:09:00Z", toolData("e", "tu_e", "post", "e")) +
			eventLine("eng_k5oi_completion_order", "tool_use_post", "2026-12-11T10:10:00Z", toolData("f", "tu_f", "post", "f")) +
			eventLine("eng_k5oi_completion_order", "tool_use_post", "2026-12-11T10:11:00Z", toolData("a", "tu_a", "post", "a"))
		logDir := writeEvents(t, dir, lines)

		rep, err := Query(Options{
			RegistryRoot: dir,
			LogDir:       logDir,
			EngagementID: "eng_k5oi_completion_order",
			Now:          func() time.Time { return time.Date(2026, 12, 11, 10, 12, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		calls := rep.Snapshots[0].RecentCalls
		want := []string{"b", "c", "d", "e", "f"}
		if len(calls) != len(want) {
			t.Fatalf("len(RecentCalls) = %d, want %d (%+v)", len(calls), len(want), calls)
		}
		for i, name := range want {
			if calls[i].Name != name {
				t.Fatalf("RecentCalls[%d].Name = %q, want %q (all=%+v)", i, calls[i].Name, name, calls)
			}
		}

		rawJSON, err := FormatJSON(rep)
		if err != nil {
			t.Fatalf("FormatJSON: %v", err)
		}
		var doc struct {
			Rows []struct {
				RecentCalls []struct {
					StartedAt string `json:"started_at"`
				} `json:"recent_calls"`
			} `json:"rows"`
		}
		if err := json.Unmarshal([]byte(rawJSON), &doc); err != nil {
			t.Fatalf("unmarshal JSON: %v", err)
		}
		if len(doc.Rows) != 1 || len(doc.Rows[0].RecentCalls) != len(want) {
			t.Fatalf("JSON recent_calls = %+v, want five calls", doc.Rows)
		}
		wantStarts := []string{
			"2026-12-11T10:01:00Z",
			"2026-12-11T10:02:00Z",
			"2026-12-11T10:03:00Z",
			"2026-12-11T10:04:00Z",
			"2026-12-11T10:05:00Z",
		}
		for i, wantStart := range wantStarts {
			if got := doc.Rows[0].RecentCalls[i].StartedAt; got != wantStart {
				t.Fatalf("JSON recent_calls[%d].started_at = %q, want %q (%s)", i, got, wantStart, rawJSON)
			}
		}

		detail := FormatDetail(rep)
		if strings.Contains(detail, "call:           other tool (660s") {
			t.Fatalf("FormatDetail retained A's older start despite the full buffer:\n%s", detail)
		}
		if got := strings.Count(detail, "(300s, outcome unobserved)"); got != len(want) {
			t.Fatalf("FormatDetail rendered %d retained calls, want %d:\n%s", got, len(want), detail)
		}
	})
}

func TestK5oi_TerminalElapsedClampedToNowAndIgnoresUnadmittedEventType(t *testing.T) {
	t.Run("future lifecycle timestamp clamped to now", func(t *testing.T) {
		dir := t.TempDir()
		row := baseRow("eng_k5oi_future", registry.StateIdle)
		row.CreatedAt = "2026-12-11T10:00:00Z"
		writeRow(t, dir, row)

		logDir := writeEvents(t, dir,
			eventLine("eng_k5oi_future", "engagement_captured", "2026-12-11T10:10:00Z", nil),
		)
		rep, err := Query(Options{
			RegistryRoot: dir,
			LogDir:       logDir,
			EngagementID: "eng_k5oi_future",
			Now:          func() time.Time { return time.Date(2026, 12, 11, 10, 5, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		s := rep.Snapshots[0]
		if !s.ElapsedKnown || s.ElapsedSeconds != 300 {
			t.Fatalf("Elapsed = (%d, known=%v), want (300, true) clamped to now", s.ElapsedSeconds, s.ElapsedKnown)
		}
	})

	t.Run("unadmitted event type does not advance lastParsedAt", func(t *testing.T) {
		dir := t.TempDir()
		row := baseRow("eng_k5oi_unadmitted", registry.StateIdle)
		row.CreatedAt = "2026-12-11T10:00:00Z"
		writeRow(t, dir, row)

		logDir := writeEvents(t, dir,
			eventLine("eng_k5oi_unadmitted", "tool_use_pre", "2026-12-11T10:00:15Z", toolData("bash", "tu_1", "pre", "ls"))+
				eventLine("eng_k5oi_unadmitted", "unknown_custom_event", "2026-12-11T10:04:00Z", nil),
		)
		rep, err := Query(Options{
			RegistryRoot: dir,
			LogDir:       logDir,
			EngagementID: "eng_k5oi_unadmitted",
			Now:          func() time.Time { return time.Date(2026, 12, 11, 10, 5, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		s := rep.Snapshots[0]
		if !s.ElapsedKnown || s.ElapsedSeconds != 15 {
			t.Fatalf("Elapsed = (%d, known=%v), want (15, true) ignoring unadmitted event type", s.ElapsedSeconds, s.ElapsedKnown)
		}
	})
}
