package gemini

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

type telemetryMapper struct {
	pending  map[int]pendingTool
	blobRoot string
	// observedInitModel is the first model agy announces at turn start. Map
	// runs in Tap's ordered drain goroutine, and the driver reads this only
	// after Tap.Close waits for that goroutine, so no additional locking is
	// needed.
	observedInitModel string
	msgSeq            int
}

type pendingTool struct {
	toolUseID string
	toolName  string
	params    map[string]interface{}
}

func newTelemetryMapper(blobRoot string) *telemetryMapper {
	return &telemetryMapper{pending: map[int]pendingTool{}, blobRoot: blobRoot}
}

func mintToolUseID(conversationID string, stepIndex int) string {
	return fmt.Sprintf("agy:%s:%d", conversationID, stepIndex)
}

type stepUpdate struct {
	ConversationID string                 `json:"conversation_id"`
	StepIndex      int                    `json:"step_index"`
	State          string                 `json:"state"`
	StepType       string                 `json:"step_type"`
	ToolName       string                 `json:"tool_name"`
	ToolInfo       map[string]interface{} `json:"tool_info"`
	TextDelta      string                 `json:"text_delta"`
	DurationSecs   *float64               `json:"duration_seconds"`
	Usage          *agyStepUsage          `json:"usage"`
}

type agyStepUsage struct {
	InputTokens     *int64 `json:"input_tokens"`
	OutputTokens    *int64 `json:"output_tokens"`
	ThinkingTokens  *int64 `json:"thinking_tokens"`
	CacheReadTokens *int64 `json:"cache_read_tokens"`
}

type initUpdate struct {
	Model string `json:"model"`
}

type streamFrame struct {
	Event      string      `json:"event"`
	Init       *initUpdate `json:"init"`
	StepUpdate *stepUpdate `json:"step_update"`
}

func decodeStreamFrame(line []byte) (streamFrame, bool) {
	var frame streamFrame
	if err := json.Unmarshal(line, &frame); err != nil {
		return streamFrame{}, false
	}
	return frame, true
}

// ResolveObservedInitModel returns agy's pre-completion observed model from a
// single stream-json init line. It returns "" for another event, malformed
// JSON, or an init record without model; callers must not substitute a
// requested model for that honest absence.
//
// The post-completion --log-file label remains the authoritative envelope
// identity source. This accessor gives the turn path an earlier, independent
// confirmation to compare against that label.
func ResolveObservedInitModel(line []byte) string {
	frame, ok := decodeStreamFrame(line)
	if !ok || frame.Event != "init" || frame.Init == nil {
		return ""
	}
	return frame.Init.Model
}

// ObservedInitModel returns the first non-empty init.model Map observed for
// this turn. It remains an additive observation: callers compare it with the
// post-completion log-file record rather than using it as envelope identity.
// Call only after the owning Tap has closed, when Map can no longer mutate it.
func (m *telemetryMapper) ObservedInitModel() string {
	if m == nil {
		return ""
	}
	return m.observedInitModel
}

// Map implements provstream.Mapper.
func (m *telemetryMapper) Map(line []byte) provstream.MapResult {
	frame, ok := decodeStreamFrame(line)
	if !ok {
		return provstream.MapResult{Kind: provstream.MatchUnparseable}
	}

	switch frame.Event {
	case "init":
		if m.observedInitModel == "" && frame.Init != nil && frame.Init.Model != "" {
			m.observedInitModel = frame.Init.Model
		}
		return provstream.MapResult{Kind: provstream.MatchSkipped, TypeKey: "init"}
	case "result":
		return provstream.MapResult{Kind: provstream.MatchSkipped, TypeKey: "result"}
	case "step_update":
		if frame.StepUpdate == nil {
			return provstream.MapResult{Kind: provstream.MatchUnparseable}
		}
		return m.mapStep(*frame.StepUpdate)
	default:
		return provstream.MapResult{Kind: provstream.MatchUnmatched, TypeKey: frame.Event}
	}
}

func (m *telemetryMapper) mapStep(s stepUpdate) provstream.MapResult {
	switch s.StepType {
	case "user_input", "checkpoint":
		return provstream.MapResult{Kind: provstream.MatchSkipped, TypeKey: s.StepType}
	case "unknown":
		return provstream.MapResult{Kind: provstream.MatchUnmatched, TypeKey: "unknown"}
	case "agent_response":
		if s.State != "DONE" {
			return provstream.MapResult{Kind: provstream.MatchSkipped, TypeKey: "agent_response." + s.State}
		}
		m.msgSeq++
		data := map[string]interface{}{
			"sequence":     m.msgSeq,
			"bytes":        len(s.TextDelta),
			"sha256":       m.archiveMessage(s.TextDelta),
			"content_type": "text",
		}
		em := provstream.Emission{Type: pevent.AgentMessageObserved, Data: data}
		if metrics := stepMetrics(s); metrics != nil {
			em.Metrics = metrics
		}
		return provstream.MapResult{Kind: provstream.MatchOK, Emissions: []provstream.Emission{em}}
	case "tool":
		return m.mapTool(s)
	default:
		return provstream.MapResult{Kind: provstream.MatchUnmatched, TypeKey: s.StepType}
	}
}

func (m *telemetryMapper) archiveMessage(text string) string {
	if ref, err := blob.Write(m.blobRoot, []byte(text)); err == nil {
		return ref.SHA256
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func (m *telemetryMapper) mapTool(s stepUpdate) provstream.MapResult {
	toolUseID := mintToolUseID(s.ConversationID, s.StepIndex)
	toolName := s.ToolName
	if toolName == "" {
		if name, ok := s.ToolInfo["name"].(string); ok {
			toolName = name
		}
	}
	switch s.State {
	case "ACTIVE":
		m.pending[s.StepIndex] = pendingTool{toolUseID: toolUseID, toolName: toolName, params: s.ToolInfo}
		return provstream.MapResult{
			Kind:       provstream.MatchOK,
			PairOpened: true,
			Emissions: []provstream.Emission{{
				Type: pevent.ToolUsePre,
				Data: toolUsePreData(toolUseID, toolName, s.ToolInfo, false),
			}},
		}
	case "DONE":
		pre, hadPre := m.pending[s.StepIndex]
		delete(m.pending, s.StepIndex)
		params := s.ToolInfo
		if hadPre {
			toolUseID = pre.toolUseID
			if toolName == "" {
				toolName = pre.toolName
			}
			params = mergeToolInfo(s.ToolInfo, pre.params)
		}
		var emissions []provstream.Emission
		if !hadPre {
			emissions = append(emissions, provstream.Emission{
				Type: pevent.ToolUsePre,
				Data: toolUsePreData(toolUseID, toolName, params, true),
			})
		}
		postData := map[string]interface{}{
			"input":     toolInput(toolUseID, toolName, params),
			"tool_info": map[string]interface{}{"tool_name": toolName, "stage": "post"},
			// agy's stream-json carries no tool OUTPUT payload at all
			// (measured) — bare {} would type-check but assert an empty
			// result. This marker is schema-valid (tool_use_post_data.output
			// is `{"type":"object"}`) and honest about the provider gap
			// instead.
			"output": map[string]interface{}{
				"available": false,
				"reason":    "agy stream-json carries no tool output payload (agy 1.1.12, measured 2026-08-12)",
			},
		}
		postEm := provstream.Emission{Type: pevent.ToolUsePost, Data: postData}
		if metrics := stepMetrics(s); metrics != nil {
			postEm.Metrics = metrics
		}
		emissions = append(emissions, postEm)
		return provstream.MapResult{Kind: provstream.MatchOK, PairClosed: true, Emissions: emissions}
	default:
		return provstream.MapResult{Kind: provstream.MatchUnmatched, TypeKey: "tool." + s.State}
	}
}

func toolInput(toolUseID, toolName string, params map[string]interface{}) map[string]interface{} {
	toolInput := make(map[string]interface{}, len(params)+1)
	for key, value := range params {
		toolInput[key] = value
	}
	if targetPath := toolTargetPath(toolName, params); targetPath != "" {
		toolInput["file_path"] = targetPath
	}
	return map[string]interface{}{
		"tool_name":   toolName,
		"tool_input":  toolInput,
		"tool_use_id": toolUseID,
	}
}

func toolUsePreData(toolUseID, toolName string, params map[string]interface{}, synthesized bool) map[string]interface{} {
	toolInfo := map[string]interface{}{"tool_name": toolName, "stage": "pre"}
	if synthesized {
		toolInfo["synthesized"] = true
	}
	data := map[string]interface{}{
		"input":     toolInput(toolUseID, toolName, params),
		"tool_info": toolInfo,
	}
	return data
}

func toolTargetPath(toolName string, params map[string]interface{}) string {
	switch toolName {
	case "read_file":
		return toolParameter(params, "Path", "path")
	case "write_to_file":
		return toolParameter(params, "TargetFile")
	default:
		return ""
	}
}

func toolParameter(params map[string]interface{}, names ...string) string {
	parameters, _ := params["parameters"].(map[string]interface{})
	for _, name := range names {
		if value, ok := parameters[name].(string); ok {
			return value
		}
	}
	return ""
}

func mergeToolInfo(done, active map[string]interface{}) map[string]interface{} {
	merged := make(map[string]interface{}, len(done)+len(active))
	for key, value := range active {
		merged[key] = value
	}

	activeParams, _ := active["parameters"].(map[string]interface{})
	doneParams, _ := done["parameters"].(map[string]interface{})
	if activeParams != nil || doneParams != nil {
		parameters := make(map[string]interface{}, len(activeParams)+len(doneParams))
		for key, value := range activeParams {
			parameters[key] = value
		}
		for key, value := range doneParams {
			parameters[key] = value
		}
		merged["parameters"] = parameters
	}
	for key, value := range done {
		if key != "parameters" {
			merged[key] = value
		}
	}
	return merged
}

func stepMetrics(s stepUpdate) map[string]interface{} {
	if s.DurationSecs == nil && s.Usage == nil {
		return nil
	}
	m := map[string]interface{}{}
	if s.DurationSecs != nil {
		m["latency_ms"] = int64(*s.DurationSecs * 1000)
	}
	if s.Usage != nil {
		if s.Usage.InputTokens != nil {
			m["tokens_in"] = *s.Usage.InputTokens
		}
		if s.Usage.OutputTokens != nil {
			m["tokens_out"] = *s.Usage.OutputTokens
		}
		if s.Usage.ThinkingTokens != nil {
			m["thinking_tokens"] = *s.Usage.ThinkingTokens
		}
		if s.Usage.CacheReadTokens != nil {
			m["cache_read_tokens"] = *s.Usage.CacheReadTokens
		}
	}
	return m
}
