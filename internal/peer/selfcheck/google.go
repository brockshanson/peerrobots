package selfcheck

import (
	"encoding/json"
	"net/http"
	"strings"
)

type Google struct {
	Model, Label string
}

func (Google) Path() string { return "/v1internal:streamGenerateContent" }

func (Google) Read(raw []byte) (r Request, err error) {
	var body struct {
		Request struct {
			Contents []struct {
				Parts []struct {
					FunctionResponse *struct{ Response json.RawMessage }
				}
			}
			Tools []struct{ FunctionDeclarations []struct{ Name string } }
		}
	}
	err = json.Unmarshal(raw, &body)
	for _, content := range body.Request.Contents {
		for _, part := range content.Parts {
			if part.FunctionResponse != nil {
				r.Outputs = append(r.Outputs, string(part.FunctionResponse.Response))
			}
		}
	}
	for _, group := range body.Request.Tools {
		for _, tool := range group.FunctionDeclarations {
			r.Tools = append(r.Tools, tool.Name)
		}
	}
	r.Aside = len(r.Tools) == 0
	return r, err
}

func (Google) Reply(call *Call, id string) []Event {
	part := map[string]any{"text": "done"}
	if call != nil {
		part = map[string]any{"thoughtSignature": "c2tpcA==", "functionCall": map[string]any{"name": call.Tool, "id": id, "args": call.Input}}
	}
	return []Event{{Data: map[string]any{"response": map[string]any{"modelVersion": "check",
		"candidates":    []any{map[string]any{"content": map[string]any{"role": "model", "parts": []any{part}}, "finishReason": "STOP"}},
		"usageMetadata": map[string]any{"promptTokenCount": 1, "candidatesTokenCount": 1, "totalTokenCount": 2}}}}}
}

func (g Google) Serve(m *Model) http.Handler {
	tier := map[string]any{"id": "standard-tier", "name": "S", "isDefault": true}
	model := map[string]any{
		"displayName": g.Label, "model": "MODEL_PLACEHOLDER_M37", "maxTokens": 100000, "maxOutputTokens": 8192,
		"apiProvider": "API_PROVIDER_GOOGLE_GEMINI", "modelProvider": "MODEL_PROVIDER_GOOGLE", "recommended": true,
		"quotaInfo": map[string]any{"remainingFraction": 1}, "supportsThinking": true, "tokenizerType": "LLAMA_WITH_SPECIAL",
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := map[string]any{}
		switch path := r.URL.Path; {
		case path == g.Path():
			m.ServeHTTP(w, r)
			return
		case strings.HasSuffix(path, "/userinfo"):
			reply = map[string]any{"id": "1", "email": "check@example.com", "verified_email": true, "name": "Peer check"}
		case strings.Contains(path, "listExperiments"):
			var flags []any
			for _, kind := range []string{"hooks", "plugin", "mcp"} {
				flags = append(flags, map[string]any{"name": "enable-customization-kind-" + kind, "boolValue": true})
			}
			reply["flags"] = flags
		case strings.Contains(path, "loadCodeAssist"):
			reply = map[string]any{"currentTier": tier, "allowedTiers": []any{tier}, "cloudaicompanionProject": "p"}
		case strings.Contains(path, "fetchAvailableModels"):
			reply = map[string]any{"models": map[string]any{g.Model: model}, "defaultAgentModelId": g.Model,
				"agentModelSorts": []any{map[string]any{"displayName": "R", "groups": []any{map[string]any{"modelIds": []string{g.Model}}}}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	})
}
