//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPAskAttachThroughTheStdioWire(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "peer")
	if out, err := exec.Command("go", "build", "-tags", "standins", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build actual CLI: %v %s", err, out)
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "project")
	outside := filepath.Join(root, "outside")
	for _, d := range []string{project, outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(project, "greet.py"), []byte("def greet(name): pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("not for project"), 0o600); err != nil {
		t.Fatal(err)
	}
	briefMarker := filepath.Join(root, "brief.txt")
	buildNativeSeat(t, filepath.Join(bin, "codex"), nativeSeatConfig{
		BriefFile:    briefMarker,
		ArtifactText: "durable attach fixture answer",
		ResponseText: "durable attach fixture answer",
	})
	state := filepath.Join(root, "state")
	useVendorSandbox(t, filepath.Join(root, "config"))
	env := []string{"HOME=" + root, "PATH=" + bin + ":/usr/bin:/bin", "PEERROBOTS_DIR=" + state, "XDG_CONFIG_HOME=" + filepath.Join(root, "config"), "TMPDIR=" + root}

	run := func(args ...string) ([]byte, []byte, error) {
		cmd := exec.Command(binary, args...)
		cmd.Dir = root
		cmd.Env = env
		var diag bytes.Buffer
		cmd.Stderr = &diag
		out, err := cmd.Output()
		return out, diag.Bytes(), err
	}
	rpc := func(line string) map[string]interface{} {
		cmd := exec.Command(binary, "mcp-serve", "--allow-workdir", project)
		cmd.Dir = root
		cmd.Env = env
		cmd.Stdin = strings.NewReader(line + "\n")
		var diag bytes.Buffer
		cmd.Stderr = &diag
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("MCP subprocess: %v %s", err, &diag)
		}
		var resp map[string]interface{}
		if err := json.Unmarshal(bytes.TrimSpace(out), &resp); err != nil {
			t.Fatalf("decode response: %v %s", err, out)
		}
		return resp
	}
	toolResult := func(resp map[string]interface{}) (map[string]interface{}, string) {
		t.Helper()
		result, ok := resp["result"].(map[string]interface{})
		if !ok {
			t.Fatalf("no result in response: %v", resp)
		}
		var text string
		if blocks, ok := result["content"].([]interface{}); ok && len(blocks) > 0 {
			text, _ = blocks[0].(map[string]interface{})["text"].(string)
		}
		return result, text
	}
	rows := func() int {
		out, diag, err := run("status", "--json", "--all")
		if err != nil {
			t.Fatalf("peer status: %v %s", err, diag)
		}
		var report map[string]interface{}
		if err := json.Unmarshal(out, &report); err != nil {
			t.Fatalf("decode status: %v %s", err, out)
		}
		got, _ := report["rows"].([]interface{})
		return len(got)
	}

	refuseArgs, err := json.Marshal(map[string]interface{}{"name": "peer_ask", "arguments": map[string]interface{}{
		"seat": "codex", "request": "x", "attach": []string{filepath.Join(outside, "secret.txt")}, "workdir": project,
	}})
	if err != nil {
		t.Fatal(err)
	}
	refuseLine, err := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": json.RawMessage(refuseArgs)})
	if err != nil {
		t.Fatal(err)
	}
	refused, refusedText := toolResult(rpc(string(refuseLine)))
	if refused["isError"] != true || !strings.Contains(refusedText, "attachment refused") {
		t.Fatalf("attach outside the allowed folder was not refused: %v %q", refused, refusedText)
	}
	if n := rows(); n != 0 {
		t.Fatalf("a refused attachment minted %d registry rows", n)
	}
	if _, err := os.Stat(filepath.Join(state, "registry", ".ask-admissions.state")); err == nil {
		t.Fatal("a refused attachment created a budget ledger entry")
	}
	if _, err := os.Stat(briefMarker); err == nil {
		t.Fatal("the seat ran despite the refused attachment")
	}

	okArgs, err := json.Marshal(map[string]interface{}{"name": "peer_ask", "arguments": map[string]interface{}{
		"seat": "codex", "request": "review it", "attach": []string{"greet.py"}, "workdir": project,
	}})
	if err != nil {
		t.Fatal(err)
	}
	okLine, err := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": json.RawMessage(okArgs)})
	if err != nil {
		t.Fatal(err)
	}
	ok, _ := toolResult(rpc(string(okLine)))
	if ok["isError"] == true {
		t.Fatalf("ask with an attachment failed: %v", ok)
	}

	matches, _ := filepath.Glob(filepath.Join(state, "scratch", "*", "attached", "01-greet.py"))
	if len(matches) != 1 {
		t.Fatalf("attachment not copied into the engagement's scratch: %v", matches)
	}
	if got, err := os.ReadFile(matches[0]); err != nil || string(got) != "def greet(name): pass\n" {
		t.Fatalf("attachment content changed: %q (%v)", got, err)
	}
	brief, err := os.ReadFile(briefMarker)
	if err != nil {
		t.Fatalf("the seat never ran: %v", err)
	}
	if !strings.Contains(string(brief), filepath.Join("attached", "01-greet.py")) {
		t.Fatalf("the seat's own brief omits the attachment: %q", brief)
	}
	if n := rows(); n != 1 {
		t.Fatalf("expected exactly one registry row after the successful ask, got %d", n)
	}
}
