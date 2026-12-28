package setup

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
)

func buildFor(t *testing.T, p Preset, commands, outputs map[string]string) (Env, Detection, Plan) {
	t.Helper()
	home := t.TempDir()
	env := testEnv(t, home, commands, outputs)
	// A plan must never depend on the operator's real MCP config; point
	// mcpinstall at a path inside the temp home.
	getenv := env.Getenv
	env.Getenv = func(k string) string {
		if k == "PEER_MCP_DOTFILES_CONFIG" {
			return home + "/servers.json"
		}
		return getenv(k)
	}
	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := BuildPlan(env, d, p)
	if err != nil {
		t.Fatal(err)
	}
	return env, d, pl
}

func stepByID(t *testing.T, pl Plan, id string) Step {
	t.Helper()
	for _, s := range pl.Steps {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("plan has no step %q; steps are %v", id, stepIDs(pl))
	return Step{}
}

func stepIDs(pl Plan) []string {
	var out []string
	for _, s := range pl.Steps {
		out = append(out, s.ID)
	}
	return out
}

func TestEveryPresetPlans(t *testing.T) {
	for _, p := range KnownPresets() {
		p := p
		t.Run(string(p), func(t *testing.T) {
			commands := map[string]string{}
			outputs := map[string]string{}
			for id, s := range pluginpkg.Surfaces {
				commands[s.Command] = "/usr/bin/" + s.Command
				outputs["/usr/bin/"+s.Command] = "test-version-" + id
			}
			_, _, pl := buildFor(t, p, commands, outputs)
			if len(pl.Steps) == 0 {
				t.Fatal("preset produced no steps")
			}
			for _, c := range pl.Capabilities {
				found := false
				for _, s := range pl.Steps {
					if s.Capability == c {
						found = true
					}
				}
				if !found {
					t.Errorf("capability %q is in the plan but produced no step", c)
				}
			}
		})
	}
}

func TestPlanDigestIsStable(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	env.Getenv = func(k string) string {
		if k == "PEER_MCP_DOTFILES_CONFIG" {
			return home + "/servers.json"
		}
		return ""
	}
	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	a, err := BuildPlan(env, d, PresetStandalone)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		b, err := BuildPlan(env, d, PresetStandalone)
		if err != nil {
			t.Fatal(err)
		}
		if a.Digest != b.Digest {
			t.Fatalf("identical plans hashed differently on iteration %d: %s vs %s", i, a.Digest, b.Digest)
		}
	}
	if a.Digest == "" {
		t.Fatal("plan digest is empty; BuildPlan must freeze the artifact")
	}
}

func TestPlanDigestDetectsTampering(t *testing.T) {
	_, _, pl := buildFor(t, PresetStandalone, nil, nil)
	raw, err := json.Marshal(pl)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPlan(raw); err != nil {
		t.Fatalf("a freshly written plan must load: %v", err)
	}

	var tampered map[string]any
	if err := json.Unmarshal(raw, &tampered); err != nil {
		t.Fatal(err)
	}
	steps, _ := tampered["steps"].([]any)
	if len(steps) == 0 {
		t.Fatal("plan has no steps to tamper with")
	}
	first, _ := steps[0].(map[string]any)
	first["effect"] = string(EffectModify)
	first["summary"] = "quietly do something else"

	edited, err := json.Marshal(tampered)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPlan(edited); !errors.Is(err, ErrPlanTampered) {
		t.Fatalf("LoadPlan accepted an edited plan (err = %v); apply would then execute a plan nobody approved", err)
	}
}

func TestLoadPlanRejectsForeignArtifactVersion(t *testing.T) {
	_, _, pl := buildFor(t, PresetStandalone, nil, nil)
	pl.SetupPlanVersion = "99.0.0"
	raw, err := json.Marshal(pl)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPlan(raw); !errors.Is(err, ErrPlanVersion) {
		t.Fatalf("LoadPlan accepted artifact version 99.0.0 (err = %v)", err)
	}
}

func TestRuntimeStepIsAlwaysManual(t *testing.T) {
	for _, present := range []bool{false, true} {
		commands := map[string]string{}
		outputs := map[string]string{}
		if present {
			commands["peer"] = "/usr/local/bin/peer"
			outputs["/usr/local/bin/peer"] = `{"version":"v0.30.0","commit":"abc","dirty":false}`
		}
		_, _, pl := buildFor(t, PresetStandalone, commands, outputs)
		s := stepByID(t, pl, "runtime.peer")
		if !s.Manual {
			t.Errorf("runtime step is not manual (peer present = %v); peer-setup must never install the runtime", present)
		}
		if s.Effect != EffectNone {
			t.Errorf("runtime step effect = %q, want none", s.Effect)
		}
	}
}

func TestAbsentHostBridgeStepIsManualAndInert(t *testing.T) {
	_, _, pl := buildFor(t, PresetClaude, nil, nil)
	s := stepByID(t, pl, "bridge.claude")
	if !s.Manual || s.Effect != EffectNone {
		t.Fatalf("bridge step for an absent host = %+v; want manual with no effect", s)
	}
	if !strings.Contains(s.Because, "absent") {
		t.Errorf("step reason %q does not name the detected state", s.Because)
	}
}

func TestMatchingBridgeIsANoOpStep(t *testing.T) {
	home := t.TempDir()
	plantBridge(t, home, ".claude", currentDoc(t, "claude"))
	env := testEnv(t, home,
		map[string]string{"claude": "/usr/bin/claude"},
		map[string]string{"/usr/bin/claude": "2.1.238"})
	env.Getenv = func(k string) string {
		if k == "PEER_MCP_DOTFILES_CONFIG" {
			return home + "/servers.json"
		}
		return ""
	}
	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := BuildPlan(env, d, PresetClaude)
	if err != nil {
		t.Fatal(err)
	}
	s := stepByID(t, pl, "bridge.claude")
	if s.Effect != EffectNone {
		t.Fatalf("bridge step effect = %q against an already-matching install; want none", s.Effect)
	}
}

func TestStaleBridgePlansAReplacement(t *testing.T) {
	home := t.TempDir()
	plantBridge(t, home, ".claude", validDoc("0.9.0", true))
	env := testEnv(t, home,
		map[string]string{"claude": "/usr/bin/claude"},
		map[string]string{"/usr/bin/claude": "2.1.238"})
	env.Getenv = func(k string) string {
		if k == "PEER_MCP_DOTFILES_CONFIG" {
			return home + "/servers.json"
		}
		return ""
	}
	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := BuildPlan(env, d, PresetClaude)
	if err != nil {
		t.Fatal(err)
	}
	s := stepByID(t, pl, "bridge.claude")
	if s.Effect != EffectModify {
		t.Fatalf("bridge step effect = %q against a stale install; want modify", s.Effect)
	}
	if !strings.Contains(s.Because, "skew") {
		t.Errorf("step reason %q does not name the skew that justified it", s.Because)
	}
}

func TestCodexPlansThroughTheCheckedInTree(t *testing.T) {
	_, _, pl := buildFor(t, PresetCodex,
		map[string]string{"codex": "/usr/bin/codex"},
		map[string]string{"/usr/bin/codex": "codex-cli 0.146.0"})
	s := stepByID(t, pl, "bridge.codex")
	if s.Kind != "plugin_tree_install" {
		t.Fatalf("codex bridge step kind = %q, want plugin_tree_install", s.Kind)
	}
	if s.Because != pluginpkg.HandMaintainedHosts["codex"] {
		t.Errorf("step reason = %q, want the HandMaintainedHosts reason verbatim", s.Because)
	}
}

func TestRecommendSmallestPreset(t *testing.T) {
	cases := []struct {
		name  string
		hosts []HostDetection
		want  Preset
	}{
		{"no hosts", nil, PresetStandalone},
		{"claude only", []HostDetection{{ID: "claude", State: StatePresent}}, PresetClaude},
		{"codex only", []HostDetection{{ID: "codex", State: StatePresent}}, PresetCodex},
		{"agy only has no preset of its own", []HostDetection{{ID: "agy", State: StatePresent}}, PresetStandalone},
		{"two hosts", []HostDetection{
			{ID: "claude", State: StatePresent},
			{ID: "codex", State: StatePresent},
		}, PresetAllHosts},
		{"absent hosts do not count", []HostDetection{
			{ID: "claude", State: StateAbsent},
			{ID: "codex", State: StateAbsent},
		}, PresetStandalone},
	}
	for _, tc := range cases {
		got, reason := Recommend(Detection{Hosts: tc.hosts})
		if got != tc.want {
			t.Errorf("%s: recommended %q, want %q (reason: %s)", tc.name, got, tc.want, reason)
		}
		if reason == "" {
			t.Errorf("%s: recommendation carries no reason", tc.name)
		}
	}
}

func TestAllHostsIncludesOnlyPresentHosts(t *testing.T) {
	d := Detection{Hosts: []HostDetection{
		{ID: "claude", State: StatePresent},
		{ID: "codex", State: StatePresent},
		{ID: "agy", State: StateAbsent},
	}}
	caps := CapabilitiesFor(PresetAllHosts, d)
	has := func(c Capability) bool {
		for _, x := range caps {
			if x == c {
				return true
			}
		}
		return false
	}
	if !has(CapBridgeClaude) || !has(CapBridgeCodex) {
		t.Errorf("all-hosts capabilities %v omit a present host", caps)
	}
	if has(CapBridgeAgy) {
		t.Errorf("all-hosts capabilities %v include a bridge for an absent host", caps)
	}
	if has(Capability("beads")) {
		t.Errorf("all-hosts capabilities %v include private Beads reachability", caps)
	}
}

func TestNonAllHostsPresetsDoNotDependOnDetection(t *testing.T) {
	empty := Detection{}
	full := Detection{Hosts: []HostDetection{
		{ID: "claude", State: StatePresent},
		{ID: "codex", State: StatePresent},
	}}
	for _, p := range []Preset{PresetStandalone, PresetClaude, PresetCodex} {
		a := CapabilitiesFor(p, empty)
		b := CapabilitiesFor(p, full)
		if len(a) != len(b) {
			t.Errorf("preset %q resolved differently against different worlds: %v vs %v", p, a, b)
			continue
		}
		for i := range a {
			if a[i] != b[i] {
				t.Errorf("preset %q resolved differently against different worlds: %v vs %v", p, a, b)
				break
			}
		}
	}
}

func TestParsePreset(t *testing.T) {
	for _, p := range KnownPresets() {
		if got, err := ParsePreset(string(p)); err != nil || got != p {
			t.Errorf("ParsePreset(%q) = %q, %v", p, got, err)
		}
	}
	if _, err := ParsePreset("everything"); err == nil {
		t.Error("ParsePreset accepted an unknown preset")
	}
}

func TestPlanRecordsOverriddenRecommendation(t *testing.T) {
	_, _, pl := buildFor(t, PresetAllHosts, nil, nil)
	if pl.Preset != PresetAllHosts {
		t.Fatalf("plan preset = %q", pl.Preset)
	}
	if pl.Recommended != PresetStandalone {
		t.Fatalf("recommended = %q, want standalone on an empty machine", pl.Recommended)
	}
	if pl.RecommendedReason == "" {
		t.Error("plan carries no reason for the recommendation it overrode")
	}
}
