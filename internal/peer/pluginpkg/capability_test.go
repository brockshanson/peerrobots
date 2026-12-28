package pluginpkg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
)

func TestLayoutsAndCapabilityDeclsAgree(t *testing.T) {
	for id := range Layouts {
		if _, ok := CapabilityDecls[id]; !ok {
			t.Errorf("host %q has a Layout but no CapabilityDecls entry; its emitted plugin would carry no capability document and be undetectable", id)
		}
	}
	for id := range CapabilityDecls {
		if _, ok := Layouts[id]; !ok {
			t.Errorf("host %q declares capabilities but has no Layout; nothing emits that declaration", id)
		}
	}
}

func TestCapabilityDeclsAreShippable(t *testing.T) {
	for id, decl := range CapabilityDecls {
		doc := bridge.CapabilityDoc{
			BridgeCapabilityVersion: bridge.CapabilityDocVersion,
			BridgeContractVersion:   bridge.ContractVersion,
			Host:                    bridge.Host{ID: decl.HostID, Version: UnknownHostVersion, Display: decl.Display},
			Capabilities:            decl.Capabilities,
			Tools:                   decl.Tools,
		}
		if err := doc.Validate(); err != nil {
			t.Errorf("CapabilityDecls[%q] does not validate: %v", id, err)
		}
		if !doc.MeetsFloor() {
			t.Errorf("CapabilityDecls[%q] is below the contract floor (consult tool + inline_result); peer-setup would treat installing it as a FAILED install", id)
		}
	}
}

func TestHooksCapabilityMatchesHookEvents(t *testing.T) {
	for id, layout := range Layouts {
		decl, ok := CapabilityDecls[id]
		if !ok {
			continue
		}
		emitsAHook := false
		for _, target := range layout.HookEvents {
			if target != "" {
				emitsAHook = true
			}
		}
		if emitsAHook != decl.Capabilities.Hooks {
			t.Errorf("host %q: Layout emits hooks = %v, but its capability document declares hooks = %v", id, emitsAHook, decl.Capabilities.Hooks)
		}
	}
}

func TestEmitWritesCapabilityDocAtContractPath(t *testing.T) {
	payload := repoPayloadDir(t)
	out := t.TempDir()

	if _, err := Emit(payload, "claude", out, WithHostVersion("2.1.238")); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(bridge.CapabilityDocumentPath)))
	if err != nil {
		t.Fatalf("no capability document at the contract path: %v", err)
	}
	var doc bridge.CapabilityDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("emitted capability document does not parse: %v", err)
	}
	if err := doc.Validate(); err != nil {
		t.Fatalf("emitted capability document is invalid: %v", err)
	}
	if doc.Host.Version != "2.1.238" {
		t.Errorf("host.version = %q, want the supplied measurement", doc.Host.Version)
	}
	if doc.BridgeContractVersion != bridge.ContractVersion {
		t.Errorf("document contract version %q != this build's %q", doc.BridgeContractVersion, bridge.ContractVersion)
	}
}

func TestEmitWithoutHostVersionSaysUnknown(t *testing.T) {
	payload := repoPayloadDir(t)
	out := t.TempDir()

	if _, err := Emit(payload, "claude", out); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(bridge.CapabilityDocumentPath)))
	if err != nil {
		t.Fatal(err)
	}
	var doc bridge.CapabilityDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Host.Version != UnknownHostVersion {
		t.Errorf("host.version = %q, want %q", doc.Host.Version, UnknownHostVersion)
	}
}

func TestEmitRefusesHostWithoutCapabilityDecl(t *testing.T) {
	payload := repoPayloadDir(t)
	out := t.TempDir()

	Layouts["undeclared-host-test"] = Layout{
		ID:              "undeclared-host",
		ManifestPath:    "plugin.json",
		MCPConfigPath:   "mcp_config.json",
		HooksConfigPath: "hooks.json",
		PluginRootVar:   "${UNDECLARED_PLUGIN_ROOT}",
		HookEvents:      map[string]string{"SessionStart": "SessionStart"},
	}
	defer delete(Layouts, "undeclared-host-test")

	_, err := Emit(payload, "undeclared-host-test", out)
	if err == nil {
		t.Fatal("Emit produced a plugin for a host with no capability declaration; that plugin is undetectable by peer-setup")
	}
	if !strings.Contains(err.Error(), "CapabilityDecls") {
		t.Errorf("refusal must name what is missing so it is actionable, got: %v", err)
	}
	entries, _ := os.ReadDir(out)
	if len(entries) != 0 {
		t.Errorf("refused emit left %d entries behind; a refusal must not leave a partial plugin", len(entries))
	}
}
