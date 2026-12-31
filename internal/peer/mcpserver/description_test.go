package mcpserver

import (
	"strings"
	"testing"
)

func TestAskDescriptionIsPlainLanguageWithoutTrackerResidue(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	)
	if len(responses) != 2 {
		t.Fatalf("responses=%v", responses)
	}
	result, ok := responses[1]["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("list=%v", responses[1])
	}
	tools, ok := result["tools"].([]interface{})
	if !ok || len(tools) != 8 {
		t.Fatalf("tools=%v", result)
	}
	tool, ok := tools[0].(map[string]interface{})
	if !ok || tool["name"] != "peer_ask" {
		t.Fatalf("tool=%v", tools[0])
	}
	description, ok := tool["description"].(string)
	if !ok {
		t.Fatalf("description=%v", tool)
	}
	for _, phrase := range []string{"Ask Codex, Gemini, Claude, or Copilot", "durable engagement id", "peer_status", "peer_result"} {
		if !strings.Contains(description, phrase) {
			t.Errorf("description missing %q: %s", phrase, description)
		}
	}
	for _, internal := range []string{"PeerRobots-", "Beads", "ledger", "peer driver layer"} {
		if strings.Contains(description, internal) {
			t.Fatalf("public description leaks internal tracking language %q: %s", internal, description)
		}
	}
	properties := tool["inputSchema"].(map[string]interface{})["properties"].(map[string]interface{})
	modelDescription, _ := properties["model"].(map[string]interface{})["description"].(string)
	if strings.Contains(modelDescription, "PEER_MODEL_") || !strings.Contains(modelDescription, "configured default") {
		t.Fatalf("model description exposes server environment rather than a chat-user choice: %q", modelDescription)
	}
}

func TestAskAndDoctorDescriptionsRepeatQuotaAndDetachRules(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if len(responses) != 1 {
		t.Fatalf("responses=%v", responses)
	}
	result, ok := responses[0]["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("list=%v", responses[0])
	}
	tools, ok := result["tools"].([]interface{})
	if !ok {
		t.Fatalf("tools=%v", result)
	}
	descriptions := map[string]string{}
	for _, raw := range tools {
		tool, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := tool["name"].(string)
		description, _ := tool["description"].(string)
		descriptions[name] = description
	}
	for name, wants := range map[string][]string{
		peerAskTool.Name:    {"spend", "quota", "detach=true", "peer_status", "peer_result", "can read your project", "goes to its provider"},
		peerDoctorTool.Name: {"peer_ask", "peer_steer", "quota-spending", "detach=true", "peer_status", "peer_result"},
	} {
		description, ok := descriptions[name]
		if !ok {
			t.Errorf("tools/list omitted %s", name)
			continue
		}
		for _, want := range wants {
			if !strings.Contains(description, want) {
				t.Errorf("%s description omits %q: %s", name, want, description)
			}
		}
	}
}

func TestCodexSeatIdentityExplainsChatGPTScope(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	)
	if len(responses) != 2 {
		t.Fatalf("responses=%v", responses)
	}
	instructions, _ := responses[0]["result"].(map[string]interface{})["instructions"].(string)
	tools, _ := responses[1]["result"].(map[string]interface{})["tools"].([]interface{})
	if len(tools) == 0 {
		t.Fatal("tools/list returned no tools")
	}
	var description string
	for _, raw := range tools {
		tool, ok := raw.(map[string]interface{})
		if !ok || tool["name"] != peerAskTool.Name {
			continue
		}
		description, _ = tool["description"].(string)
		break
	}
	if description == "" {
		t.Fatalf("tools/list omitted %s description: %v", peerAskTool.Name, tools)
	}

	for name, tt := range map[string]struct {
		text, prefix, want string
	}{
		"peer_ask description": {
			text:   description,
			prefix: "For seat=codex",
			want:   "For seat=codex, this asks OpenAI's Codex agent using the account Codex is signed in with, usually your company ChatGPT account; it cannot see or change your ChatGPT chats, memory, Projects, or custom GPTs.",
		},
		"server instructions": {
			text:   instructions,
			prefix: "With seat=codex",
			want:   "With seat=codex, this asks OpenAI's Codex agent using the account Codex is signed in with, usually your company ChatGPT account; it cannot see or change your ChatGPT chats, memory, Projects, or custom GPTs.",
		},
	} {
		text := textSentence(tt.text, tt.prefix)
		if text != tt.want {
			t.Errorf("%s scope sentence drifted: got %q, want %q", name, text, tt.want)
		}
		if !strings.Contains(text, "OpenAI") || !strings.Contains(text, "ChatGPT") {
			t.Errorf("%s must name OpenAI and ChatGPT, got %q", name, text)
		}
		if !strings.Contains(strings.ToLower(text), "cannot") {
			t.Errorf("%s must state the ChatGPT boundary with a negation, got %q", name, text)
		}
	}
}

func textSentence(text, prefix string) string {
	start := strings.Index(text, prefix)
	if start < 0 {
		return ""
	}
	text = text[start:]
	if end := strings.Index(text, "."); end >= 0 {
		return text[:end+1]
	}
	return text
}
