package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestY1axGeminiGoldenWireReplaySurfacesRecentCalls(t *testing.T) {
	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "README.md"), []byte("fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	data := y1axGeminiGoldenToolData(t)
	pre := y1axCloneToolData(t, data)
	post := y1axCloneToolData(t, data)
	pre["tool_info"].(map[string]interface{})["stage"] = "pre"
	post["tool_info"].(map[string]interface{})["stage"] = "post"
	report := queryWithWorkdir(t, "eng_y1ax_write", workdir,
		eventLine("eng_y1ax_write", "tool_use_pre", "2026-12-12T00:00:00Z", pre)+
			eventLine("eng_y1ax_write", "tool_use_post", "2026-12-12T00:00:01Z", post))
	if len(report.Snapshots[0].RecentCalls) != 1 {
		t.Fatalf("RecentCalls = %+v, want one completed call", report.Snapshots[0].RecentCalls)
	}
	call := report.Snapshots[0].RecentCalls[0]
	if call.TargetPath != "README.md" || call.Outcome != OutcomeUnobserved {
		t.Fatalf("call = %+v, want README.md and an honestly unobserved outcome", call)
	}
	detail := FormatDetail(report)
	jsonOutput, err := FormatJSON(report)
	if err != nil {
		t.Fatalf("FormatJSON: %v", err)
	}
	if strings.Contains(detail, OtherToolFact) || strings.Contains(jsonOutput, OtherToolFact) ||
		!strings.Contains(detail, "README.md") || !strings.Contains(jsonOutput, `"target_path": "README.md"`) {
		t.Fatalf("recorded mapper output was not rendered through status's human and JSON surfaces:\n%s\n%s", detail, jsonOutput)
	}
}

func TestY1axCodexFileChangeGoldenWireReplaySurfacesRecentCalls(t *testing.T) {
	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "changed.txt"), []byte("fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	data := y1axCodexFileChangeGoldenToolData(t)
	pre := cloneToolTargetData(t, data)
	post := cloneToolTargetData(t, data)
	pre["tool_info"].(map[string]interface{})["stage"] = "pre"
	post["tool_info"].(map[string]interface{})["stage"] = "post"
	report := queryWithWorkdir(t, "eng_y1ax_file_change", workdir,
		eventLine("eng_y1ax_file_change", "tool_use_pre", "2026-12-12T00:00:00Z", pre)+
			eventLine("eng_y1ax_file_change", "tool_use_post", "2026-12-12T00:00:01Z", post))
	if len(report.Snapshots[0].RecentCalls) != 1 {
		t.Fatalf("RecentCalls = %+v, want one completed call", report.Snapshots[0].RecentCalls)
	}
	call := report.Snapshots[0].RecentCalls[0]
	if call.TargetPath != "changed.txt" || call.Outcome != OutcomeUnobserved {
		t.Fatalf("call = %+v, want changed.txt and an honestly unobserved outcome", call)
	}
	detail := FormatDetail(report)
	jsonOutput, err := FormatJSON(report)
	if err != nil {
		t.Fatalf("FormatJSON: %v", err)
	}
	if strings.Contains(detail, OtherToolFact) || strings.Contains(jsonOutput, OtherToolFact) ||
		!strings.Contains(detail, "changed.txt") || !strings.Contains(jsonOutput, `"target_path": "changed.txt"`) {
		t.Fatalf("recorded Codex mapper output was not rendered through status's human and JSON surfaces:\n%s\n%s", detail, jsonOutput)
	}
}

func TestY1axCodexFileChangesDoNotCreateRepeatedTargetObservation(t *testing.T) {
	workdir := t.TempDir()
	data := y1axCodexFileChangeGoldenToolData(t)
	var events strings.Builder
	for i, target := range []string{"changed-1.txt", "changed-2.txt", "changed-3.txt"} {
		if err := os.WriteFile(filepath.Join(workdir, target), []byte("fixture\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		toolData := cloneToolTargetData(t, data)
		input := toolData["input"].(map[string]interface{})
		suffix := strconv.Itoa(i + 1)
		input["tool_use_id"] = "tu_y1ax_file_change_" + suffix
		input["tool_input"].(map[string]interface{})["file_path"] = target
		events.WriteString(eventLine("eng_y1ax_file_change_target", "tool_use_pre", "2026-12-12T00:00:0"+suffix+"Z", toolData))
	}
	report := queryWithWorkdir(t, "eng_y1ax_file_change_target", workdir, events.String())
	if got := report.Snapshots[0].RepeatedToolTargets; len(got) != 0 {
		t.Fatalf("RepeatedToolTargets for distinct Codex file changes = %+v, want none", got)
	}
}

func y1axGeminiGoldenToolData(t *testing.T) map[string]interface{} {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "gemini-tool-use-pre.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var event struct {
		Data map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(raw, &event); err != nil {
		t.Fatal(err)
	}
	if event.Data == nil {
		t.Fatal("golden Gemini mapper fixture has no data")
	}
	return event.Data
}

func y1axCodexFileChangeGoldenToolData(t *testing.T) map[string]interface{} {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "codex-file-change-tool-use-pre.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var event struct {
		Data map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(raw, &event); err != nil {
		t.Fatal(err)
	}
	if event.Data == nil {
		t.Fatal("golden Codex file_change mapper fixture has no data")
	}
	return event.Data
}

func y1axCloneToolData(t *testing.T, data map[string]interface{}) map[string]interface{} {
	t.Helper()
	copy := make(map[string]interface{}, len(data))
	for key, value := range data {
		switch value := value.(type) {
		case map[string]interface{}:
			nested := make(map[string]interface{}, len(value))
			for nestedKey, nestedValue := range value {
				nested[nestedKey] = nestedValue
			}
			copy[key] = nested
		default:
			copy[key] = value
		}
	}
	return copy
}
