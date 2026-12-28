package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func TestClaudeRegistrationIsolatedProfileAndVisibleOutcomes(t *testing.T) {
	home := t.TempDir()
	profile := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", profile)
	sim := claudeSim()
	env := testEnvSim(t, home, map[string]*hostSim{"claude": sim})
	env.Getenv = func(k string) string {
		if k == "CLAUDE_CONFIG_DIR" {
			return profile
		}
		return ""
	}
	command, _ := env.LookPath("claude")
	fakecli.Install(t, home, "claude", fakecli.Config{ExitCode: 91, Responses: []fakecli.Response{
		fakecli.ForArg(0, "--version", "2.1.239\n", 0),
		{ArgIndex: 1, ArgEquals: "list", ProbeEnv: "CLAUDE_CONFIG_DIR", ProbeSuffix: "installed", IfPresent: "[{\"id\":\"peer@peerrobots\",\"enabled\":true}]\n", IfAbsent: "[]\n"},
		{ArgIndex: 1, ArgEquals: "marketplace", WriteEnv: "CLAUDE_CONFIG_DIR", WriteSuffix: "marketplace", WriteArg: fakecli.Arg(3)},
		{ArgIndex: 1, ArgEquals: "install", Stdout: "installed\n", WriteEnv: "CLAUDE_CONFIG_DIR", WriteSuffix: "installed", WriteText: "installed\n"},
	}})
	oldRun := env.Run
	env.Run = func(name string, args ...string) ([]byte, error) {
		if name == command {
			return DefaultEnv().Run(name, args...)
		}
		return oldRun(name, args...)
	}
	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := BuildPlan(env, d, PresetClaude)
	if err != nil {
		t.Fatal(err)
	}
	reg := stepByID(t, pl, "bridge.claude.register")
	if reg.Manual || reg.Effect != EffectCreate {
		t.Fatalf("fresh registration hidden in plan: %+v", reg)
	}
	r, err := Apply(env, pl, ApplyOptions{})
	if err != nil {
		t.Fatalf("apply: %v %+v", err, r.Entries)
	}
	e := entryFor(t, r, reg.ID)
	if e.Outcome != OutcomeApplied || !strings.Contains(e.Message, "installer ran") {
		t.Fatalf("new registration invisible: %+v", e)
	}
	marketplace, err := os.ReadFile(filepath.Join(profile, "marketplace"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(marketplace)), profile+string(os.PathSeparator)) {
		t.Fatalf("installer escaped profile: %s", marketplace)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Fatalf("default profile touched: %v", err)
	}
	for _, target := range mcpEntry(t, r).Targets {
		if !strings.HasPrefix(target.Path, profile+string(os.PathSeparator)) {
			t.Fatalf("receipt escaped profile: %+v", target)
		}
	}
	before, _ := os.Stat(filepath.Join(profile, "installed"))
	d, err = Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	pl, err = BuildPlan(env, d, PresetClaude)
	if err != nil {
		t.Fatal(err)
	}
	reg = stepByID(t, pl, "bridge.claude.register")
	if reg.Effect != EffectNone || !strings.Contains(reg.Summary, "no change") {
		t.Fatalf("matching registration hidden in plan: %+v", reg)
	}
	r, err = Apply(env, pl, ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	e = entryFor(t, r, reg.ID)
	if e.Outcome != OutcomeUnchanged || !strings.Contains(e.Message, "matched-existing registration; no-op") {
		t.Fatalf("matching receipt dishonest: %+v", e)
	}
	after, _ := os.Stat(filepath.Join(profile, "installed"))
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("matching registration rewrote host state")
	}
	manual := mcpStep(env, d)
	if !manual.Manual || manual.Effect != EffectNone || !strings.Contains(manual.Because, "manual") {
		t.Fatalf("manual MCP path hidden: %+v", manual)
	}
	pl.Steps = []Step{manual}
	if err := pl.Freeze(); err != nil {
		t.Fatal(err)
	}
	r, err = Apply(env, pl, ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if e = entryFor(t, r, manual.ID); e.Outcome != OutcomeSkippedManual || !strings.Contains(e.Message, "Add to your MCP client's configuration") {
		t.Fatalf("manual receipt dishonest: %+v", e)
	}
	t.Logf("isolated profile=%s; fresh installer state=%s; matched-existing mtime stable; manual skipped", profile, strings.TrimSpace(string(marketplace)))
}
