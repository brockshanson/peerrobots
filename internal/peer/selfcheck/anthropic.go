package selfcheck

import "encoding/json"

type Anthropic struct{ Model string }

func (Anthropic) Path() string { return "/v1/messages" }

func (Anthropic) Read(raw []byte) (r Request, err error) {
	var body struct {
		Messages []struct{ Content json.RawMessage }
		Tools    []tool
	}
	err = json.Unmarshal(raw, &body)
	for _, message := range body.Messages {
		var parts []struct {
			Type    string
			Content json.RawMessage
		}
		if json.Unmarshal(message.Content, &parts) != nil {
			continue
		}
		for _, part := range parts {
			if part.Type == "tool_result" {
				r.Outputs = append(r.Outputs, string(part.Content))
			}
		}
	}
	r.Tools = toolNames(body.Tools)
	r.Aside = len(r.Tools) == 0
	return r, err
}

func (a Anthropic) Reply(call *Call, id string) []Event {
	block, delta, stop := map[string]any{"type": "text", "text": ""}, map[string]any{"type": "text_delta", "text": "done"}, "end_turn"
	if call != nil {
		text, _ := call.arguments()
		block = map[string]any{"type": "tool_use", "id": "toolu_" + id, "name": call.Tool, "input": map[string]any{}}
		delta, stop = map[string]any{"type": "input_json_delta", "partial_json": text}, "tool_use"
	}
	usage := map[string]int{"input_tokens": 1, "output_tokens": 1}
	event := func(kind string, more map[string]any) Event {
		more["type"] = kind
		return Event{kind, more}
	}
	return []Event{
		event("message_start", map[string]any{"message": map[string]any{"id": "msg", "type": "message", "role": "assistant", "model": a.Model, "content": []any{}, "usage": usage}}),
		event("content_block_start", map[string]any{"index": 0, "content_block": block}),
		event("content_block_delta", map[string]any{"index": 0, "delta": delta}),
		event("content_block_stop", map[string]any{"index": 0}),
		event("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop}, "usage": usage}),
		event("message_stop", map[string]any{}),
	}
}
