package mcpserver

import (
	"encoding/json"
	"strings"
)

func (s *Server) instructions() string {
	lines := []string{
		"Start with peer_doctor: it reports which seats are installed and signed in, without calling any model.",
		"peer_ask and peer_steer call the chosen provider and spend its quota. peer_status, peer_result and peer_doctor spend none.",
		"For anything that may run longer than a minute, call peer_ask with detach=true, then check peer_status and read the answer with peer_result; the work continues if the chat closes.",
		"Peer asks Codex, Gemini, Claude, or Copilot; every answer has a durable engagement id; Claude is ask-only.",
		"With seat=codex, this asks OpenAI's Codex agent using the account Codex is signed in with, usually your company ChatGPT account; it cannot see or change your ChatGPT chats, memory, Projects, or custom GPTs.",
		"When a user asks for ChatGPT, state that scope once before calling peer_ask.",
	}
	if len(s.allow) > 0 {
		lines = append(lines, "Engagements live in a project folder: "+listDirs(s.allow)+". When more than one is allowed, pass the same workdir to every call about one engagement.")
	}
	return strings.Join(lines, "\n")
}

func isResponse(line string) bool {
	var probe map[string]json.RawMessage
	if json.Unmarshal([]byte(line), &probe) != nil {
		return false
	}
	_, result := probe["result"]
	_, failed := probe["error"]
	return result || failed
}
