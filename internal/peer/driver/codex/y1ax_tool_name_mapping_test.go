package codex

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

func TestY1axCodexRecordedCommandWireMapping(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "codex-exec-command-probe.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	m := newTelemetryMapper("eng_y1ax_command", t.TempDir())
	var emissions []provstream.Emission
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		result := m.Map(line)
		if result.PairOpened || result.PairClosed {
			emissions = append(emissions, result.Emissions...)
		}
	}
	if len(emissions) != 2 || emissions[0].Type != pevent.ToolUsePre || emissions[1].Type != pevent.ToolUsePost {
		t.Fatalf("recorded command emissions = %+v, want one paired pre/post", emissions)
	}
	if info, _ := emissions[0].Data["tool_info"].(map[string]interface{}); info["synthesized"] == true {
		t.Fatalf("recorded command pre was synthesized from completion instead of mapped at item.started: %#v", emissions[0].Data)
	}
	for _, emission := range emissions {
		summary, ok := emission.Data["command_summary"].(map[string]interface{})
		if !ok || summary["binary"] != "ls" || summary["argc"] != 0 {
			t.Fatalf("%s command_summary = %#v, want ls argc=0", emission.Type, emission.Data["command_summary"])
		}
	}
}

func TestY1axCodexRecordedFileChangeWireMapping(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "codex-exec-file-change-probe.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	m := newTelemetryMapper("eng_y1ax_file_change", t.TempDir())
	result := m.Map(bytes.TrimSpace(raw))
	if !result.PairClosed || len(result.Emissions) != 2 ||
		result.Emissions[0].Type != pevent.ToolUsePre || result.Emissions[1].Type != pevent.ToolUsePost {
		t.Fatalf("recorded file_change result = %+v, want synthesized pre and post", result)
	}
	pre := result.Emissions[0]
	if info, _ := pre.Data["tool_info"].(map[string]interface{}); info["synthesized"] != true {
		t.Fatalf("file_change pre must be synthesized from the recorded completion: %#v", pre.Data)
	}
	for _, emission := range result.Emissions {
		input := y1axCodexToolInput(t, emission)
		if input["file_path"] != "/workspace/fixture/changed.txt" {
			t.Fatalf("%s file_change path = %#v, want the captured changes[0].path", emission.Type, input["file_path"])
		}
		if _, hasCommand := input["command"]; hasCommand {
			t.Fatalf("%s invented a command for file_change: %#v", emission.Type, input)
		}
		if _, hasSummary := emission.Data["command_summary"]; hasSummary {
			t.Fatalf("%s invented a command summary for file_change: %#v", emission.Type, emission.Data)
		}
	}

	normalized := cloneY1axCodexData(t, pre.Data)
	normalizeY1axCodexFileChange(t, normalized)
	fixture, err := os.ReadFile(filepath.Join("..", "..", "status", "testdata", "codex-file-change-tool-use-pre.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Data map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(fixture, &golden); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(normalized, golden.Data) {
		t.Fatalf("normalized file_change mapper output = %#v, want shared status golden %#v", normalized, golden.Data)
	}
}

func y1axCodexToolInput(t *testing.T, emission provstream.Emission) map[string]interface{} {
	t.Helper()
	input, ok := emission.Data["input"].(map[string]interface{})
	if !ok {
		t.Fatalf("%s input = %#v, want map", emission.Type, emission.Data["input"])
	}
	toolInput, ok := input["tool_input"].(map[string]interface{})
	if !ok {
		t.Fatalf("%s input.tool_input = %#v, want map", emission.Type, input["tool_input"])
	}
	return toolInput
}

func cloneY1axCodexData(t *testing.T, data map[string]interface{}) map[string]interface{} {
	t.Helper()
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var copy map[string]interface{}
	if err := json.Unmarshal(encoded, &copy); err != nil {
		t.Fatal(err)
	}
	return copy
}

func normalizeY1axCodexFileChange(t *testing.T, data map[string]interface{}) {
	t.Helper()
	input, ok := data["input"].(map[string]interface{})
	if !ok {
		t.Fatalf("file_change data.input = %#v, want map", data["input"])
	}
	input["tool_use_id"] = "tool-use-fixture"
	toolInput, ok := input["tool_input"].(map[string]interface{})
	if !ok {
		t.Fatalf("file_change input.tool_input = %#v, want map", input["tool_input"])
	}
	toolInput["file_path"] = "changed.txt"
}
