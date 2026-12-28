package setup

import (
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

type jsonSchema struct {
	Required   []string              `json:"required"`
	Properties map[string]any        `json:"properties"`
	Defs       map[string]jsonSchema `json:"$defs"`
}

func loadSchema(t *testing.T) jsonSchema {
	t.Helper()
	raw, err := os.ReadFile("../../../schemas/setup-plan.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var s jsonSchema
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func marshalledKeys(t *testing.T, v any) []string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func schemaKeys(t *testing.T, s jsonSchema) []string {
	t.Helper()
	keys := make([]string, 0, len(s.Properties))
	for k := range s.Properties {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func assertSameKeys(t *testing.T, what string, goKeys, schemaKeys []string) {
	t.Helper()
	inSchema := map[string]bool{}
	for _, k := range schemaKeys {
		inSchema[k] = true
	}
	inGo := map[string]bool{}
	for _, k := range goKeys {
		inGo[k] = true
	}
	for _, k := range goKeys {
		if !inSchema[k] {
			t.Errorf("%s: Go emits %q but schemas/setup-plan.v1.json does not describe it; a consumer validating against the schema would reject a plan this code writes", what, k)
		}
	}
	for _, k := range schemaKeys {
		if !inGo[k] {
			t.Errorf("%s: the schema promises %q but Go never emits it; a consumer written against the schema is waiting for a field that will not arrive", what, k)
		}
	}
}

// fullyPopulatedPlan sets every optional field so marshalling omits
// nothing. A parity test run against a sparse value would silently skip
// exactly the omitempty fields most likely to drift.
func fullyPopulatedPlan() Plan {
	return Plan{
		SetupPlanVersion:  PlanVersion,
		CreatedBy:         Creator{Tool: "peer-setup", Version: "v0.30.0", Commit: "abc1234", Dirty: false},
		CreatedAt:         time.Date(2026, 8, 20, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
		PeerCommand:       "/opt/peer",
		PeerCommandSource: "fixture PATH",
		Preset:            PresetAllHosts,
		Recommended:       PresetStandalone,
		RecommendedReason: "reason",
		Capabilities:      []Capability{CapRuntime},
		Detection:         fullyPopulatedDetection(),
		Steps:             []Step{fullyPopulatedStep()},
		Digest:            "0000000000000000000000000000000000000000000000000000000000000000",
	}
}

func fullyPopulatedDetection() Detection {
	return Detection{
		Platform:      Platform{OS: "darwin", Arch: "arm64", Shell: "/bin/zsh", Home: "/home/x"},
		Runtime:       fullyPopulatedComponent("peer"),
		GoToolchain:   fullyPopulatedComponent("go"),
		Hosts:         []HostDetection{fullyPopulatedHost()},
		ClaudeDesktop: fullyPopulatedClaudeDesktop(),
	}
}

func fullyPopulatedClaudeDesktop() *ClaudeDesktopDetection {
	enabled := true
	return &ClaudeDesktopDetection{
		State: StatePresent,
		Extension: ClaudeDesktopExtensionDetection{
			State:     StatePresent,
			Version:   "1.2.3",
			IsEnabled: &enabled,
		},
		Notes: []string{"note"},
	}
}

func fullyPopulatedComponent(name string) Component {
	return Component{
		Name:      name,
		State:     StatePresent,
		Path:      "/usr/bin/" + name,
		Version:   "1.0.0",
		Conflicts: []string{"/other/" + name},
		Notes:     []string{"note"},
	}
}

func fullyPopulatedHost() HostDetection {
	return HostDetection{
		ID:              "claude",
		Display:         "Claude Code",
		State:           StatePresent,
		CommandPath:     "/usr/bin/claude",
		Version:         "2.1.238",
		ConfigDirEnv:    "CLAUDE_CONFIG_DIR",
		Isolable:        true,
		ConfigDir:       "/home/x/.claude",
		ConfigDirExists: true,
		HandMaintained:  "reason",
		Bridge: &BridgeDetection{
			CapabilityDocPath: "/home/x/.claude/plugins/p/.peerrobots/bridge-capability.json",
			ContractVersion:   "1.0.0",
			CapabilityVersion: "1.0.0",
			MeetsFloor:        true,
			Skew:              SkewMatched,
			// Populated even though a real drift would make the state
			// stale: this value exists to exercise every key.
			PayloadDigest:         "sha256:" + strings.Repeat("a", 64),
			ExpectedPayloadDigest: "sha256:" + strings.Repeat("b", 64),
			PayloadDrift:          true,
		},
		BridgeState: StatePresent,
		Notes:       []string{"note"},
	}
}

func fullyPopulatedStep() Step {
	return Step{
		ID:         "bridge.claude",
		Kind:       "plugin_install",
		Host:       "claude",
		Capability: CapBridgeClaude,
		Summary:    "summary",
		Effect:     EffectCreate,
		Targets:    []string{"/home/x/.claude/plugins"},
		Reversible: true,
		Manual:     false,
		Because:    "because",
	}
}

func TestSchemaMatchesPlanShape(t *testing.T) {
	s := loadSchema(t)
	assertSameKeys(t, "plan", marshalledKeys(t, fullyPopulatedPlan()), schemaKeys(t, s))

	cases := []struct {
		def   string
		value any
	}{
		{"creator", Creator{Tool: "peer-setup", Version: "v1", Commit: "c", Dirty: false}},
		{"platform", Platform{OS: "darwin", Arch: "arm64", Shell: "/bin/zsh", Home: "/h"}},
		{"component", fullyPopulatedComponent("peer")},
		{"bridge_detection", *fullyPopulatedHost().Bridge},
		{"host_detection", fullyPopulatedHost()},
		{"claude_desktop_extension_detection", fullyPopulatedClaudeDesktop().Extension},
		{"claude_desktop_detection", *fullyPopulatedClaudeDesktop()},
		{"detection", fullyPopulatedDetection()},
		{"step", fullyPopulatedStep()},
	}
	for _, tc := range cases {
		def, ok := s.Defs[tc.def]
		if !ok {
			t.Errorf("schema has no $defs/%s", tc.def)
			continue
		}
		assertSameKeys(t, "$defs/"+tc.def, marshalledKeys(t, tc.value), schemaKeys(t, def))
	}
}

func TestSchemaEnumsMatchGoConstants(t *testing.T) {
	s := loadSchema(t)

	stateEnum := enumOf(t, s, "state")
	for _, st := range []State{StatePresent, StateAbsent, StateUnavailable, StateUnauthorized, StateStale, StateUnhealthy, StateUnknown} {
		if !stateEnum[string(st)] {
			t.Errorf("schema $defs/state omits %q, which the code can emit", st)
		}
	}
	if len(stateEnum) != 7 {
		t.Errorf("schema $defs/state has %d values, Go defines 7; a state in one and not the other is exactly the ambiguity the taxonomy exists to remove", len(stateEnum))
	}

	skewEnum := enumOf(t, s, "skew")
	for _, sk := range []Skew{SkewMatched, SkewBridgeNewer, SkewBridgeOlder, SkewUndetermined} {
		if !skewEnum[string(sk)] {
			t.Errorf("schema $defs/skew omits %q", sk)
		}
	}
	if len(skewEnum) != 4 {
		t.Errorf("schema $defs/skew has %d values, Go defines 4", len(skewEnum))
	}

	presetEnum := enumOf(t, s, "preset")
	for _, p := range KnownPresets() {
		if !presetEnum[string(p)] {
			t.Errorf("schema $defs/preset omits %q", p)
		}
	}
	if len(presetEnum) != len(KnownPresets()) {
		t.Errorf("schema $defs/preset has %d values, Go defines %d", len(presetEnum), len(KnownPresets()))
	}
}

func enumOf(t *testing.T, s jsonSchema, def string) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile("../../../schemas/setup-plan.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Defs map[string]struct {
			Enum []string `json:"enum"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	d, ok := doc.Defs[def]
	if !ok {
		t.Fatalf("schema has no $defs/%s", def)
	}
	out := map[string]bool{}
	for _, v := range d.Enum {
		out[v] = true
	}
	return out
}

func TestSchemaRequiredFieldsAreAlwaysEmitted(t *testing.T) {
	s := loadSchema(t)

	sparse := Plan{Steps: []Step{{}}, Detection: Detection{Hosts: []HostDetection{{}}}}
	assertRequiredPresent(t, "plan", sparse, s.Required)
	assertRequiredPresent(t, "$defs/step", Step{}, s.Defs["step"].Required)
	assertRequiredPresent(t, "$defs/host_detection", HostDetection{}, s.Defs["host_detection"].Required)
	assertRequiredPresent(t, "$defs/component", Component{}, s.Defs["component"].Required)
	assertRequiredPresent(t, "$defs/platform", Platform{}, s.Defs["platform"].Required)
	assertRequiredPresent(t, "$defs/creator", Creator{}, s.Defs["creator"].Required)
	assertRequiredPresent(t, "$defs/bridge_detection", BridgeDetection{}, s.Defs["bridge_detection"].Required)
	assertRequiredPresent(t, "$defs/detection", Detection{}, s.Defs["detection"].Required)
}

func assertRequiredPresent(t *testing.T, what string, v any, required []string) {
	t.Helper()
	present := map[string]bool{}
	for _, k := range marshalledKeys(t, v) {
		present[k] = true
	}
	for _, k := range required {
		if !present[k] {
			t.Errorf("%s: %q is required by the schema but omitempty drops it from a zero value", what, k)
		}
	}
}
