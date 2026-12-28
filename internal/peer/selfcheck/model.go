package selfcheck

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
)

const maxRequest = 32 << 20

type Call struct {
	Tool  string
	Input any
}

func (c Call) arguments() (text string, freeForm bool) {
	if text, ok := c.Input.(string); ok {
		return text, true
	}
	raw, _ := json.Marshal(c.Input)
	return string(raw), false
}

type Request struct {
	Outputs, Tools []string
	Aside          bool
}

type Format interface {
	Path() string
	Read(body []byte) (Request, error)
	Reply(call *Call, id string) []Event
}

type Event struct {
	Name string
	Data any
}

type Model struct {
	format Format

	mu      sync.Mutex
	calls   []Call
	started bool
	before  int
	outputs []string
	tools   []string
	visits  []string
}

func NewModel(format Format, calls ...Call) *Model { return &Model{format: format, calls: calls} }

func (m *Model) Script(calls ...Call) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls, m.started, m.outputs = calls, false, nil
}

func (m *Model) Outputs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.outputs)
}

func (m *Model) Earlier() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.before
}

func (m *Model) Tools() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.tools)
}

func (m *Model) UnknownTools(known ...string) []string {
	return slices.DeleteFunc(m.Tools(), func(tool string) bool { return slices.Contains(known, tool) })
}

func (m *Model) Visited(path string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Contains(m.visits, path)
}

func (m *Model) next(r Request) (call *Call, id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, tool := range r.Tools {
		if !slices.Contains(m.tools, tool) {
			m.tools = append(m.tools, tool)
		}
	}
	if r.Aside {
		return nil, ""
	}
	if !m.started {
		m.started, m.before = true, len(r.Outputs)
	}
	m.outputs = slices.Clone(r.Outputs[min(m.before, len(r.Outputs)):])
	if at := len(m.outputs); at < len(m.calls) {
		return &m.calls[at], fmt.Sprintf("c%02d", len(r.Outputs))
	}
	return nil, ""
}

func (m *Model) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.visits = append(m.visits, r.URL.Path)
	m.mu.Unlock()
	if r.Method != http.MethodPost || r.URL.Path != m.format.Path() {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequest))
	if err != nil {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	request, err := m.format.Read(body)
	if err != nil {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range m.format.Reply(m.next(request)) {
		text, ok := e.Data.(string)
		if !ok {
			raw, _ := json.Marshal(e.Data)
			text = string(raw)
		}
		if e.Name != "" {
			_, _ = fmt.Fprintf(w, "event: %s\n", e.Name)
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", text)
	}
}

type tool struct {
	Type, Name       string
	Function, Custom struct{ Name string }
	Tools            []tool
}

func toolNames(tools []tool) (names []string) {
	for _, t := range tools {
		if len(t.Tools) > 0 {
			names = append(names, toolNames(t.Tools)...)
			continue
		}
		name := t.Name + t.Function.Name + t.Custom.Name
		if name == "" {
			name = t.Type
		}
		names = append(names, name)
	}
	return names
}

type Responses struct{}

func (Responses) Path() string { return "/v1/responses" }

func (Responses) Read(raw []byte) (r Request, err error) {
	var body struct {
		Input []struct {
			Output json.RawMessage `json:"output"`
			Tools  []tool          `json:"tools"`
		} `json:"input"`
		Tools []tool `json:"tools"`
	}
	err = json.Unmarshal(raw, &body)
	r.Tools = toolNames(body.Tools)
	for _, item := range body.Input {
		r.Tools = append(r.Tools, toolNames(item.Tools)...)
		if item.Output != nil {
			r.Outputs = append(r.Outputs, string(item.Output))
		}
	}
	return r, err
}

func (Responses) Reply(call *Call, id string) []Event {
	item := map[string]any{"type": "message", "role": "assistant", "id": "m", "content": []any{map[string]string{"type": "output_text", "text": "done"}}}
	if call != nil {
		text, freeForm := call.arguments()
		item = map[string]any{"type": "function_call", "name": call.Tool, "arguments": text, "call_id": id}
		if freeForm {
			item = map[string]any{"type": "custom_tool_call", "name": call.Tool, "input": text, "call_id": id}
		}
	}
	return []Event{
		{"response.created", map[string]any{"type": "response.created", "response": map[string]string{"id": "r"}}},
		{"response.output_item.done", map[string]any{"type": "response.output_item.done", "item": item}},
		{"response.completed", map[string]any{"type": "response.completed", "response": map[string]any{"id": "r", "usage": map[string]int{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}}},
	}
}

type Chat struct{ Model string }

func (Chat) Path() string { return "/v1/chat/completions" }

func (Chat) Read(raw []byte) (r Request, err error) {
	var body struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools []tool `json:"tools"`
	}
	err = json.Unmarshal(raw, &body)
	for _, message := range body.Messages {
		if message.Role == "tool" {
			r.Outputs = append(r.Outputs, string(message.Content))
		}
	}
	r.Tools = toolNames(body.Tools)
	r.Aside = len(r.Tools) == 0
	return r, err
}

func (c Chat) Reply(call *Call, id string) []Event {
	delta, finish := map[string]any{"role": "assistant", "content": "done"}, "stop"
	if call != nil {
		text, freeForm := call.arguments()
		wire := map[string]any{"index": 0, "id": id, "type": "function", "function": map[string]string{"name": call.Tool, "arguments": text}}
		if freeForm {
			wire = map[string]any{"index": 0, "id": id, "type": "custom", "custom": map[string]string{"name": call.Tool, "input": text}}
		}
		delta, finish = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{wire}}, "tool_calls"
	}
	chunk := func(delta map[string]any, finish any) Event {
		return Event{Data: map[string]any{"id": "x", "object": "chat.completion.chunk", "created": 1, "model": c.Model,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
			"usage":   map[string]int{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}}}
	}
	return []Event{chunk(delta, nil), chunk(map[string]any{}, finish), {Data: "[DONE]"}}
}
