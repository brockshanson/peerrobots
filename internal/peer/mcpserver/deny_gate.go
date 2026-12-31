package mcpserver

import "github.com/peerrobots/peerrobots/internal/peer/denygate"

func deniedStartResult(tool, dir string, attachments []string) *toolResult {
	refusal := denygate.Check(dir, attachments)
	if refusal == nil {
		return nil
	}
	fields := map[string]string{"code": refusal.Code, "message": refusal.Error()}
	if tool == peerAskTool.Name {
		fields["delivery"] = askDeliveryRefused
		fields["budget_state"] = "none"
		fields["recovery"] = refusedAskRecovery
	}
	return &toolResult{
		Content:           []contentBlock{{Type: "text", Text: refusal.Error()}},
		StructuredContent: fields,
		IsError:           true,
	}
}
