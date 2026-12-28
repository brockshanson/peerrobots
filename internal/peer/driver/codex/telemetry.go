package codex

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"unicode/utf8"

	"github.com/peerrobots/peerrobots/internal/peer/toolsummary"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

type telemetryMapper struct {
	engagementID string
	blobRoot     string
	pending      map[string]pendingTool
	// msgSeq is the 1-based observed-message sequence for
	// AgentMessageObserved — scoped to this mapper instance, i.e. one
	// turn.
	msgSeq   int
	turn     int
	threadMu sync.Mutex
	threadID string
}

type pendingTool struct {
	toolUseID string
	toolName  string
	command   string
}

func newTelemetryMapper(engagementID, blobRoot string) *telemetryMapper {
	return &telemetryMapper{
		engagementID: engagementID,
		blobRoot:     blobRoot,
		pending:      map[string]pendingTool{},
		turn:         1,
	}
}

func (m *telemetryMapper) setTurn(turn int) {
	if turn > 0 {
		m.turn = turn
	}
}

func (m *telemetryMapper) observedThreadID() string {
	m.threadMu.Lock()
	defer m.threadMu.Unlock()
	return m.threadID
}

func (m *telemetryMapper) setObservedThreadID(id string) {
	m.threadMu.Lock()
	m.threadID = id
	m.threadMu.Unlock()
}

func (m *telemetryMapper) mintToolUseID(itemID string) string {
	return fmt.Sprintf("codex:%s:%s", m.engagementID, itemID)
}

type codexItem struct {
	ID               string          `json:"id"`
	Type             string          `json:"type"`
	Text             string          `json:"text"`
	Command          string          `json:"command"`
	Changes          []codexChange   `json:"changes"`
	AggregatedOutput *string         `json:"aggregated_output"`
	Output           *string         `json:"output"`
	ExitCode         json.RawMessage `json:"exit_code"`
}

type codexChange struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

type codexHead struct {
	Type string    `json:"type"`
	Item codexItem `json:"item"`
}

// Map implements provstream.Mapper. One line in, zero-or-more emissions
// out, plus the coverage classification for that line (P3: every line is
// counted somewhere, never silently dropped).
func (m *telemetryMapper) Map(line []byte) provstream.MapResult {
	var head codexHead
	if err := json.Unmarshal(line, &head); err != nil {
		return provstream.MapResult{Kind: provstream.MatchUnparseable}
	}

	switch head.Type {
	case "item.started":
		if !isObservedToolItem(head.Item.Type) {
			return provstream.MapResult{Kind: provstream.MatchSkipped, TypeKey: "item.started." + head.Item.Type}
		}
		toolUseID := m.mintToolUseID(head.Item.ID)
		toolName := itemToolName(head.Item)
		m.pending[head.Item.ID] = pendingTool{toolUseID: toolUseID, toolName: toolName, command: head.Item.Command}
		return provstream.MapResult{
			Kind:       provstream.MatchOK,
			PairOpened: true,
			Emissions: []provstream.Emission{{
				Type: pevent.ToolUsePre,
				Data: toolUsePreData(toolUseID, toolName, head.Item, false),
			}},
		}

	case "item.completed":
		switch head.Item.Type {
		case "command_execution", "file_change":
			return m.mapToolCompleted(head.Item)
		case "agent_message":
			if head.Item.Text == "" {
				return provstream.MapResult{Kind: provstream.MatchSkipped, TypeKey: "item.completed.agent_message.empty"}
			}
			m.msgSeq++
			return provstream.MapResult{
				Kind: provstream.MatchOK,
				Emissions: []provstream.Emission{{
					Type: pevent.AgentMessageObserved,
					Data: map[string]interface{}{
						"sequence":     m.msgSeq,
						"bytes":        len(head.Item.Text),
						"sha256":       m.archiveMessage(head.Item.Text),
						"content_type": "text",
					},
				}},
			}
		default:
			return provstream.MapResult{Kind: provstream.MatchUnmatched, TypeKey: "item.completed." + head.Item.Type}
		}

	case "thread.started":
		var e struct {
			ThreadID string `json:"thread_id"`
		}
		if json.Unmarshal(line, &e) == nil && e.ThreadID != "" {
			m.setObservedThreadID(e.ThreadID)
		}
		return provstream.MapResult{Kind: provstream.MatchSkipped, TypeKey: head.Type}

	case "turn.started":
		return provstream.MapResult{Kind: provstream.MatchSkipped, TypeKey: head.Type}

	case "turn.completed":
		return m.mapTurnCompleted(line)

	default:
		return provstream.MapResult{Kind: provstream.MatchUnmatched, TypeKey: head.Type}
	}
}

func (m *telemetryMapper) mapTurnCompleted(line []byte) provstream.MapResult {
	var e struct {
		Usage struct {
			InputTokens           *int64 `json:"input_tokens"`
			CachedInputTokens     *int64 `json:"cached_input_tokens"`
			OutputTokens          *int64 `json:"output_tokens"`
			ReasoningOutputTokens *int64 `json:"reasoning_output_tokens"`
		} `json:"usage"`
	}
	_ = json.Unmarshal(line, &e)
	return provstream.MapResult{
		Kind: provstream.MatchOK,
		Emissions: []provstream.Emission{{
			Type:    pevent.TurnUsageObserved,
			Data:    map[string]interface{}{"turn": m.turn, "source": "turn_completed"},
			Metrics: turnUsageMetrics(e.Usage.InputTokens, e.Usage.OutputTokens, e.Usage.ReasoningOutputTokens, e.Usage.CachedInputTokens),
		}},
	}
}

func turnUsageMetrics(input, output, thinking, cacheRead *int64) map[string]interface{} {
	m := map[string]interface{}{}
	if input != nil {
		m["tokens_in"] = *input
	}
	if output != nil {
		m["tokens_out"] = *output
	}
	if thinking != nil {
		m["thinking_tokens"] = *thinking
	}
	if cacheRead != nil {
		m["cache_read_tokens"] = *cacheRead
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

func (m *telemetryMapper) mapToolCompleted(item codexItem) provstream.MapResult {
	pre, hadPre := m.pending[item.ID]
	if item.Command == "" && hadPre {
		item.Command = pre.command
	}
	delete(m.pending, item.ID)
	toolUseID := pre.toolUseID
	if !hadPre {
		toolUseID = m.mintToolUseID(item.ID)
	}

	var emissions []provstream.Emission
	toolName := itemToolName(item)
	if !hadPre {
		emissions = append(emissions, provstream.Emission{
			Type: pevent.ToolUsePre,
			Data: toolUsePreData(toolUseID, toolName, item, true),
		})
	}

	output, sourceField := "", "aggregated_output"
	switch {
	case item.AggregatedOutput != nil:
		output = *item.AggregatedOutput
		sourceField = "aggregated_output"
	case item.Output != nil:
		output = *item.Output
		sourceField = "output"
	}

	emissions = append(emissions, provstream.Emission{
		Type: pevent.ToolUsePost,
		Data: map[string]interface{}{
			"input":     toolInput(toolUseID, toolName, item),
			"tool_info": map[string]interface{}{"tool_name": toolName, "stage": "post"},
			"output":    m.outputPointer(output, sourceField),
			"exit_code": item.ExitCode,
		},
	})
	if summary := itemCommandSummary(item); summary != nil {
		emissions[len(emissions)-1].Data["command_summary"] = summary
	}

	return provstream.MapResult{
		Kind:       provstream.MatchOK,
		PairClosed: true,
		Emissions:  emissions,
	}
}

func (m *telemetryMapper) archiveMessage(text string) string {
	if ref, err := blob.Write(m.blobRoot, []byte(text)); err == nil {
		return ref.SHA256
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func (m *telemetryMapper) outputPointer(output, sourceField string) map[string]interface{} {
	preview := truncateUTF8(output, 512)
	ref, err := blob.Write(m.blobRoot, []byte(output))
	if err != nil {
		return map[string]interface{}{
			"bytes":        len(output),
			"preview":      preview,
			"source_field": sourceField,
			"blob_error":   err.Error(),
		}
	}
	return map[string]interface{}{
		"bytes":        ref.Bytes,
		"sha256":       ref.SHA256,
		"blob_path":    ref.Path,
		"preview":      preview,
		"source_field": sourceField,
	}
}

func toolInput(toolUseID, toolName string, item codexItem) map[string]interface{} {
	input := map[string]interface{}{}
	switch item.Type {
	case "command_execution":
		input["command"] = item.Command
	case "file_change":
		if len(item.Changes) == 1 && item.Changes[0].Path != "" {
			input["file_path"] = item.Changes[0].Path
		}
	}
	return map[string]interface{}{
		"tool_name":   toolName,
		"tool_input":  input,
		"tool_use_id": toolUseID,
	}
}

func toolUsePreData(toolUseID, toolName string, item codexItem, synthesized bool) map[string]interface{} {
	toolInfo := map[string]interface{}{"tool_name": toolName, "stage": "pre"}
	if synthesized {
		toolInfo["synthesized"] = true
	}
	data := map[string]interface{}{
		"input":     toolInput(toolUseID, toolName, item),
		"tool_info": toolInfo,
	}
	if summary := itemCommandSummary(item); summary != nil {
		data["command_summary"] = summary
	}
	return data
}

func isObservedToolItem(itemType string) bool {
	switch itemType {
	case "command_execution":
		return true
	default:
		return false
	}
}

func itemToolName(item codexItem) string {
	if item.Type == "file_change" {
		return "file_change"
	}
	return commandName(item.Command)
}

func itemCommandSummary(item codexItem) map[string]interface{} {
	if item.Type != "command_execution" {
		return nil
	}
	return commandSummary(item.Command)
}

func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	b := s[:n]
	for len(b) > 0 && !utf8.ValidString(b) {
		b = b[:len(b)-1]
	}
	return b
}

func commandSummary(command string) map[string]interface{} {
	binary, argc := toolsummary.Parse(command)
	out := map[string]interface{}{"binary": binary}
	if argc != nil {
		out["argc"] = *argc
	}
	return out
}

func commandName(command string) string {
	binary, _ := toolsummary.Parse(command)
	return binary
}
