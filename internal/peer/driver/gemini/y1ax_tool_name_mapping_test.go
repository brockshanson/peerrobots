package gemini

import (
	"bytes"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

func TestY1axGeminiRecognizedToolWireMapping(t *testing.T) {
	t.Run("captured denied read_file establishes the Path parameter key", func(t *testing.T) {
		lines := bytes.Split(bytes.TrimSpace(readFixture(t, "agy-denied-read-git-1.5.25.jsonl")), []byte("\n"))
		if len(lines) == 0 {
			t.Fatal("captured denied read_file fixture has no frames")
		}
		frame, ok := decodeStreamFrame(lines[0])
		if !ok || frame.StepUpdate == nil || frame.StepUpdate.State != "ERROR" {
			t.Fatalf("first denied read_file frame = %+v, want a decoded ERROR frame", frame)
		}
		if got := toolTargetPath(frame.StepUpdate.ToolName, frame.StepUpdate.ToolInfo); got != "/work/wt/.git" {
			t.Fatalf("captured read_file target = %q, want Path from the agy frame", got)
		}
	})

	t.Run("captured write_to_file retains TargetFile across its pair", func(t *testing.T) {
		m := newTelemetryMapper(t.TempDir())
		var emissions []provstream.Emission
		for _, line := range bytesSplitLines(readFixture(t, "agy-tool-probe.jsonl")) {
			result := m.Map(line)
			for _, emission := range result.Emissions {
				if emission.Type == pevent.ToolUsePre || emission.Type == pevent.ToolUsePost {
					emissions = append(emissions, emission)
				}
			}
		}
		if len(emissions) != 2 || emissions[0].Type != pevent.ToolUsePre || emissions[1].Type != pevent.ToolUsePost {
			t.Fatalf("captured tool emissions = %+v, want one paired pre/post", emissions)
		}
		for _, emission := range emissions {
			input := y1axGeminiToolInput(t, emission)
			if input["file_path"] != "/Users/agent/.gemini/antigravity-cli/scratch/probe-note.txt" {
				t.Fatalf("%s input.file_path = %#v, want recorded TargetFile", emission.Type, input["file_path"])
			}
			if _, hasSummary := emission.Data["command_summary"]; hasSummary {
				t.Fatalf("%s invented a command summary for write_to_file: %#v", emission.Type, emission.Data)
			}
		}
	})

	t.Run("complete DONE fields override while ACTIVE fills omissions", func(t *testing.T) {
		m := newTelemetryMapper(t.TempDir())
		emissions := mapGeminiTool(t, m,
			`{"event":"step_update","step_update":{"conversation_id":"conv-write","step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"write_to_file","tool_info":{"parameters":{"Mode":"append","Keep":"from-active"}}}}`,
			`{"event":"step_update","step_update":{"conversation_id":"conv-write","step_index":2,"state":"DONE","step_type":"tool","tool_name":"write_to_file","tool_info":{"parameters":{"TargetFile":"README.md","Mode":"overwrite"}}}}`,
		)
		post := y1axGeminiToolInput(t, emissions[1])
		parameters, ok := post["parameters"].(map[string]interface{})
		if !ok || parameters["TargetFile"] != "README.md" || parameters["Mode"] != "overwrite" || parameters["Keep"] != "from-active" {
			t.Fatalf("DONE and ACTIVE parameters were not merged: %#v", post["parameters"])
		}
		if post["file_path"] != "README.md" {
			t.Fatalf("post file_path = %#v, want README.md from complete DONE frame", post["file_path"])
		}
	})
}

func mapGeminiTool(t *testing.T, m *telemetryMapper, lines ...string) []provstream.Emission {
	t.Helper()
	var emissions []provstream.Emission
	for i, line := range lines {
		result := m.Map([]byte(line))
		if i == 0 && !result.PairOpened {
			t.Fatal("ACTIVE tool frame did not open a pair")
		}
		if i == len(lines)-1 && !result.PairClosed {
			t.Fatal("DONE tool frame did not close the ACTIVE pair")
		}
		emissions = append(emissions, result.Emissions...)
	}
	if len(emissions) != 2 || emissions[0].Type != pevent.ToolUsePre || emissions[1].Type != pevent.ToolUsePost {
		t.Fatalf("tool emissions = %+v, want one paired pre/post", emissions)
	}
	return emissions
}

func y1axGeminiToolInput(t *testing.T, emission provstream.Emission) map[string]interface{} {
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
