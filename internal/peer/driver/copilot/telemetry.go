package copilot

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

type telemetryMapper struct {
	blobRoot string
	sequence int
	pending  map[string]string
	turn     int
}

func newTelemetryMapper(blobRoot string, turn int) *telemetryMapper {
	mapper := &telemetryMapper{blobRoot: blobRoot, pending: map[string]string{}, turn: 1}
	if turn > 0 {
		mapper.turn = turn
	}
	return mapper
}

func (m *telemetryMapper) Map(line []byte) provstream.MapResult {
	var frame struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(line, &frame) != nil {
		return provstream.MapResult{Kind: provstream.MatchUnparseable}
	}
	switch frame.Type {
	case "assistant.message":
		var data struct {
			Content string `json:"content"`
		}
		if json.Unmarshal(frame.Data, &data) != nil {
			return provstream.MapResult{Kind: provstream.MatchUnparseable}
		}
		m.sequence++
		return provstream.MapResult{Kind: provstream.MatchOK, Emissions: []provstream.Emission{{Type: pevent.AgentMessageObserved, Data: map[string]interface{}{
			"sequence": m.sequence, "bytes": len(data.Content), "sha256": m.archive(data.Content), "content_type": "text",
		}}}}
	case "tool.execution_start":
		var data struct {
			ToolCallID string                 `json:"toolCallId"`
			ToolName   string                 `json:"toolName"`
			Arguments  map[string]interface{} `json:"arguments"`
		}
		if json.Unmarshal(frame.Data, &data) != nil || data.ToolName == "" {
			return provstream.MapResult{Kind: provstream.MatchUnparseable}
		}
		m.pending[data.ToolCallID] = data.ToolName
		return provstream.MapResult{Kind: provstream.MatchOK, PairOpened: true, Emissions: []provstream.Emission{{Type: pevent.ToolUsePre, Data: map[string]interface{}{
			"input": data.Arguments, "tool_info": map[string]interface{}{"tool_name": data.ToolName, "stage": "pre"},
		}}}}
	case "tool.execution_complete":
		var data struct {
			ToolCallID string `json:"toolCallId"`
			Success    bool   `json:"success"`
		}
		if json.Unmarshal(frame.Data, &data) != nil {
			return provstream.MapResult{Kind: provstream.MatchUnparseable}
		}
		name, found := m.pending[data.ToolCallID]
		if !found {
			return provstream.MapResult{Kind: provstream.MatchUnmatched, TypeKey: frame.Type}
		}
		delete(m.pending, data.ToolCallID)
		return provstream.MapResult{Kind: provstream.MatchOK, PairClosed: true, Emissions: []provstream.Emission{{Type: pevent.ToolUsePost, Data: map[string]interface{}{
			"input": map[string]interface{}{}, "tool_info": map[string]interface{}{"tool_name": name, "stage": "post"}, "output": map[string]interface{}{"is_error": !data.Success},
		}}}}
	case "session.usage_checkpoint":
		var data struct {
			TotalNanoAIU         *int64 `json:"totalNanoAiu"`
			TotalPremiumRequests *int64 `json:"totalPremiumRequests"`
		}
		if json.Unmarshal(frame.Data, &data) != nil {
			return provstream.MapResult{Kind: provstream.MatchUnparseable}
		}
		metrics := map[string]interface{}{}
		if data.TotalNanoAIU != nil {
			if *data.TotalNanoAIU < 0 {
				return provstream.MapResult{Kind: provstream.MatchUnparseable}
			}
			metrics["nano_aiu"] = *data.TotalNanoAIU
		}
		if data.TotalPremiumRequests != nil {
			if *data.TotalPremiumRequests < 0 {
				return provstream.MapResult{Kind: provstream.MatchUnparseable}
			}
			metrics["premium_requests"] = *data.TotalPremiumRequests
		}
		if len(metrics) == 0 {
			return provstream.MapResult{Kind: provstream.MatchUnparseable}
		}
		return provstream.MapResult{Kind: provstream.MatchOK, Emissions: []provstream.Emission{{
			Type:    pevent.TurnUsageObserved,
			Data:    map[string]interface{}{"turn": m.turn, "source": "checkpoint"},
			Metrics: metrics,
		}}}
	case "assistant.message_delta", "model.call_final_result", "session.warning", "result", "session.start":
		return provstream.MapResult{Kind: provstream.MatchSkipped, TypeKey: frame.Type}
	default:
		return provstream.MapResult{Kind: provstream.MatchUnmatched, TypeKey: frame.Type}
	}
}

func (m *telemetryMapper) archive(text string) string {
	if ref, err := blob.Write(m.blobRoot, []byte(text)); err == nil {
		return ref.SHA256
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
