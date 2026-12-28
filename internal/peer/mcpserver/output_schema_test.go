package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func TestEveryAdvertisedOutputSchemaCompilesStandalone(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	srv := inspectorServer(t, "1")
	inspectorGetenv := srv.cfg.Getenv
	srv.cfg.Getenv = func(key string) string {
		if key == experimentalEnv || key == hireLandEnv {
			return "1"
		}
		return inspectorGetenv(key)
	}
	srv.cfg.HireAvailable = func() bool { return true }
	initializeWith(t, srv, true)
	res, rpcErr := srv.dispatch(context.Background(), rpcRequest{Method: "tools/list"}, eraLegacy)
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	tools := res.(map[string]interface{})["tools"].([]tool)
	if len(tools) < 8 {
		t.Fatalf("expected every tool listed (opt-in, authority, Apps), got %d", len(tools))
	}
	names := make(map[string]bool, len(tools))
	for _, listed := range tools {
		names[listed.Name] = true
	}
	for _, name := range []string{peerInspectTool.Name, peerInspectorReadTool.Name, peerHireLandTool.Name, peerHireAbandonTool.Name} {
		if !names[name] {
			t.Fatalf("all-surface schema compilation omitted %s: %v", name, names)
		}
	}
	data, _ := json.Marshal(tools)
	script := `const Ajv=require('ajv/dist/2020');const add=require('ajv-formats');const tools=JSON.parse(require('fs').readFileSync(0,'utf8'));for(const t of tools){const ajv=new Ajv({strict:false});add(ajv);try{ajv.compile(t.outputSchema)}catch(e){throw Error(t.name+': '+e.message)}}`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = "../../.."
	cmd.Stdin = strings.NewReader(string(data))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("an advertised outputSchema does not compile standalone: %v\n%s", err, out)
	}
}

func TestAskWireResultMatchesAdvertisedOutputSchema(t *testing.T) {
	for name, check := range map[string]*envelope.LimitCheck{
		"plain":            nil,
		"on the kept copy": {Verdict: "fail", Limit: "network", InstalledVersion: "0.180.0", UsedVersion: "0.179.0"},
		"versions unknown": {Verdict: "cant_finish"},
	} {
		t.Run(name, func(t *testing.T) { askWireResultMatchesSchema(t, check) })
	}
}

func askWireResultMatchesSchema(t *testing.T, check *envelope.LimitCheck) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	launcher := &fakeLauncher{seat: "codex", invokeEnv: &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel("test-model"),
		Usage:           envelope.UnreportedUsage(),
		LimitCheck:      check,
	}}
	srv, stdout, _ := newTestServer(t, launcher)
	blobPath := filepath.Join(t.TempDir(), "response.txt")
	if err := os.WriteFile(blobPath, []byte("schema-checked answer"), 0o644); err != nil {
		t.Fatal(err)
	}
	launcher.invokeEnv.Response = &envelope.Response{SHA256: "deadbeef", Store: "test", BlobPath: blobPath, Bytes: 21}
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"go"}}}`)
	result := responses[0]["result"].(map[string]interface{})
	structured, ok := result["structuredContent"].(map[string]interface{})
	if !ok || result["isError"] == true {
		t.Fatalf("ask result = %v", result)
	}
	if _, present := structured["limit_check"]; present != (check != nil) {
		t.Fatalf("limit_check present: %t in %v", present, structured)
	}
	payload, err := json.Marshal(map[string]interface{}{"schema": peerAskTool.OutputSchema, "value": structured})
	if err != nil {
		t.Fatal(err)
	}
	script := `const Ajv=require('ajv/dist/2020');const add=require('ajv-formats');const p=JSON.parse(require('fs').readFileSync(0,'utf8'));const ajv=new Ajv({strict:false});add(ajv);const validate=ajv.compile(p.schema);if(!validate(p.value))throw Error(JSON.stringify(validate.errors));`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = "../../.."
	cmd.Stdin = strings.NewReader(string(payload))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("peer_ask structuredContent violates its advertised schema: %v\n%s", err, out)
	}
}
