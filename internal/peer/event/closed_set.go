package event

import (
	"encoding/json"
	"github.com/peerrobots/peerrobots/internal/peer/toolsummary"
	"unicode/utf8"
)

// evidenceData records classification loss in the same original event/atomic
// append. Keys and values here are UNTRUSTED evidence, never status fields.
// Vocabulary misses differ from malformed fields. Unknown command syntax is
// counted before Parse's deliberately lossy `other` collapse. Raw commands
// already belong to input.tool_input.command; no new event recursively emits.
func evidenceData(kind string, data map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(data)+2)
	for k, v := range data {
		out[k] = v
	}
	delete(out, "closed_set_misses")
	delete(out, "closed_set_invalid")
	delete(out, "closed_set_miss_counts")
	delete(out, "closed_set_miss_keys_lost")
	misses := map[string]map[string]int{}
	invalid := map[string]int{}
	miss := func(field, value string) {
		if misses[field] == nil {
			misses[field] = map[string]int{}
		}
		misses[field][value]++
	}
	switch EventType(kind) {
	case EngagementStarted, EngagementCaptured, EngagementFailed, WorkflowLaunchEnriched, WorkflowTerminated, TelemetrySilent, StallWarning, LeaseRenewed, LeaseStateChanged, ToolUsePre, ToolUsePost, AgentResponse, AgentMessageObserved, "engagement_nudged", "engagement_retired", "panel_start", "panel_complete":
	default:
		miss("event_type", kind)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return out
	}
	var d struct {
		ToolInfo struct {
			Name string `json:"tool_name"`
		} `json:"tool_info"`
		Input struct {
			ToolInput struct {
				Command *string `json:"command"`
			} `json:"tool_input"`
		} `json:"input"`
		Observation string          `json:"observation"`
		ExitCode    json.RawMessage `json:"exit_code"`
		Summary     json.RawMessage `json:"command_summary"`
	}
	if json.Unmarshal(raw, &d) != nil {
		invalid["data"]++
		if len(misses) > 0 {
			out["closed_set_misses"] = misses
		}
		out["closed_set_invalid"] = invalid
		return out
	}
	switch EventType(kind) {
	case ToolUsePre, ToolUsePost:
		if !validToolName(d.ToolInfo.Name) {
			invalid["tool_info.tool_name"]++
		}
		if d.Input.ToolInput.Command != nil {
			command := *d.Input.ToolInput.Command
			b, _ := toolsummary.Parse(command)
			if b == "other" {
				miss("command", command)
			}
		}
		if len(d.Summary) > 0 && string(d.Summary) != "null" {
			var summary struct {
				Binary string `json:"binary"`
				Argc   *int   `json:"argc"`
			}
			if json.Unmarshal(d.Summary, &summary) != nil || summary.Binary == "" {
				invalid["command_summary"]++
			} else if _, _, ok := toolsummary.Admit(summary.Binary, summary.Argc); !ok {
				// Reuse the same vocabulary with a valid count to distinguish a
				// binary miss from malformed count evidence for a known binary.
				zero := 0
				_, _, known := toolsummary.Admit(summary.Binary, &zero)
				if known || summary.Binary == "other" {
					invalid["command_summary"]++
				} else {
					miss("command_summary.binary", summary.Binary)
				}
			}
		}
		if len(d.ExitCode) > 0 && string(d.ExitCode) != "null" {
			var n int
			if json.Unmarshal(d.ExitCode, &n) != nil || n < 0 || n > 255 {
				invalid["exit_code"]++
			}
		}
	case TelemetrySilent, StallWarning:
		if d.Observation != "" && d.Observation != "no_decoded_event_no_raw_output" && d.Observation != "no_decoded_event_raw_output_present" {
			miss("observation", d.Observation)
		}
	}
	if len(misses) > 0 {
		out["closed_set_misses"] = misses
	}
	if len(invalid) > 0 {
		out["closed_set_invalid"] = invalid
	}
	return out
}
func validToolName(s string) bool {
	if len(s) > 64 || !utf8.ValidString(s) {
		return false
	}
	for _, c := range []byte(s) {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func missCounts(data map[string]interface{}) map[string]int {
	out := map[string]int{}
	if ms, ok := data["closed_set_misses"].(map[string]map[string]int); ok {
		for field, values := range ms {
			for _, n := range values {
				out[field] += n
			}
		}
	}
	return out
}
