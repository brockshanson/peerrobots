package mcpinspector

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestViewBridgeSafetyAndPaging(t *testing.T) {
	cmd := exec.Command("node", "../../../tools/mcp-inspector/view-check.cjs", "view.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("simulated Apps View: %v %s", err, out)
	}
}
func TestViewImmutableBudgetAndNoExternalAssets(t *testing.T) {
	b, err := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "id": 1, "result": map[string]interface{}{"contents": []interface{}{map[string]interface{}{"uri": ResourceURI, "mimeType": MIMEType, "text": View}}}})
	if err != nil || len(b) > 65536 || len(View) > 49152 {
		t.Fatal("complete default asset exceeds serialized policy", len(b), len(View), err)
	}
	for _, bad := range []string{"localStorage", "sessionStorage", "fetch(", "XMLHttpRequest", "innerHTML", "<iframe", "https://", "http://", "ui/message", "ui/update-model-context"} {
		if strings.Contains(View, bad) {
			t.Fatalf("unexpected asset/storage/control surface %s", bad)
		}
	}
	if !strings.Contains(View, "[hidden]{display:none!important}") {
		t.Fatal("hidden panels visible")
	}
}
