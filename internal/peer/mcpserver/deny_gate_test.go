package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func assertDeniedStart(t *testing.T, result *toolResult, code string) {
	t.Helper()
	if !result.IsError {
		t.Fatalf("result = %+v, want structured error", result)
	}
	structured, ok := result.StructuredContent.(map[string]string)
	if !ok || structured["code"] != code || structured["message"] == "" {
		t.Fatalf("structured error = %#v, want code %q", result.StructuredContent, code)
	}
}

func TestMCPAskDeniesAttachmentBeforeCLIOrRegistry(t *testing.T) {
	srv, dirs := newWorkdirServer(t, succeedingLauncher(t))
	project := dirs[0]
	blocked := filepath.Join(project, "blocked")
	if err := os.Mkdir(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "input.txt"), []byte("input"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, ".peerrobots.deny"), []byte("operator hold"), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		calls++
		return nil, nil, nil
	}
	result := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"review","attach":["blocked/input.txt"],"workdir":`+quote(project)+`}`)
	assertDeniedStart(t, result, "start_denied_marker")
	if calls != 0 || registryRows(t, project) != 0 {
		t.Fatalf("denied MCP ask reached CLI=%d registry=%d", calls, registryRows(t, project))
	}
}

func TestMCPHireAndSteerDenyBeforeCLI(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".peerrobots.deny"), []byte("operator hold"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.Getenv = func(k string) string {
		if k == experimentalEnv {
			return "1"
		}
		return ""
	}
	srv.cfg.HireAvailable = func() bool { return true }
	calls := 0
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		calls++
		return nil, nil, nil
	}
	assertDeniedStart(t, srv.callHire(context.Background(), json.RawMessage(`{"seat":"codex","request":"work"}`)), "start_denied_marker")
	assertDeniedStart(t, srv.callCLITool(context.Background(), peerSteerTool.Name, json.RawMessage(`{"id":"eng_start_deny","message":"correct"}`)), "start_denied_marker")
	if calls != 0 {
		t.Fatalf("denied MCP starts reached CLI %d time(s)", calls)
	}
}
