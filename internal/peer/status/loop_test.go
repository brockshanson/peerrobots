package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

const (
	capturedClaudeToolUsePre = "claude-tool-use-pre.jsonl"
	capturedGeminiToolUsePre = "gemini-tool-use-pre.jsonl"
	fixtureSessionID         = "session-fixture"
	fixtureToolUseID         = "tool-use-fixture"
	fixturePersonaHash       = "fixture-persona-hash"
	fixtureClaudeTargetPath  = "/workspace/fixture/SKILL.md"
	fixtureGeminiTargetPath  = "README.md"
)

func capturedClaudeToolTargetData(t *testing.T, useID, stage string) map[string]interface{} {
	t.Helper()
	path := filepath.Join("testdata", capturedClaudeToolUsePre)
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read tracked Claude tool_use_pre capture %s: %v", path, err)
	}
	for _, line := range strings.Split(string(contents), "\n") {
		var event struct {
			EventType   string                 `json:"event_type"`
			SessionID   string                 `json:"session_id"`
			PersonaHash string                 `json:"persona_hash"`
			Data        map[string]interface{} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil || event.EventType != "tool_use_pre" {
			continue
		}
		input, ok := event.Data["input"].(map[string]interface{})
		if !ok {
			continue
		}
		toolInput, ok := input["tool_input"].(map[string]interface{})
		if !ok {
			continue
		}
		filePath, ok := toolInput["file_path"].(string)
		if !ok {
			continue
		}
		if event.SessionID != fixtureSessionID || event.PersonaHash != fixturePersonaHash ||
			filePath != fixtureClaudeTargetPath || input["tool_use_id"] != fixtureToolUseID {
			t.Fatal("Claude tool-target fixture contains non-neutral path, session, hash, or tool-use values")
		}
		copy := cloneToolTargetData(t, event.Data)
		copy["tool_info"].(map[string]interface{})["stage"] = stage
		copy["input"].(map[string]interface{})["tool_use_id"] = useID
		return copy
	}
	t.Fatalf("no file_path tool_use_pre in tracked Claude capture %s", path)
	return nil
}

func capturedGeminiToolTargetData(t *testing.T, useID, stage string) map[string]interface{} {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join("testdata", capturedGeminiToolUsePre))
	if err != nil {
		t.Fatalf("read captured Gemini tool_use_pre: %v", err)
	}
	var event struct {
		EventType string                 `json:"event_type"`
		SessionID string                 `json:"session_id"`
		Data      map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(contents, &event); err != nil {
		t.Fatalf("decode captured Gemini tool_use_pre: %v", err)
	}
	if event.EventType != "tool_use_pre" || event.Data == nil {
		t.Fatalf("captured Gemini record is not an emitted tool_use_pre: %+v", event)
	}
	copy := cloneToolTargetData(t, event.Data)
	input, ok := copy["input"].(map[string]interface{})
	if !ok {
		t.Fatalf("captured Gemini status event has no input: %+v", copy)
	}
	toolInput, ok := input["tool_input"].(map[string]interface{})
	if !ok {
		t.Fatalf("captured Gemini status event has no input.tool_input: %+v", copy)
	}
	parameters, ok := toolInput["parameters"].(map[string]interface{})
	if !ok {
		t.Fatalf("captured Gemini status event has no input.tool_input.parameters: %+v", copy)
	}
	targetFile, ok := parameters["TargetFile"].(string)
	if !ok {
		t.Fatalf("captured Gemini status event has no string TargetFile: %+v", copy)
	}
	filePath, ok := toolInput["file_path"].(string)
	if !ok || filePath != targetFile {
		t.Fatalf("captured Gemini status event has no mapper-derived file_path for TargetFile: %+v", copy)
	}
	if event.SessionID != fixtureSessionID || targetFile != fixtureGeminiTargetPath || input["tool_use_id"] != fixtureToolUseID {
		t.Fatal("Gemini tool-target fixture contains non-neutral path, session, or tool-use values")
	}
	copy["tool_info"].(map[string]interface{})["stage"] = stage
	input["tool_use_id"] = useID
	return copy
}

func cloneToolTargetData(t *testing.T, data map[string]interface{}) map[string]interface{} {
	t.Helper()
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal tool event data: %v", err)
	}
	var copy map[string]interface{}
	if err := json.Unmarshal(encoded, &copy); err != nil {
		t.Fatalf("unmarshal cloned tool event data: %v", err)
	}
	return copy
}

func toolTargetData(name, useID, stage string, toolInput map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"tool_info": map[string]interface{}{"tool_name": name, "stage": stage},
		"input": map[string]interface{}{
			"tool_name":   name,
			"tool_input":  toolInput,
			"tool_use_id": useID,
		},
	}
}

func assertToolTargetEvidenceIsNotInterpretive(t *testing.T, medium string, evidence []string) {
	t.Helper()
	for _, value := range evidence {
		for _, forbidden := range []string{"agent is looping", "loop", "looping", "stuck"} {
			if strings.Contains(strings.ToLower(value), forbidden) {
				t.Fatalf("%s evidence emitted interpretive %q: %q", medium, forbidden, value)
			}
		}
	}
}

func TestToolTarget_RepeatedIdenticalToolTargetIsEvidenceNotAVerdict(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_repeat", registry.StateInvoking))

	var events strings.Builder
	for i := 1; i <= 3; i++ {
		suffix := strconv.Itoa(i)
		useID := "tu_repeat_" + suffix
		events.WriteString(eventLine("eng_repeat", "tool_use_pre", "2026-11-06T10:00:0"+suffix+"Z", capturedClaudeToolTargetData(t, useID, "pre")))
		events.WriteString(eventLine("eng_repeat", "tool_use_post", "2026-11-06T10:00:1"+suffix+"Z", capturedClaudeToolTargetData(t, useID, "post")))
	}

	report, err := Query(Options{
		RegistryRoot: dir,
		LogDir:       writeEvents(t, dir, events.String()),
		EngagementID: "eng_repeat",
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 {
		t.Fatalf("Snapshots = %d, want 1", len(report.Snapshots))
	}

	const want = "RepeatedIdenticalToolTarget count=3 window=5"
	snapshot := report.Snapshots[0]
	if len(snapshot.RepeatedToolTargets) != 1 || snapshot.RepeatedToolTargets[0].Evidence != want {
		t.Fatalf("RepeatedToolTargets = %+v, want exactly %q", snapshot.RepeatedToolTargets, want)
	}

	detail := FormatDetail(report)
	if !strings.Contains(detail, "observation:    "+want) {
		t.Fatalf("FormatDetail did not render the exact evidence:\n%s", detail)
	}
	fixture := capturedClaudeToolTargetData(t, "unused", "pre")
	filePath := fixture["input"].(map[string]interface{})["tool_input"].(map[string]interface{})["file_path"].(string)
	var detailEvidence []string
	for _, line := range strings.Split(detail, "\n") {
		if evidence, ok := strings.CutPrefix(line, "observation:    "); ok {
			detailEvidence = append(detailEvidence, evidence)
		}
	}
	assertToolTargetEvidenceIsNotInterpretive(t, "FormatDetail", detailEvidence)

	wire, err := FormatJSON(report)
	if err != nil {
		t.Fatalf("FormatJSON: %v", err)
	}
	var decoded struct {
		Rows []struct {
			Observations []struct {
				Evidence string `json:"evidence"`
			} `json:"repeated_identical_tool_targets"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(wire), &decoded); err != nil {
		t.Fatalf("FormatJSON returned invalid wire JSON: %v\n%s", err, wire)
	}
	if len(decoded.Rows) != 1 || len(decoded.Rows[0].Observations) != 1 || decoded.Rows[0].Observations[0].Evidence != want {
		t.Fatalf("wire repeated_identical_tool_targets = %+v, want exactly %q", decoded.Rows, want)
	}
	assertToolTargetEvidenceIsNotInterpretive(t, "FormatJSON", []string{decoded.Rows[0].Observations[0].Evidence})
	for _, rendered := range []struct {
		name, value string
	}{
		{name: "FormatDetail", value: detail},
		{name: "FormatJSON", value: wire},
	} {
		if strings.Contains(strings.ToLower(rendered.value), strings.ToLower(filePath)) {
			t.Fatalf("%s emitted raw target path %q:\n%s", rendered.name, filePath, rendered.value)
		}
	}
}

func TestToolTarget_RepeatedToolTargetChangesStatusVersion(t *testing.T) {
	withoutObservation := Snapshot{EngagementID: "eng_loop_version"}
	withObservation := withoutObservation
	withObservation.RepeatedToolTargets = []ToolTargetObservation{{
		Evidence: "RepeatedIdenticalToolTarget count=3 window=5",
	}}

	if before, after := VersionOf(withoutObservation), VersionOf(withObservation); before == after {
		t.Fatalf("status_version unchanged (%s) when repeated-tool-target evidence appeared; --if-version would hide the new observation", before)
	}
}

func TestToolTarget_RepeatedIdenticalToolTargetIncludesToolName(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_tuple", registry.StateInvoking))

	var events strings.Builder
	for i, name := range []string{"Read", "Edit", "Write", "Read", "Edit"} {
		useID := "tu_tuple_" + strconv.Itoa(i)
		events.WriteString(eventLine("eng_tuple", "tool_use_pre", "2026-11-06T10:00:0"+strconv.Itoa(i)+"Z", toolTargetData(name, useID, "pre", map[string]interface{}{"file_path": "internal/peer/status/query.go"})))
	}

	report, err := Query(Options{RegistryRoot: dir, LogDir: writeEvents(t, dir, events.String()), EngagementID: "eng_tuple"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if got := report.Snapshots[0].RepeatedToolTargets; len(got) != 0 {
		t.Fatalf("RepeatedToolTargets = %+v for target shared by distinct tools, want none", got)
	}
}

func TestToolTarget_RepeatedIdenticalGeminiToolTarget(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_gemini_target", registry.StateInvoking))

	var events strings.Builder
	for i := 1; i <= 3; i++ {
		useID := "tu_gemini_" + strconv.Itoa(i)
		data := capturedGeminiToolTargetData(t, useID, "pre")
		input := data["input"].(map[string]interface{})
		toolInput := input["tool_input"].(map[string]interface{})
		delete(toolInput, "file_path")
		events.WriteString(eventLine("eng_gemini_target", "tool_use_pre", "2026-11-06T10:07:0"+strconv.Itoa(i)+"Z", data))
	}

	report, err := Query(Options{RegistryRoot: dir, LogDir: writeEvents(t, dir, events.String()), EngagementID: "eng_gemini_target"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if got := report.Snapshots[0].RepeatedToolTargets; len(got) != 1 || got[0].Evidence != "RepeatedIdenticalToolTarget count=3 window=5" {
		t.Fatalf("RepeatedToolTargets from captured Gemini TargetFile fallback = %+v, want the exact evidence", got)
	}
}

func TestToolTarget_RepeatedIdenticalToolTargetSlidesOutOfTheWindow(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_loop_slides", registry.StateInvoking))

	var events strings.Builder
	for i, target := range []string{
		"internal/peer/status/query.go",
		"internal/peer/status/query.go",
		"internal/peer/status/query.go",
		"internal/peer/status/format.go",
		"internal/peer/status/version.go",
		"internal/peer/status/boundary.go",
	} {
		suffix := strconv.Itoa(i)
		useID := "tu_slide_" + suffix
		events.WriteString(eventLine("eng_loop_slides", "tool_use_pre", "2026-11-06T10:01:0"+suffix+"Z", toolTargetData("Edit", useID, "pre", map[string]interface{}{"file_path": target})))
	}

	report, err := Query(Options{
		RegistryRoot: dir,
		LogDir:       writeEvents(t, dir, events.String()),
		EngagementID: "eng_loop_slides",
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if got := report.Snapshots[0].RepeatedToolTargets; len(got) != 0 {
		t.Fatalf("RepeatedToolTargets = %+v after repeated calls slid out of the five-call window, want none", got)
	}
}

func TestToolTarget_RepeatedIdenticalToolTargetUsesUnpairedPosts(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_loop_post_only", registry.StateInvoking))

	var events strings.Builder
	for i := 1; i <= 3; i++ {
		suffix := strconv.Itoa(i)
		events.WriteString(eventLine("eng_loop_post_only", "tool_use_post", "2026-11-06T10:02:0"+suffix+"Z", toolTargetData("Edit", "tu_post_"+suffix, "post", map[string]interface{}{"file_path": "internal/peer/status/query.go"})))
	}
	report, err := Query(Options{
		RegistryRoot: dir,
		LogDir:       writeEvents(t, dir, events.String()),
		EngagementID: "eng_loop_post_only",
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if got := report.Snapshots[0].RepeatedToolTargets; len(got) != 1 || got[0].Evidence != "RepeatedIdenticalToolTarget count=3 window=5" {
		t.Fatalf("RepeatedToolTargets from unpaired posts = %+v, want the exact evidence", got)
	}
}

func TestToolTarget_RepeatedIdenticalToolTargetPathlessCallsAdvanceWindow(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_loop_pathless", registry.StateInvoking))

	var events strings.Builder
	for i := 1; i <= 3; i++ {
		suffix := strconv.Itoa(i)
		events.WriteString(eventLine("eng_loop_pathless", "tool_use_pre", "2026-11-06T10:03:0"+suffix+"Z", toolTargetData("Edit", "tu_edit_"+suffix, "pre", map[string]interface{}{"file_path": "internal/peer/status/query.go"})))
	}
	for i := 1; i <= 5; i++ {
		suffix := strconv.Itoa(i)
		events.WriteString(eventLine("eng_loop_pathless", "tool_use_pre", "2026-11-06T10:04:0"+suffix+"Z", toolTargetData("Bash", "tu_bash_"+suffix, "pre", map[string]interface{}{"command": "go test ./internal/peer/status"})))
	}

	report, err := Query(Options{RegistryRoot: dir, LogDir: writeEvents(t, dir, events.String()), EngagementID: "eng_loop_pathless"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if got := report.Snapshots[0].RepeatedToolTargets; len(got) != 0 {
		t.Fatalf("RepeatedToolTargets = %+v after five path-less Bash calls, want none", got)
	}
}

func TestToolTarget_RepeatedIdenticalToolTargetIgnoresDuplicatePreIDs(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_loop_duplicates", registry.StateInvoking))

	var events strings.Builder
	for i := 1; i <= 3; i++ {
		suffix := strconv.Itoa(i)
		events.WriteString(eventLine("eng_loop_duplicates", "tool_use_pre", "2026-11-06T10:05:0"+suffix+"Z", toolTargetData("Edit", "tu_duplicate", "pre", map[string]interface{}{"file_path": "internal/peer/status/query.go"})))
	}

	report, err := Query(Options{RegistryRoot: dir, LogDir: writeEvents(t, dir, events.String()), EngagementID: "eng_loop_duplicates"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if got := report.Snapshots[0].RepeatedToolTargets; len(got) != 0 {
		t.Fatalf("RepeatedToolTargets = %+v for duplicate pre IDs, want none", got)
	}
}

func TestToolTarget_RepeatedIdenticalToolTargetIgnoresEmptyPreIDs(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_loop_empty", registry.StateInvoking))

	var events strings.Builder
	for i := 1; i <= 3; i++ {
		suffix := strconv.Itoa(i)
		data := toolTargetData("Edit", "", "pre", map[string]interface{}{"file_path": "internal/peer/status/query.go"})
		events.WriteString(eventLine("eng_loop_empty", "tool_use_pre", "2026-11-06T10:06:0"+suffix+"Z", data))
		events.WriteString(eventLine("eng_loop_empty", "tool_use_post", "2026-11-06T10:07:0"+suffix+"Z", toolTargetData("Edit", "", "post", map[string]interface{}{"file_path": "internal/peer/status/query.go"})))
	}

	report, err := Query(Options{RegistryRoot: dir, LogDir: writeEvents(t, dir, events.String()), EngagementID: "eng_loop_empty"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if got := report.Snapshots[0].RepeatedToolTargets; len(got) != 0 {
		t.Fatalf("RepeatedToolTargets = %+v for empty pre IDs, want none", got)
	}
}
