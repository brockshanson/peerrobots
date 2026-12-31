package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

type promptArg struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

type prompt struct {
	Name        string      `json:"name"`
	Title       string      `json:"title"`
	Description string      `json:"description"`
	Arguments   []promptArg `json:"arguments"`
}

var peerPrompts = []prompt{
	{
		Name:        "ask",
		Title:       "Ask another agent for a second opinion",
		Description: "Ask one other agent (codex, gemini, claude, or copilot) one question through peer_ask. Spends that provider's quota when the model runs it.",
		Arguments: []promptArg{
			{Name: "seat", Description: "codex, gemini, claude, or copilot", Required: true},
			{Name: "question", Description: "What to ask", Required: true},
		},
	},
	{
		Name:        "panel",
		Title:       "Ask a panel of agents",
		Description: "Ask several voices the same question in one peer_ask call and compare their answers. Each voice spends its provider's quota.",
		Arguments: []promptArg{
			{Name: "seats", Description: "Two or more agents, comma-separated, such as codex,gemini,claude,copilot. An agent may repeat with different personas.", Required: true},
			{Name: "question", Description: "What every voice answers", Required: true},
			{Name: "personas", Description: "Optional roles, separated by | in the same order as seats, such as Architect|Reviewer", Required: false},
		},
	},
}

func promptsList(era requestEra) map[string]interface{} {
	result := map[string]interface{}{"prompts": peerPrompts}
	if era == eraModern {
		result["ttlMs"] = toolListTTLMillis
		result["cacheScope"] = cacheScopePublic
	}
	return result
}

func promptsGet(params json.RawMessage) (interface{}, *rpcError) {
	var p struct {
		Name      string            `json:"name"`
		Arguments map[string]string `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid params: %v", err)}
	}
	question := strings.TrimSpace(p.Arguments["question"])
	var call map[string]interface{}
	var intro string
	switch p.Name {
	case "ask":
		seat := seats.Canonical(strings.TrimSpace(p.Arguments["seat"]))
		if !validAskSeat(seat) {
			return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid params: seat must be one of %s, got %q", strings.Join(askSeatEnum, ", "), seat)}
		}
		call = map[string]interface{}{"seat": seat, "request": question}
		intro = fmt.Sprintf("Get a second opinion from the %s peer.", seat)
	case "panel":
		names := splitList(p.Arguments["seats"], ",")
		personas := splitList(p.Arguments["personas"], "|")
		if strings.TrimSpace(p.Arguments["personas"]) != "" && len(personas) != len(names) {
			return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid params: %d personas for %d agents; give one per agent or none", len(personas), len(names))}
		}
		voices := make([]panelVoiceArg, len(names))
		for i, seat := range names {
			voices[i] = panelVoiceArg{Seat: seat}
			if len(personas) > 0 {
				voices[i].Persona = personas[i]
			}
		}
		if _, err := panelVoiceArgv(voices); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid params: " + err.Error()}
		}
		list := make([]interface{}, len(voices))
		for i, v := range voices {
			entry := map[string]interface{}{"seat": v.Seat}
			if v.Persona != "" {
				entry["persona"] = v.Persona
			}
			list[i] = entry
		}
		call = map[string]interface{}{"voices": list, "request": question}
		intro = fmt.Sprintf("Ask a panel of %d voices the same question, then compare their answers.", len(voices))
	default:
		return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid params: unknown prompt %q", p.Name)}
	}
	if question == "" {
		return nil, &rpcError{Code: -32602, Message: "invalid params: question is required"}
	}
	args, _ := json.MarshalIndent(call, "", "  ")
	text := intro + " Call the peer_ask tool with exactly these arguments:\n\n" + string(args) +
		"\n\nShow the answer with its receipt. If the result is a running receipt (kind \"timeout\"), read it later with peer_result and its engagement id."
	return map[string]interface{}{
		"description": intro,
		"messages":    []interface{}{map[string]interface{}{"role": "user", "content": map[string]interface{}{"type": "text", "text": text}}},
	}, nil
}

func splitList(raw, sep string) []string {
	var out []string
	for _, part := range strings.Split(raw, sep) {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func (s *Server) complete(ctx context.Context, params json.RawMessage) (interface{}, *rpcError) {
	var p struct {
		Ref struct {
			Type string `json:"type"`
			Name string `json:"name"`
			URI  string `json:"uri"`
		} `json:"ref"`
		Argument struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"argument"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid params: %v", err)}
	}
	var values []string
	switch {
	case p.Ref.Type == "ref/prompt" && p.Argument.Name == "seat":
		values = seatsWithPrefix(p.Argument.Value, "")
	case p.Ref.Type == "ref/prompt" && p.Argument.Name == "seats":
		head, last := "", p.Argument.Value
		if i := strings.LastIndex(last, ","); i >= 0 {
			head, last = last[:i+1], last[i+1:]
		}
		values = seatsWithPrefix(strings.TrimSpace(last), head)
	case p.Ref.Type == "ref/resource" && p.Argument.Name == "id":
		values = s.recentEngagementIDs(ctx, p.Argument.Value)
	}
	if values == nil {
		values = []string{}
	}
	total := len(values)
	hasMore := false
	if len(values) > 100 {
		values, hasMore = values[:100], true
	}
	return map[string]interface{}{"completion": map[string]interface{}{"values": values, "total": total, "hasMore": hasMore}}, nil
}

func seatsWithPrefix(prefix, head string) []string {
	var out []string
	for _, seat := range askSeatEnum {
		if strings.HasPrefix(seat, prefix) {
			out = append(out, head+seat)
		}
	}
	return out
}

func (s *Server) recentEngagementIDs(ctx context.Context, prefix string) []string {
	if s.cfg.RunCLI == nil {
		return nil
	}
	out, _, err := s.cfg.RunCLI(ctx, []string{"status", "--json", "--all"})
	report, decodeErr := decodeCLIJSON(out)
	if err != nil || decodeErr != nil {
		return nil
	}
	rows, _ := report["rows"].([]interface{})
	var ids []string
	for _, raw := range rows {
		row, _ := raw.(map[string]interface{})
		if id, _ := row["engagement_id"].(string); id != "" && strings.HasPrefix(id, prefix) {
			ids = append(ids, id)
		}
	}
	// Ids sort by mint time, so newest first is reverse order.
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	return ids
}
