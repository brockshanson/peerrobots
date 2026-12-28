package mcpinspector

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPinnedAppsSchemaAndContract(t *testing.T) {
	if ProtocolVersion != "2026-01-26" || ResourceURI != "ui://peer/engagement-inspector/v1" || MIMEType != "text/html;profile=mcp-app" {
		t.Fatal("Apps contract changed without versioned fixture")
	}
	var p struct {
		Commit string `json:"commit"`
		Files  map[string]struct {
			SHA256  string `json:"sha256"`
			License string `json:"license"`
		} `json:"files"`
	}
	b, e := os.ReadFile("testdata/upstream/provenance.json")
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(b, &p); e != nil {
		t.Fatal(e)
	}
	if p.Commit != UpstreamCommit {
		t.Fatal("source pin differs")
	}
	entries, e := os.ReadDir("testdata/upstream")
	if e != nil {
		t.Fatal(e)
	}
	for _, entry := range entries {
		if entry.Name() == "provenance.json" {
			continue
		}
		if _, pinned := p.Files[entry.Name()]; !pinned {
			t.Fatalf("vendored file %s has no provenance entry", entry.Name())
		}
	}
	for name, want := range p.Files {
		if want.License == "" {
			t.Fatalf("vendored %s has no licence entry", name)
		}
		b, e = os.ReadFile(filepath.Join("testdata/upstream", name))
		if e != nil {
			t.Fatal(e)
		}
		sum := sha256.Sum256(b)
		if hex.EncodeToString(sum[:]) != want.SHA256 {
			t.Fatalf("upstream %s differs", name)
		}
	}
	notice, e := os.ReadFile("../../../THIRD_PARTY_NOTICES.md")
	if e != nil || !strings.Contains(string(notice), "modelcontextprotocol/ext-apps") || !strings.Contains(string(notice), UpstreamCommit) {
		t.Fatal("third-party notice does not name the vendored ext-apps commit", e)
	}
	var schema map[string]interface{}
	b, e = os.ReadFile("testdata/upstream/src__generated__schema.json")
	if e != nil || json.Unmarshal(b, &schema) != nil || schema["$defs"] == nil {
		t.Fatal("pinned schema is not schema document", e)
	}
	cmd := exec.Command("node", "-e", `const fs=require("fs"),Ajv=require("ajv/dist/2020"),formats=require("ajv-formats");const schema=JSON.parse(fs.readFileSync("testdata/upstream/src__generated__schema.json")), fixtures=JSON.parse(fs.readFileSync("testdata/bridge-contract.json"));const ajv=new Ajv({strict:false});formats(ajv);for(const [key,name] of [["initialize","McpUiInitializeRequest"],["ready","McpUiInitializedNotification"],["tool_result","McpUiToolResultNotification"],["teardown","McpUiResourceTeardownRequest"]]){const {jsonrpc,id,...message}=fixtures[key];const valid=ajv.compile(schema.$defs[name]);if(!valid(message))throw Error(JSON.stringify(valid.errors));const invalid={...message,method:"not-the-method"};if(valid(invalid))throw Error("schema null control");}`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("pinned schema replay: %v %s", err, out)
	}
}
