package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManualMCPApplyUsesFrozenAbsoluteCommand(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	pl := planWith(t, env, Step{ID: "legacy.mcp", Kind: "mcp_register", Capability: CapMCP, Effect: EffectCreate})
	pl.PeerCommand = filepath.Join(home, "approved peer")
	if err := pl.Freeze(); err != nil {
		t.Fatal(err)
	}
	r, err := Apply(env, pl, ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	e := entryFor(t, r, "legacy.mcp")
	commandJSON, err := json.Marshal(pl.PeerCommand)
	if err != nil {
		t.Fatal(err)
	}
	if e.Outcome != OutcomeUnavailable || !strings.Contains(e.Message, `"command": `+string(commandJSON)) {
		t.Fatalf("frozen absolute command missing from manual apply: %+v", e)
	}
	if strings.Contains(e.Message, `"command": "peer"`) {
		t.Fatal("bare command emitted")
	}
}

func TestManualMCPVerifyResolvesAbsoluteCommand(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	r, err := Verify(env, VerifyOptions{Preset: PresetStandalone, Capabilities: []Capability{CapMCP}})
	if err != nil {
		t.Fatal(err)
	}
	e := mcpEntry(t, r)
	commandJSON, err := json.Marshal(peerSiblingPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if e.State != StateUnavailable || e.Provenance.Method != MethodNotVerified || !strings.Contains(e.Message, `"command": `+string(commandJSON)) {
		t.Fatalf("verify manual snippet lost resolved absolute command: %+v", e)
	}
	if err := os.Remove(peerSiblingPath(home)); err != nil {
		t.Fatal(err)
	}
	r, err = Verify(env, VerifyOptions{Preset: PresetStandalone, Capabilities: []Capability{CapMCP}})
	if err != nil {
		t.Fatal(err)
	}
	if e = mcpEntry(t, r); !strings.Contains(e.Message, "plan again") || strings.Contains(e.Message, `"command"`) {
		t.Fatalf("missing command fabricated a snippet: %+v", e)
	}
}
