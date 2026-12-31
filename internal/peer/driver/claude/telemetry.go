package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

type telemetryMapper struct {
	pending      map[string]map[string]interface{}
	usageSeen    map[string]map[string]int64
	emittedUsage map[string]int64
	turn         int
	seq          int
	blobRoot     string
}

func newTelemetryMapper(blobRoot string) *telemetryMapper {
	return &telemetryMapper{
		pending:      map[string]map[string]interface{}{},
		usageSeen:    map[string]map[string]int64{},
		emittedUsage: map[string]int64{},
		turn:         1,
		blobRoot:     blobRoot,
	}
}

func (m *telemetryMapper) setTurn(turn int) {
	if turn > 0 {
		m.turn = turn
	}
}

func (m *telemetryMapper) archiveMessage(text string) string {
	if ref, err := blob.Write(m.blobRoot, []byte(text)); err == nil {
		return ref.SHA256
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

type telemetryBlock struct {
	Type      string                 `json:"type"`
	ID        string                 `json:"id"`
	Name      string                 `json:"name"`
	Text      string                 `json:"text"`
	Input     map[string]interface{} `json:"input"`
	ToolUseID string                 `json:"tool_use_id"`
	Content   json.RawMessage        `json:"content"`
	IsError   bool                   `json:"is_error"`
}

type telemetryUsage struct {
	Input      *int64 `json:"input_tokens"`
	Output     *int64 `json:"output_tokens"`
	CacheRead  *int64 `json:"cache_read_input_tokens"`
	CacheWrite *int64 `json:"cache_creation_input_tokens"`
}

func usageValues(usage *telemetryUsage) map[string]int64 {
	if usage == nil {
		return nil
	}
	values := map[string]int64{}
	for _, field := range []struct {
		name  string
		value *int64
	}{
		{"tokens_in", usage.Input},
		{"tokens_out", usage.Output},
		{"cache_read_tokens", usage.CacheRead},
		{"cache_write_tokens", usage.CacheWrite},
	} {
		if field.value != nil {
			values[field.name] = *field.value
		}
	}
	return values
}

func usageIncrease(previous, current map[string]int64) map[string]int64 {
	increase := map[string]int64{}
	for name, value := range current {
		prior, seen := previous[name]
		switch {
		case !seen:
			increase[name] = value
		case value > prior:
			increase[name] = value - prior
		}
	}
	if len(increase) == 0 {
		return nil
	}
	return increase
}

func addUsage(values, totals map[string]int64) {
	for name, value := range values {
		totals[name] += value
	}
}

func retainLatestUsage(previous, current map[string]int64) map[string]int64 {
	next := map[string]int64{}
	for name, value := range previous {
		next[name] = value
	}
	for name, value := range current {
		if prior, seen := next[name]; !seen || value > prior {
			next[name] = value
		}
	}
	return next
}

func metricSnapshot(values map[string]int64) map[string]interface{} {
	if len(values) == 0 {
		return nil
	}
	metrics := make(map[string]interface{}, len(values))
	for name, value := range values {
		metrics[name] = value
	}
	return metrics
}

func (m *telemetryMapper) messageUsageSnapshot(messageID string, usage *telemetryUsage) map[string]interface{} {
	current := usageValues(usage)
	if len(current) == 0 {
		return nil
	}
	increase := current
	if messageID == "" {
		addUsage(increase, m.emittedUsage)
		return metricSnapshot(m.emittedUsage)
	}
	increase = usageIncrease(m.usageSeen[messageID], current)
	m.usageSeen[messageID] = retainLatestUsage(m.usageSeen[messageID], current)
	if len(increase) == 0 {
		return nil
	}
	addUsage(increase, m.emittedUsage)
	return metricSnapshot(m.emittedUsage)
}

func (m *telemetryMapper) Map(line []byte) provstream.MapResult {
	var rec struct {
		Type    string          `json:"type"`
		Subtype string          `json:"subtype"`
		Parent  json.RawMessage `json:"parent_tool_use_id"`
		Usage   *telemetryUsage `json:"usage"`
		Message *struct {
			ID      string           `json:"id"`
			Usage   *telemetryUsage  `json:"usage"`
			Content []telemetryBlock `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &rec) != nil || rec.Type == "" {
		return provstream.MapResult{Kind: provstream.MatchUnparseable}
	}
	// Nested/subagent messages are not attributed to this engagement's own
	// tool roster. Unknown control records and thinking never become prose.
	if len(rec.Parent) > 0 && string(rec.Parent) != "null" {
		return provstream.MapResult{Kind: provstream.MatchSkipped, TypeKey: "nested"}
	}
	switch rec.Type {
	case "system", "stream_event":
		return provstream.MapResult{Kind: provstream.MatchSkipped, TypeKey: rec.Type}
	case "result":
		metrics := metricSnapshot(usageValues(rec.Usage))
		if metrics == nil {
			return provstream.MapResult{Kind: provstream.MatchSkipped, TypeKey: rec.Type}
		}
		return provstream.MapResult{Kind: provstream.MatchOK, Emissions: []provstream.Emission{{
			Type:    pevent.TurnUsageObserved,
			Data:    map[string]interface{}{"turn": m.turn, "source": "turn_completed"},
			Metrics: metrics,
		}}}
	case "assistant", "user":
		if rec.Message == nil {
			return provstream.MapResult{Kind: provstream.MatchUnparseable}
		}
	default:
		return provstream.MapResult{Kind: provstream.MatchUnmatched, TypeKey: rec.Type}
	}
	out := provstream.MapResult{Kind: provstream.MatchSkipped, TypeKey: rec.Type}
	metrics := m.messageUsageSnapshot(rec.Message.ID, rec.Message.Usage)
	var text strings.Builder
	for _, b := range rec.Message.Content {
		switch {
		case rec.Type == "assistant" && b.Type == "text":
			text.WriteString(b.Text)
		case rec.Type == "assistant" && b.Type == "tool_use":
			if b.ID == "" || b.Input == nil || (b.Name != "Read" && b.Name != "Glob" && b.Name != "Grep") {
				continue
			}
			if _, exists := m.pending[b.ID]; exists {
				continue
			}
			input := map[string]interface{}{"tool_name": b.Name, "tool_use_id": b.ID, "tool_input": b.Input}
			m.pending[b.ID] = input
			out.PairOpened = true
			out.PairsOpened++
			emission := provstream.Emission{Type: pevent.ToolUsePre, Data: map[string]interface{}{"input": input, "tool_info": map[string]interface{}{"tool_name": b.Name, "stage": "pre"}}}
			out.Emissions = append(out.Emissions, emission)
		case rec.Type == "user" && b.Type == "tool_result":
			input, exists := m.pending[b.ToolUseID]
			if !exists {
				continue
			}
			delete(m.pending, b.ToolUseID)
			sum := sha256.Sum256(b.Content)
			out.PairClosed = true
			out.PairsClosed++
			emission := provstream.Emission{Type: pevent.ToolUsePost, Data: map[string]interface{}{"input": input, "tool_info": map[string]interface{}{"tool_name": input["tool_name"], "stage": "post"}, "output": map[string]interface{}{"bytes": len(b.Content), "sha256": hex.EncodeToString(sum[:]), "is_error": b.IsError}}}
			out.Emissions = append(out.Emissions, emission)
		}
	}
	if text.Len() > 0 {
		m.seq++
		emission := provstream.Emission{Type: pevent.AgentMessageObserved, Data: map[string]interface{}{"sequence": m.seq, "bytes": text.Len(), "sha256": m.archiveMessage(text.String()), "content_type": "text"}}
		out.Emissions = append(out.Emissions, emission)
	}
	if metrics != nil {
		out.Emissions = append(out.Emissions, provstream.Emission{
			Type:    pevent.TurnUsageObserved,
			Data:    map[string]interface{}{"turn": m.turn, "source": "stream"},
			Metrics: metrics,
		})
	}
	if len(out.Emissions) > 0 {
		out.Kind = provstream.MatchOK
	}
	return out
}

func tellOutput(e *driver.Engagement, stdout []byte) {
	if e.CommandOutput == nil {
		return
	}
	var records []json.RawMessage
	_ = json.Unmarshal(stdout, &records)
	commands := map[string]bool{}
	for _, raw := range records {
		var rec struct {
			Message struct {
				Content []telemetryBlock `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(raw, &rec) != nil {
			continue
		}
		for _, b := range rec.Message.Content {
			if b.Type == "tool_use" && b.Name == "Bash" {
				commands[b.ID] = true
			}
			if b.Type == "tool_result" && commands[b.ToolUseID] {
				e.CommandOutput(resultText(b.Content))
			}
		}
	}
}

func resultText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts)
	for _, part := range parts {
		text += part.Text + "\n"
	}
	return text
}
