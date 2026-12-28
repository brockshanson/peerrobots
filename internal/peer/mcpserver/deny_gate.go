package mcpserver

import "github.com/peerrobots/peerrobots/internal/peer/denygate"

func deniedStartResult(dir string, attachments []string) *toolResult {
	refusal := denygate.Check(dir, attachments)
	if refusal == nil {
		return nil
	}
	return &toolResult{
		Content:           []contentBlock{{Type: "text", Text: refusal.Error()}},
		StructuredContent: map[string]string{"code": refusal.Code, "message": refusal.Error()},
		IsError:           true,
	}
}
