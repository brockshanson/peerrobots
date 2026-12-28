package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

var downgradableSlats = []fence.Slat{fence.SlatFS, fence.SlatServices, fence.SlatNet, fence.SlatLedger}

var narrowModes = map[fence.Slat]string{
	fence.SlatFS:       "readonly",
	fence.SlatServices: "deny",
	fence.SlatNet:      "deny",
	fence.SlatLedger:   "none",
}

func projectDef(tools ...string) *AgentDefinition {
	return &AgentDefinition{
		Type: "mcp-probe", Restricted: true, Closure: ClosedAllowlist,
		Tools: tools, Source: SourceProject, SourcePath: ".claude/agents/mcp-probe.md",
	}
}

func assertMCPDowngraded(t *testing.T, ceil fence.Ceiling, wantNamed ...string) {
	t.Helper()
	for _, slat := range downgradableSlats {
		p := ceil[slat]
		if p.Mode != narrowModes[slat] {
			t.Errorf("%s mode = %q, want %q (the downgrade changes enforcement, not posture)", slat, p.Mode, narrowModes[slat])
		}
		if p.Enforcement != fence.Honor {
			t.Errorf("%s enforcement = %q, want honor: an MCP tool can breach it", slat, p.Enforcement)
		}
		if p.HonorReason != fence.ReasonUnbuilt {
			t.Errorf("%s HonorReason = %q, want %q", slat, p.HonorReason, fence.ReasonUnbuilt)
		}
		if p.Detail == nil {
			t.Fatalf("%s Detail is nil", slat)
		}
		d := *p.Detail
		if !strings.Contains(d, "an MCP tool can breach this limit") {
			t.Errorf("%s Detail must say an MCP tool can breach this limit, got %q", slat, d)
		}
		for _, name := range wantNamed {
			if !strings.Contains(d, name) {
				t.Errorf("%s Detail must name MCP tool %q, got %q", slat, name, d)
			}
		}
	}
	if ceil[fence.SlatSecrets].Enforcement != fence.Honor {
		t.Errorf("secrets = %+v, want honor", ceil[fence.SlatSecrets])
	}
	if findings := fence.CheckHonorReasons(ceil); len(findings) != 0 {
		t.Errorf("honor_reason findings: %v", findings)
	}
}

func TestDeriveCeiling_MCP_ReadGrepOnlyUnchanged(t *testing.T) {
	ceil := DeriveCeiling(projectDef("Read", "Grep"))
	for _, slat := range downgradableSlats {
		p := ceil[slat]
		if p.Mode != narrowModes[slat] || p.Enforcement != fence.Enforced {
			t.Errorf("%s = %+v, want %s/enforced", slat, p, narrowModes[slat])
		}
		if p.Detail != nil && strings.Contains(*p.Detail, "an MCP tool can breach this limit") {
			t.Errorf("%s Detail carries the MCP clause with no MCP tool present: %q", slat, *p.Detail)
		}
	}
}

func TestDeriveCeiling_MCP_OneToolDowngrades(t *testing.T) {
	ceil := DeriveCeiling(projectDef("Read", "Grep", "mcp__claude_ai_ExampleCatalog__search"))
	assertMCPDowngraded(t, ceil, "mcp__claude_ai_ExampleCatalog__search")
}

func TestDeriveCeiling_MCP_GrantForms(t *testing.T) {
	for _, tool := range []string{"MCP__fff__grep", "Mcp__Fff__Grep", "mcp__fff", "mcp__fff__*"} {
		t.Run(tool, func(t *testing.T) {
			assertMCPDowngraded(t, DeriveCeiling(projectDef("Read", tool)), tool)
		})
	}
}

func TestDeriveCeiling_MCP_NamesEveryTool(t *testing.T) {
	ceil := DeriveCeiling(projectDef("Read", "mcp__fff__grep", "Glob", "mcp__claude_ai_ExampleCatalog__graph_write"))
	assertMCPDowngraded(t, ceil, "mcp__fff__grep", "mcp__claude_ai_ExampleCatalog__graph_write")
}

func TestDeriveCeiling_MCP_PrefixOnly(t *testing.T) {
	ceil := DeriveCeiling(projectDef("Read", "notmcp__x", "mcp"))
	for _, slat := range downgradableSlats {
		if ceil[slat].Enforcement != fence.Enforced {
			t.Errorf("%s = %+v, want enforced (no mcp__-prefixed tool present)", slat, ceil[slat])
		}
	}
}

func TestDeriveCeiling_MCP_SubtractiveFormDowngrades(t *testing.T) {
	def := &AgentDefinition{
		Type: "explore-like", Restricted: true, Closure: ClosedAllowlist,
		Denied: []string{"Bash", "Write", "Edit", "NotebookEdit", "WebFetch", "WebSearch"},
		Source: SourceProject, SourcePath: ".claude/agents/explore-like.md",
	}
	ceil := DeriveCeiling(def)
	wantModes := map[fence.Slat]string{
		fence.SlatFS:       "live",
		fence.SlatServices: "allow",
		fence.SlatNet:      "allow",
		fence.SlatLedger:   "write",
	}
	for slat, wantMode := range wantModes {
		p := ceil[slat]
		if p.Mode != wantMode || p.Enforcement != fence.Honor {
			t.Errorf("%s = %+v, want %s/honor from the un-denied Agent/Task grant", slat, p, wantMode)
		}
		if p.Detail == nil || !strings.Contains(*p.Detail, "subtractive form admits every mcp__ tool") || !strings.Contains(*p.Detail, "an MCP tool can breach this limit") {
			t.Errorf("%s Detail must retain MCP reach despite the broad posture, got %v", slat, p.Detail)
		}
	}
}

func TestDeriveCeiling_MCP_FromAgentFile(t *testing.T) {
	dir := t.TempDir()
	body := "---\nname: simplicity-evaluator\ntools: Read, Grep, Glob, mcp__fff__grep, mcp__fff__find_files\n---\nbody\n"
	if err := os.WriteFile(filepath.Join(dir, "simplicity-evaluator.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	def, _, err := ResolveAgentDefinition("simplicity-evaluator", ResolveOptions{ProjectAgentsDir: dir, HomeAgentsDir: DisableHomeAgentsDir})
	if err != nil {
		t.Fatalf("ResolveAgentDefinition: %v", err)
	}
	assertMCPDowngraded(t, DeriveCeiling(def), "mcp__fff__grep", "mcp__fff__find_files")
}
