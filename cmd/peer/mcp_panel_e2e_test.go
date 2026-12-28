package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestMCPPanelAgainstTheRealCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake-seat script")
	}
	root := t.TempDir()
	binary := filepath.Join(root, "peer")
	if out, err := exec.Command("go", "build", "-tags", "standins", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build actual CLI: %v %s", err, out)
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	buildNativeSeat(t, filepath.Join(bin, "codex"), nativeSeatConfig{
		ArtifactText: "panel fixture answer",
		ResponseText: "panel fixture answer",
	})
	state := filepath.Join(root, "state")
	useVendorSandbox(t, filepath.Join(root, "config"))
	env := []string{"HOME=" + root, "PATH=" + bin + ":/usr/bin:/bin", "PEERROBOTS_DIR=" + state, "XDG_CONFIG_HOME=" + filepath.Join(root, "config"), "TMPDIR=" + root}

	cmd := exec.Command(binary, "mcp-serve")
	cmd.Dir, cmd.Env = root, env
	cmd.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"voices":[{"seat":"codex","persona":"Architect"},{"seat":"codex","persona":"Reviewer"}],"request":"panel fixture","wait_seconds":60}}}` + "\n")
	var diag bytes.Buffer
	cmd.Stderr = &diag
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("MCP subprocess: %v %s", err, &diag)
	}
	var resp struct {
		Result map[string]interface{} `json:"result"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &resp); err != nil || resp.Result == nil {
		t.Fatalf("decode MCP response %q: %v", out, err)
	}
	if resp.Result["isError"] == true {
		t.Fatalf("panel was a tool error: %v", resp.Result)
	}
	panel, _ := resp.Result["structuredContent"].(map[string]interface{})
	parent, _ := panel["parent_engagement_id"].(string)
	total, _ := panel["total"].(map[string]interface{})
	if panel["state"] != "complete" || total["answered"] != float64(2) || !strings.HasPrefix(parent, "eng_") {
		t.Fatalf("panel = %v", panel)
	}
	voices, _ := panel["voices"].([]interface{})
	for i, raw := range voices {
		v := raw.(map[string]interface{})
		result, _ := v["result"].(map[string]interface{})
		if result["response_text"] != "panel fixture answer" {
			t.Fatalf("voice %d = %v", i, v)
		}
	}
	text := resp.Result["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
	if !strings.Contains(text, "[0] codex · Architect · success") || !strings.Contains(text, "[1] codex · Reviewer · success") {
		t.Fatalf("panel text = %s", text)
	}

	read := exec.Command(binary, "result", parent, "--json")
	read.Dir, read.Env = root, env
	cliOut, err := read.Output()
	if err != nil {
		t.Fatalf("CLI result %s: %v", parent, err)
	}
	var cli map[string]interface{}
	if err := json.Unmarshal(cliOut, &cli); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(panel, cli) {
		t.Fatalf("MCP panel differs from peer result --json:\nMCP %v\nCLI %v", panel, cli)
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable for the schema check")
	}
	check := fmt.Sprintf(`const fs=require('fs');const path=require('path');const Ajv=require('ajv/dist/2020');const add=require('ajv-formats');const ajv=new Ajv({strict:false});add(ajv);for(const f of fs.readdirSync('schemas'))if(f.endsWith('.json'))ajv.addSchema(JSON.parse(fs.readFileSync(path.join('schemas',f))));const v=ajv.getSchema('https://peerrobots/schemas/peer-ask-output.v1.json');const o=JSON.parse(fs.readFileSync(0,'utf8'));if(!v(o))throw Error(JSON.stringify(v.errors))`)
	val := exec.Command(node, "-e", check)
	val.Dir = "../.."
	val.Stdin = bytes.NewReader(cliOut)
	if vout, err := val.CombinedOutput(); err != nil {
		t.Fatalf("panel object violates peer-ask-output.v1: %v\n%s", err, vout)
	}
}
