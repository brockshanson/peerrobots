package codex

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestWaveICodexCommandCapture(t *testing.T) {
	raw, err := os.ReadFile("testdata/codex-exec-command-probe.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	m := newTelemetryMapper("eng_fixture", t.TempDir())
	pre, post := 0, 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		r := m.Map([]byte(line))
		for _, e := range r.Emissions {
			if e.Type != "tool_use_pre" && e.Type != "tool_use_post" {
				continue
			}
			info := e.Data["tool_info"].(map[string]interface{})
			summary := e.Data["command_summary"].(map[string]interface{})
			if info["tool_name"] != "ls" || summary["binary"] != "ls" || summary["argc"] != 0 {
				t.Fatalf("no useful captured command: %#v", e.Data)
			}
			if e.Type == "tool_use_pre" {
				pre++
			} else {
				post++
				var code int
				if err := json.Unmarshal(e.Data["exit_code"].(json.RawMessage), &code); err != nil || code != 0 || string(e.Data["exit_code"].(json.RawMessage)) != "0" {
					t.Fatalf("captured exit absent: %#v", e.Data)
				}
			}
		}
	}
	if pre != 1 || post != 1 {
		t.Fatalf("capture pairs=%d/%d", pre, post)
	}
}

func TestWaveICodexSummaryFallbackAndRawEvidence(t *testing.T) {
	m := newTelemetryMapper("eng_fixture", t.TempDir())
	m.Map([]byte(`{"type":"item.started","item":{"id":"x","type":"command_execution","command":"git status --short"}}`))
	r := m.Map([]byte(`{"type":"item.completed","item":{"id":"x","type":"command_execution","exit_code":23,"aggregated_output":"CANARY OUTPUT"}}`))
	if len(r.Emissions) != 1 {
		t.Fatal(r)
	}
	data := r.Emissions[0].Data
	summary := data["command_summary"].(map[string]interface{})
	if summary["binary"] != "git" || summary["argc"] != 2 {
		t.Fatalf("lost pre command: %#v", data)
	}
	if string(data["exit_code"].(json.RawMessage)) != "23" {
		t.Fatal("numeric evidence lost")
	}
	input := data["input"].(map[string]interface{})["tool_input"].(map[string]interface{})
	if input["command"] != "git status --short" {
		t.Fatal("raw evidence lost")
	}
	unsafe := m.Map([]byte(`{"type":"item.completed","item":{"id":"y","type":"command_execution","command":"rg x; CANARY","exit_code":"CANARY"}}`))
	for _, e := range unsafe.Emissions {
		s := e.Data["command_summary"].(map[string]interface{})
		if s["binary"] != "other" || s["argc"] != nil {
			t.Fatal("unsafe summary", s)
		}
	}
}
