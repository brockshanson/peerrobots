package harness

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func writeAgentDef(t *testing.T, dir, agentType, frontmatter string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\n" + frontmatter + "\n---\n\n<role>test</role>\n"
	if err := os.WriteFile(filepath.Join(dir, agentType+".md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadAgentDefinition_Unrestricted(t *testing.T) {
	dir := t.TempDir()
	writeAgentDef(t, dir, "critic", "name: critic\ndescription: \"critical\"")

	def, err := LoadAgentDefinition(dir, "critic")
	if err != nil {
		t.Fatalf("LoadAgentDefinition: %v", err)
	}
	if def.Restricted {
		t.Fatalf("expected unrestricted (no tools: line), got Restricted=true Tools=%v", def.Tools)
	}
	if def.Closure != ClosedAllowlist {
		t.Fatalf("Closure = %q, want %q for an agent definition file", def.Closure, ClosedAllowlist)
	}
}

func TestLoadAgentDefinition_Restricted(t *testing.T) {
	dir := t.TempDir()
	writeAgentDef(t, dir, "lean-worker", "name: lean-worker\ntools: Read, Grep, Glob")

	def, err := LoadAgentDefinition(dir, "lean-worker")
	if err != nil {
		t.Fatalf("LoadAgentDefinition: %v", err)
	}
	if !def.Restricted {
		t.Fatalf("expected restricted, got unrestricted")
	}
	if def.Closure != ClosedAllowlist {
		t.Fatalf("Closure = %q, want %q for an agent definition file", def.Closure, ClosedAllowlist)
	}
	want := []string{"Read", "Grep", "Glob"}
	if len(def.Tools) != len(want) {
		t.Fatalf("Tools = %v, want %v", def.Tools, want)
	}
	for i, w := range want {
		if def.Tools[i] != w {
			t.Fatalf("Tools[%d] = %q, want %q", i, def.Tools[i], w)
		}
	}
}

func TestLoadAgentDefinition_Missing(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadAgentDefinition(dir, "nonexistent"); err == nil {
		t.Fatal("expected an error for a missing agent definition, got nil")
	}
}

func TestDeriveCeiling_NoBashNoWrite(t *testing.T) {
	def := &AgentDefinition{Type: "lean-worker", Restricted: true, Closure: ClosedAllowlist, Tools: []string{"Read", "Grep", "Glob"}}
	ceil := DeriveCeiling(def)

	if ceil[fence.SlatFS].Mode != "readonly" || ceil[fence.SlatFS].Enforcement != fence.Enforced {
		t.Fatalf("fs = %+v, want readonly/enforced", ceil[fence.SlatFS])
	}
	if ceil[fence.SlatServices].Mode != "deny" || ceil[fence.SlatServices].Enforcement != fence.Enforced {
		t.Fatalf("services = %+v, want deny/enforced", ceil[fence.SlatServices])
	}
	if ceil[fence.SlatNet].Mode != "deny" || ceil[fence.SlatNet].Enforcement != fence.Enforced {
		t.Fatalf("net = %+v, want deny/enforced", ceil[fence.SlatNet])
	}
	if ceil[fence.SlatLedger].Mode != "none" || ceil[fence.SlatLedger].Enforcement != fence.Enforced {
		t.Fatalf("ledger = %+v, want none/enforced", ceil[fence.SlatLedger])
	}
	if ceil[fence.SlatSecrets].Enforcement != fence.Honor {
		t.Fatalf("secrets = %+v, want honor (never claimed enforced)", ceil[fence.SlatSecrets])
	}
	if !fence.IsComplete(fenceProfileFromCeiling(ceil)) {
		t.Fatal("derived ceiling is missing a slat")
	}
}

func TestDeriveCeiling_WithBashAndWrite(t *testing.T) {
	def := &AgentDefinition{Type: "handoff-worker", Restricted: true, Closure: ClosedAllowlist, Tools: []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash", "Git"}}
	ceil := DeriveCeiling(def)

	if ceil[fence.SlatFS].Mode != "live" || ceil[fence.SlatFS].Enforcement != fence.Honor {
		t.Fatalf("fs = %+v, want live/honor", ceil[fence.SlatFS])
	}
	if ceil[fence.SlatServices].Mode != "allow" || ceil[fence.SlatServices].Enforcement != fence.Honor {
		t.Fatalf("services = %+v, want allow/honor", ceil[fence.SlatServices])
	}
	if ceil[fence.SlatNet].Mode != "allow" || ceil[fence.SlatNet].Enforcement != fence.Honor {
		t.Fatalf("net = %+v, want allow/honor", ceil[fence.SlatNet])
	}
}

func TestDeriveCeiling_DelegationMatchesBash(t *testing.T) {
	for _, delegationTool := range []string{"Agent", "Task"} {
		t.Run(delegationTool, func(t *testing.T) {
			delegating := &AgentDefinition{Type: "delegating", Restricted: true, Closure: ClosedAllowlist, Tools: []string{delegationTool}}
			bash := &AgentDefinition{Type: "shell-bearing", Restricted: true, Closure: ClosedAllowlist, Tools: []string{"Bash"}}

			for _, slat := range []fence.Slat{fence.SlatServices, fence.SlatNet, fence.SlatLedger} {
				got, want := DeriveCeiling(delegating)[slat], DeriveCeiling(bash)[slat]
				if got.Mode != want.Mode || got.Enforcement != want.Enforcement {
					t.Fatalf("%s = mode=%q enforcement=%q, want Bash-equivalent mode=%q enforcement=%q", slat, got.Mode, got.Enforcement, want.Mode, want.Enforcement)
				}
			}
		})
	}
}

func TestDeriveCeiling_BashOnlyKeepsFSReadOnly(t *testing.T) {
	fs := DeriveCeiling(&AgentDefinition{
		Type: "shell-bearing", Restricted: true, Closure: ClosedAllowlist, Tools: []string{"Bash"},
	})[fence.SlatFS]
	if fs.Mode != "readonly" || fs.Enforcement != fence.Enforced {
		t.Fatalf("Bash-only fs = mode=%q enforcement=%q, want readonly/enforced", fs.Mode, fs.Enforcement)
	}
}

func TestDeriveCeiling_DelegationWidensFS(t *testing.T) {
	for _, tool := range []string{"Agent", "Task"} {
		t.Run(tool, func(t *testing.T) {
			fs := DeriveCeiling(&AgentDefinition{
				Type: "delegating", Restricted: true, Closure: ClosedAllowlist, Tools: []string{tool},
			})[fence.SlatFS]
			if fs.Mode != "live" || fs.Enforcement != fence.Honor {
				t.Fatalf("%s-only fs = mode=%q enforcement=%q, want live/honor", tool, fs.Mode, fs.Enforcement)
			}
		})
	}
}

// A tools wildcard means every tool, not a one-item allowlist whose unknown
// literal accidentally produces narrow enforced slats. Valid YAML quotes the
// wildcard; the reader continues accepting the legacy bare form as well.
func TestDeriveCeiling_ToolsWildcardIsUnrestricted(t *testing.T) {
	for _, tools := range []string{"*", `"*"`, `' * '`, `["*"]`} {
		t.Run(tools, func(t *testing.T) {
			dir := t.TempDir()
			writeAgentDef(t, dir, "all-tools", "name: all-tools\ntools: "+tools)

			def, err := LoadAgentDefinition(dir, "all-tools")
			if err != nil {
				t.Fatalf("LoadAgentDefinition: %v", err)
			}
			if !def.Restricted || len(def.Tools) != 1 || def.Tools[0] != "*" {
				t.Fatalf("parsed wildcard definition = %+v, want explicit wildcard allowlist", def)
			}
			ceil := DeriveCeiling(def)
			for _, slat := range fence.AllSlats {
				if got := ceil[slat].Enforcement; got != fence.Honor {
					t.Errorf("%s enforcement = %q, want honor for tools: %s", slat, got, tools)
				}
			}
			for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatServices, fence.SlatNet, fence.SlatLedger} {
				detail := *ceil[slat].Detail
				if !strings.Contains(detail, "wildcard *") {
					t.Errorf("%s Detail = %q, want wildcard named", slat, detail)
				}
			}
		})
	}
}

func TestDeriveCeiling_BuiltinExploreKeepsFSReadOnly(t *testing.T) {
	fs := DeriveCeiling(BuiltinAgentDefinitions["Explore"])[fence.SlatFS]
	if fs.Mode != "readonly" {
		t.Fatalf("Explore fs mode = %q, want readonly", fs.Mode)
	}
}

func TestAgentDefinition_DeniedDelegationAliases(t *testing.T) {
	for _, denied := range []string{"Agent", "Task"} {
		t.Run(denied, func(t *testing.T) {
			def := &AgentDefinition{Denied: []string{denied}}
			for _, tool := range []string{"Agent", "Task"} {
				if def.has(tool) {
					t.Errorf("Denied=%q still grants %q", denied, tool)
				}
			}
		})
	}
}

func TestDeriveCeiling_FSDetailDisclosesProviderTransmission(t *testing.T) {
	const clause = "read scope is the whole visible filesystem, and every byte read is transmitted to the provider."
	for _, tools := range [][]string{{"Read"}, {"Write"}, {"Bash"}, {"Agent"}} {
		def := &AgentDefinition{Type: "fs-disclosure", Restricted: true, Closure: ClosedAllowlist, Tools: tools}
		fs := DeriveCeiling(def)[fence.SlatFS]
		if fs.Detail == nil || !strings.Contains(strings.ToLower(string(*fs.Detail)), clause) {
			t.Errorf("tools=%v fs Detail omits transmission disclosure: %v", tools, fs.Detail)
		}
	}
}

func TestDeriveCeiling_Unrestricted(t *testing.T) {
	def := &AgentDefinition{Type: "critic", Restricted: false, Closure: ClosedAllowlist}
	ceil := DeriveCeiling(def)
	for _, slat := range fence.AllSlats {
		if ceil[slat].Enforcement != fence.Honor {
			t.Fatalf("slat %s = %+v, want honor for an unrestricted agent definition", slat, ceil[slat])
		}
	}
}

func TestDeriveCeiling_ClosureRegression(t *testing.T) {
	// These literals deliberately duplicate DeriveCeiling's closed-allowlist
	// output. A derived expectation would pass if Closure accidentally
	// downgraded the harness path along with the open-denylist path.
	closed := &AgentDefinition{
		Type:       "lean-worker",
		Restricted: true,
		Closure:    ClosedAllowlist,
		Tools:      []string{"Read", "Grep", "Glob"},
		Source:     SourceProject,
		SourcePath: ".claude/agents/lean-worker.md",
	}
	wantClosed := fence.Ceiling{
		fence.SlatFS: {Mode: "readonly", Enforcement: fence.Enforced,
			Detail: fence.Detail("tools: allowlist has no Write/Edit/NotebookEdit, Agent, or Task — direct tool absence sample-ref0109 probe-verified; delegation exclusion is a conservative derivation. Read scope is the whole visible filesystem, and every byte read is transmitted to the provider. [source: project agent definition .claude/agents/lean-worker.md — file-derived]")},
		fence.SlatServices: {Mode: "deny", Enforcement: fence.Enforced,
			Detail: fence.Detail("tools: allowlist has no Bash — sample-ref0109 probe-verified [source: project agent definition .claude/agents/lean-worker.md — file-derived]")},
		fence.SlatNet: {Mode: "deny", Enforcement: fence.Enforced,
			Detail: fence.Detail("tools: allowlist has no Bash, WebFetch, or WebSearch — extension of the app probe, not independently measured [source: project agent definition .claude/agents/lean-worker.md — file-derived]")},
		fence.SlatLedger: {Mode: "none", Enforcement: fence.Enforced,
			Detail: fence.Detail("tools: allowlist has no Bash — extension of the app probe, not independently measured [source: project agent definition .claude/agents/lean-worker.md — file-derived]")},
		fence.SlatSecrets: {Mode: "inherit", Enforcement: fence.Honor, HonorReason: fence.ReasonUnbuilt,
			Detail: fence.Detail("secrets exposure depends on settings.json deny rules, not the tools: allowlist — never claimed enforced by this package [source: project agent definition .claude/agents/lean-worker.md — file-derived]")},
	}
	if got := DeriveCeiling(closed); !reflect.DeepEqual(got, wantClosed) {
		t.Fatalf("closed allowlist ceiling changed:\n got: %#v\nwant: %#v", got, wantClosed)
	}

	open := &AgentDefinition{
		Type:       "claude",
		Restricted: true,
		Closure:    OpenDenylist,
		Denied:     []string{"Bash", "Write", "Edit", "NotebookEdit", "WebSearch", "WebFetch"},
	}
	gotOpen := DeriveCeiling(open)
	for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatServices, fence.SlatNet, fence.SlatLedger} {
		profile := gotOpen[slat]
		if profile.Enforcement != fence.Honor {
			t.Fatalf("open denylist %s = %+v, want honor: tool absence is not structural in an open world", slat, profile)
		}
		if profile.Detail == nil || !strings.Contains(*profile.Detail, "open denylist") {
			t.Fatalf("open denylist %s detail must name the downgrade reason, got %v", slat, profile.Detail)
		}
	}
}

func TestDeriveCeiling_ClosureIsRequired(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("DeriveCeiling accepted a definition with no explicit Closure")
		}
	}()
	DeriveCeiling(&AgentDefinition{Type: "missing-closure", Restricted: true, Tools: []string{"Read"}})
}

func TestBuiltinAgentDefinitions_DeclareClosedAllowlist(t *testing.T) {
	for name, def := range BuiltinAgentDefinitions {
		if def.Closure != ClosedAllowlist {
			t.Fatalf("built-in %q Closure = %q, want explicit %q", name, def.Closure, ClosedAllowlist)
		}
	}
}

func fenceProfileFromCeiling(ceil fence.Ceiling) fence.Profile {
	p := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		p[slat] = ceil[slat]
	}
	return p
}
