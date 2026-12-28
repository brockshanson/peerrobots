package sitepipe

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
)

type Model struct {
	URL string

	server   *http.Server
	mu       sync.Mutex
	commands []string
	asked    int
	results  []string
}

func StartModel(commands []string) (*Model, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	m := &Model{URL: "http://" + l.Addr().String(), commands: commands}
	m.server = &http.Server{Handler: m}
	go func() { _ = m.server.Serve(l) }()
	return m, nil
}

func (m *Model) Close() { _ = m.server.Close() }

func (m *Model) Results() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.results)
}

func (m *Model) next(results []string) (command string, id int, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(results) > len(m.results) {
		m.results = results
	}
	if m.asked == len(m.commands) {
		return "", m.asked, false
	}
	m.asked++
	return m.commands[m.asked-1], m.asked, true
}

func (m *Model) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	switch {
	case strings.HasSuffix(r.URL.Path, "/responses") && r.Method == http.MethodPost:
		m.codex(w, body)
	case strings.Contains(r.URL.Path, "v1internal"):
		m.agy(w, r.URL.Path, body)
	default:
		reply(w, map[string]any{"object": "list", "data": []any{}, "models": []any{}})
	}
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (m *Model) codex(w http.ResponseWriter, body []byte) {
	var in struct {
		Input []struct {
			Type   string          `json:"type"`
			Output json.RawMessage `json:"output"`
		} `json:"input"`
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	_ = json.Unmarshal(body, &in)
	var results []string
	for _, item := range in.Input {
		if strings.HasSuffix(item.Type, "_output") {
			var text string
			if json.Unmarshal(item.Output, &text) != nil {
				text = string(item.Output)
			}
			results = append(results, text)
		}
	}
	item := map[string]any{"type": "message", "role": "assistant", "id": "m", "content": []any{map[string]any{"type": "output_text", "text": "done"}}}
	if command, id, ok := m.next(results); ok {
		tool, args := "shell_command", map[string]any{"command": command, "timeout_ms": 60000}
		for _, t := range in.Tools {
			if t.Name == "exec_command" {
				tool, args = t.Name, map[string]any{"cmd": command, "yield_time_ms": 30000}
			}
		}
		text, _ := json.Marshal(args)
		item = map[string]any{"type": "function_call", "call_id": fmt.Sprint("c", id), "name": tool, "arguments": string(text)}
		if tool == "shell_command" && bytes.Contains(body, []byte("tools.exec_command")) {
			text, _ = json.Marshal(map[string]any{"cmd": command, "yield_time_ms": 60000})
			item = map[string]any{"type": "custom_tool_call", "call_id": fmt.Sprint("c", id), "name": "exec",
				"input": "// @exec: {\"yield_time_ms\": 60000}\ntext(await tools.exec_command(" + string(text) + "))"}
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": "r"}},
		{"type": "response.output_item.done", "item": item},
		{"type": "response.completed", "response": map[string]any{"id": "r", "usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}},
	} {
		text, _ := json.Marshal(e)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e["type"], text)
	}
}

func (m *Model) agy(w http.ResponseWriter, path string, body []byte) {
	const name = "gemini-4-hydrogen-medium"
	model := map[string]any{"displayName": "Gemini 4 Hydrogen (Medium)", "model": "MODEL_PLACEHOLDER_M37", "maxTokens": 100000, "maxOutputTokens": 8192,
		"apiProvider": "API_PROVIDER_GOOGLE_GEMINI", "modelProvider": "MODEL_PROVIDER_GOOGLE", "recommended": true,
		"quotaInfo": map[string]any{"remainingFraction": 1}, "supportsThinking": true, "tokenizerType": "LLAMA_WITH_SPECIAL"}
	switch {
	case strings.Contains(path, "listExperiments"):
		reply(w, map[string]any{"flags": []any{map[string]any{"name": "enable-customization-kind-hooks", "boolValue": true}}})
		return
	case strings.Contains(path, "loadCodeAssist"):
		tier := map[string]any{"id": "standard-tier", "name": "S", "isDefault": true}
		reply(w, map[string]any{"currentTier": tier, "allowedTiers": []any{tier}, "cloudaicompanionProject": "p"})
		return
	case strings.Contains(path, "fetchAvailableModels"):
		reply(w, map[string]any{"models": map[string]any{name: model}, "defaultAgentModelId": name,
			"agentModelSorts": []any{map[string]any{"displayName": "R", "groups": []any{map[string]any{"modelIds": []string{name}}}}}})
		return
	case !strings.Contains(path, "enerateContent"):
		reply(w, map[string]any{})
		return
	}
	var in struct {
		Request struct {
			Tools []struct {
				Declarations []struct {
					Name string `json:"name"`
				} `json:"functionDeclarations"`
			} `json:"tools"`
			Contents []struct {
				Parts []struct {
					Response *struct {
						Response json.RawMessage `json:"response"`
					} `json:"functionResponse"`
				} `json:"parts"`
			} `json:"contents"`
		} `json:"request"`
	}
	_ = json.Unmarshal(body, &in)
	runs := false
	for _, t := range in.Request.Tools {
		for _, d := range t.Declarations {
			runs = runs || d.Name == "run_command"
		}
	}
	var results []string
	for _, c := range in.Request.Contents {
		for _, p := range c.Parts {
			if p.Response != nil {
				results = append(results, string(p.Response.Response))
			}
		}
	}
	part := map[string]any{"text": "done"}
	if runs {
		if command, id, ok := m.next(results); ok {
			part = map[string]any{"thoughtSignature": "c2tpcA==", "functionCall": map[string]any{"name": "run_command", "id": fmt.Sprint("x", id),
				"args": map[string]any{"CommandLine": command, "WaitMsBeforeAsync": 10000, "toolSummary": "check"}}}
		}
	}
	text, _ := json.Marshal(map[string]any{"response": map[string]any{"modelVersion": "check",
		"candidates":    []any{map[string]any{"content": map[string]any{"role": "model", "parts": []any{part}}, "finishReason": "STOP"}},
		"usageMetadata": map[string]any{"promptTokenCount": 1, "candidatesTokenCount": 1, "totalTokenCount": 2}}})
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "data: %s\r\n\r\n", text)
}
