package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
)

func TestApplyThenDetectFindsTheBridge(t *testing.T) {
	home := t.TempDir()
	payload := fakePayload(t)
	sim := claudeSim()
	sim.version = "2.1.238"
	env := withPayloadEnv(testEnvSim(t, home, map[string]*hostSim{"claude": sim}), payload)

	pl := planWith(t, env, installStep(), registerStep())
	if _, err := Apply(env, pl, ApplyOptions{PayloadDir: payload}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	d, err := Detect(env)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	var claude HostDetection
	for _, h := range d.Hosts {
		if h.ID == "claude" {
			claude = h
		}
	}
	if claude.BridgeState != StatePresent {
		t.Fatalf("after apply installed the bridge, detection reports it %q — apply and detect disagree about the same machine", claude.BridgeState)
	}
	if claude.Bridge == nil || claude.Bridge.CapabilityDocPath == "" {
		t.Fatal("detection reports the bridge present but names no capability document; the state came from somewhere other than the contract's artifact")
	}

	want := filepath.Join(home, ".claude", "plugins", BridgePluginName, "plugins", "peer",
		filepath.FromSlash(bridge.CapabilityDocumentPath))
	if claude.Bridge.CapabilityDocPath != want {
		t.Errorf("capability document at %s, want %s", claude.Bridge.CapabilityDocPath, want)
	}

	r, err := Verify(env, VerifyOptions{Capabilities: []Capability{CapBridgeClaude}})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if len(r.Entries) != 1 {
		t.Fatalf("verify wrote %d entries for one capability", len(r.Entries))
	}
	if got := r.Entries[0].State; got != StatePresent {
		t.Errorf("verify reports the freshly-installed bridge %q: %s", got, r.Entries[0].Message)
	}
	if got := r.Entries[0].Provenance.Method; got != MethodFunctional {
		t.Errorf("verify proved the bridge by %q, want %q — a document apply wrote is not evidence the host will load it", got, MethodFunctional)
	}
}

func TestEmittedCapabilityDocIsHonest(t *testing.T) {
	home := t.TempDir()
	payload := fakePayload(t)
	sim := claudeSim()
	sim.version = "2.1.238"
	env := testEnvSim(t, home, map[string]*hostSim{"claude": sim})

	pl := planWith(t, env, installStep())
	if _, err := Apply(env, pl, ApplyOptions{PayloadDir: payload}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(home, ".claude", "plugins", BridgePluginName, "plugins", "peer",
		filepath.FromSlash(bridge.CapabilityDocumentPath)))
	if err != nil {
		t.Fatalf("read the emitted capability document: %v", err)
	}
	var doc bridge.CapabilityDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("emitted capability document does not parse: %v", err)
	}
	if err := doc.Validate(); err != nil {
		t.Fatalf("emitted capability document is invalid: %v", err)
	}
	if !doc.MeetsFloor() {
		t.Fatal("emitted capability document is below the contract floor; peer-setup would call its own install failed")
	}
	if doc.BridgeContractVersion != bridge.ContractVersion {
		t.Errorf("document declares contract %q, this build implements %q", doc.BridgeContractVersion, bridge.ContractVersion)
	}
	if doc.Host.ID != "claude-code" {
		t.Errorf("host.id = %q, want the contract-facing identity \"claude-code\"", doc.Host.ID)
	}
	if doc.Host.Version != "2.1.238" {
		t.Errorf("host.version = %q, want the version the plan's detection measured (%q)", doc.Host.Version, "2.1.238")
	}
}
