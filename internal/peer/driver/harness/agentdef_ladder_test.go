package harness

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestResolveAgentDefinition_ProjectWinsOverHome(t *testing.T) {
	project, home := t.TempDir(), t.TempDir()
	writeAgentDef(t, project, "researcher", "name: researcher\ntools: Read, Grep")
	writeAgentDef(t, home, "researcher", "name: researcher\ntools: Read, Grep, Glob, Bash")

	def, attempts, err := ResolveAgentDefinition("researcher", ResolveOptions{ProjectAgentsDir: project, HomeAgentsDir: home})
	if err != nil {
		t.Fatalf("ResolveAgentDefinition: %v", err)
	}
	if def.Source != SourceProject {
		t.Fatalf("Source = %q, want %q", def.Source, SourceProject)
	}
	if def.has("Bash") {
		t.Fatal("resolved the HOME definition (it has Bash); the project definition must win")
	}
	if len(attempts) != 1 {
		t.Fatalf("attempts = %v, want exactly the one resolving lookup", attempts)
	}
}

func TestResolveAgentDefinition_HomeRung(t *testing.T) {
	project, home := t.TempDir(), t.TempDir()
	writeAgentDef(t, home, "lean-worker", "name: lean-worker\ntools: Read, Grep, Glob")

	def, attempts, err := ResolveAgentDefinition("lean-worker", ResolveOptions{ProjectAgentsDir: project, HomeAgentsDir: home})
	if err != nil {
		t.Fatalf("ResolveAgentDefinition: %v", err)
	}
	if def.Source != SourceUserHome {
		t.Fatalf("Source = %q, want %q", def.Source, SourceUserHome)
	}
	if !def.Restricted || def.has("Bash") {
		t.Fatalf("home definition not parsed: %+v", def)
	}
	ceil := DeriveCeiling(def)
	if ceil[fence.SlatServices].Enforcement != fence.Enforced {
		t.Fatalf("services = %+v, want enforced — a home file is file-derived, same weight as a project file", ceil[fence.SlatServices])
	}
	if got := *ceil[fence.SlatServices].Detail; !strings.Contains(got, "user-global") || !strings.Contains(got, "file-derived") {
		t.Fatalf("Detail must name the rung and its weight, got %q", got)
	}
	if len(attempts) != 2 {
		t.Fatalf("attempts = %v, want the failed project lookup and the resolving home lookup", attempts)
	}
}

func TestResolveAgentDefinition_HomeSymlinkFollowed(t *testing.T) {
	project, home, store := t.TempDir(), t.TempDir(), t.TempDir()
	writeAgentDef(t, store, "web-worker", "name: web-worker\ntools: WebSearch, WebFetch")
	if err := os.Symlink(filepath.Join(store, "web-worker.md"), filepath.Join(home, "web-worker.md")); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}

	def, _, err := ResolveAgentDefinition("web-worker", ResolveOptions{ProjectAgentsDir: project, HomeAgentsDir: home})
	if err != nil {
		t.Fatalf("ResolveAgentDefinition through a symlink: %v", err)
	}
	if !def.has("WebSearch") {
		t.Fatalf("symlinked definition not read: %+v", def)
	}
	ceil := DeriveCeiling(def)
	if ceil[fence.SlatFS].Mode != "readonly" || ceil[fence.SlatFS].Enforcement != fence.Enforced {
		t.Fatalf("fs = %+v, want readonly/enforced", ceil[fence.SlatFS])
	}
	if ceil[fence.SlatNet].Mode != "allow" {
		t.Fatalf("net = %+v, want allow (WebSearch/WebFetch granted)", ceil[fence.SlatNet])
	}
}

func TestResolveAgentDefinition_BuiltinRung(t *testing.T) {
	project, home := t.TempDir(), t.TempDir()

	def, attempts, err := ResolveAgentDefinition("Explore", ResolveOptions{ProjectAgentsDir: project, HomeAgentsDir: home})
	if err != nil {
		t.Fatalf("ResolveAgentDefinition: %v", err)
	}
	if def.Source != SourceBuiltin {
		t.Fatalf("Source = %q, want %q", def.Source, SourceBuiltin)
	}
	if def.has("Write") || def.has("Edit") || def.has("NotebookEdit") {
		t.Fatal("Explore's built-in entry must deny the write tools")
	}
	if !def.has("Bash") {
		t.Fatal("Explore's built-in entry is subtractive — Bash is NOT in the denied set, so it must read as granted")
	}
	ceil := DeriveCeiling(def)
	if ceil[fence.SlatFS].Mode != "readonly" {
		t.Fatalf("fs mode = %q, want readonly — the built-in rung must still narrow the mode", ceil[fence.SlatFS].Mode)
	}
	for _, slat := range fence.AllSlats {
		if ceil[slat].Enforcement != fence.Honor {
			t.Fatalf("slat %s = %+v, want honor — nothing derived from the documentation-only table may claim enforced", slat, ceil[slat])
		}
	}
	if got := *ceil[fence.SlatFS].Detail; !strings.Contains(got, "DOCUMENTATION-DERIVED") {
		t.Fatalf("built-in Detail must say it is documentation-derived, got %q", got)
	}
	if len(attempts) != 3 {
		t.Fatalf("attempts = %v, want all three rungs named", attempts)
	}
}

func TestResolveAgentDefinition_BuiltinTableIsNotMutable(t *testing.T) {
	def, _, err := ResolveAgentDefinition("statusline-setup", ResolveOptions{ProjectAgentsDir: t.TempDir(), HomeAgentsDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	def.Tools = append(def.Tools, "Bash")
	if BuiltinAgentDefinitions["statusline-setup"].has("Bash") {
		t.Fatal("mutating a returned definition leaked into the package-level built-in table")
	}
}

func TestResolveAgentDefinition_UnknownNamesAllThreeAttempts(t *testing.T) {
	project, home := t.TempDir(), t.TempDir()
	_, attempts, err := ResolveAgentDefinition("no-such-agent", ResolveOptions{ProjectAgentsDir: project, HomeAgentsDir: home})
	if err == nil {
		t.Fatal("expected an error for a type on no rung")
	}
	if len(attempts) != 3 {
		t.Fatalf("attempts = %v, want three", attempts)
	}

	d := New(Config{AgentType: "no-such-agent", Path: LaunchAgentTool, AgentsDir: project, HomeAgentsDir: home})
	ceil, prov, err := d.CeilingWithProvenance()
	if err != nil {
		t.Fatal(err)
	}
	if prov.Resolved {
		t.Fatal("Provenance.Resolved must be false for an unresolvable type")
	}
	for _, slat := range fence.AllSlats {
		if ceil[slat].Enforcement != fence.Honor {
			t.Fatalf("slat %s must be honor when nothing resolved, got %+v", slat, ceil[slat])
		}
	}
	detail := *ceil[fence.SlatFS].Detail
	for _, want := range []string{"project", "user-home", "built-in table"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("Detail must name the %q lookup; got %q", want, detail)
		}
	}
}

func TestResolveAgentDefinition_HomeRungDisabled(t *testing.T) {
	_, attempts, err := ResolveAgentDefinition("lean-worker", ResolveOptions{
		ProjectAgentsDir: t.TempDir(),
		HomeAgentsDir:    DisableHomeAgentsDir,
		Builtins:         map[string]*AgentDefinition{},
	})
	if err == nil {
		t.Fatal("expected no resolution with the home rung disabled and an empty built-in table")
	}
	if !strings.Contains(strings.Join(attempts, "; "), "user-home lookup disabled") {
		t.Fatalf("attempts must record the disabled rung, got %v", attempts)
	}
}

func TestMintOnPreToolUse_ResolvesAgentsDirAgainstPayloadCwd(t *testing.T) {
	root := t.TempDir()
	sessionCwd := filepath.Join(root, "session-repo")
	writeAgentDef(t, filepath.Join(sessionCwd, DefaultAgentsDir), "lean-worker", "name: lean-worker\ntools: Read, Grep, Glob")

	t.Chdir(t.TempDir())

	opts := MintOptions{
		RegistryRoot:  filepath.Join(root, "registry"),
		BlobRoot:      filepath.Join(root, "blobs"),
		EnvelopeRoot:  filepath.Join(root, "envelopes"),
		LogDir:        filepath.Join(root, "events"),
		PendingRoot:   filepath.Join(root, "pending"),
		HarvestRoot:   filepath.Join(root, "harvest"),
		HomeAgentsDir: DisableHomeAgentsDir,
		Stderr:        io.Discard,
	}
	opts.Payload.SessionID = "sess-cwd"
	opts.Payload.Cwd = sessionCwd
	opts.Payload.ToolName = "Agent"
	opts.Payload.ToolInput.SubagentType = "lean-worker"
	opts.Payload.ToolInput.Prompt = "do the thing"

	result, err := MintOnPreToolUse(opts)
	if err != nil {
		t.Fatalf("MintOnPreToolUse: %v", err)
	}
	if !result.Allowed {
		t.Fatalf("expected allow, got refusal: %s", result.DenyReason)
	}

	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Fence[fence.SlatServices].Enforcement != fence.Enforced {
		t.Fatalf("services = %+v, want enforced — the definition under the PAYLOAD's cwd must have resolved", row.Fence[fence.SlatServices])
	}
	if got := *row.Fence[fence.SlatServices].Detail; !strings.Contains(got, sessionCwd) {
		t.Fatalf("Detail must name the resolved path under the payload cwd, got %q", got)
	}
}
