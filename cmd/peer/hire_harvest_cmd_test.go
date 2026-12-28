// hire_harvest_cmd_test.go is the wire-level test: `peer hire harvest
// --json` must emit documented snake_case keys (parent_engagement_id,
// commits_ahead_of_base, ...), not Go's default field-name JSON. Decoding
// the CLI's own stdout is the assertion that catches a missing json tag
// on HarvestVoice/HarvestResult — a struct-level Go test in package
// engage would not, since it never round-trips through encoding/json the
// way `--json` does.
package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestRunHireHarvest_JSONOutputUsesSnakeCaseKeys(t *testing.T) {
	if os.Getenv("PEER_TEST_GIT_PRESENT") == "0" {
		t.Skip("PEER_TEST_GIT_PRESENT=0: the fixture base is the checkout's HEAD")
	}
	dir := t.TempDir()
	registryRoot := dir + "/registry"
	baseCmd := exec.Command("git", "rev-parse", "HEAD")
	baseCmd.Dir = hireHarvestCheckout
	baseOutput, err := baseCmd.Output()
	if err != nil {
		t.Fatalf("resolve fixture base: %v", err)
	}
	baseOID := strings.TrimSpace(string(baseOutput))

	parentID := "eng_01m30harvestparent0000001"
	voiceID := "eng_01m30harvestvoice00000001"
	secondVoiceID := "eng_01m30harvestvoice00000002"
	beadID := "bead-harvest-1"
	now := time.Now().UTC().Format(time.RFC3339)

	parentRow := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            parentID,
		Name:                    "parent-harvest-test",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "process",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Brief:                   registry.BriefRef{SHA256: "0000000000000000000000000000000000000000000000000000000000000000", Path: "/dev/null", Bytes: 0},
		BeadID:                  &beadID,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisNoInvocation,
		Voices:                  2,
		VoiceEngagementIDs:      []string{voiceID, secondVoiceID},
		BaseCommit:              baseOID,
		CreatedAt:               now,
	}
	if err := registry.Create(registryRoot, parentRow); err != nil {
		t.Fatalf("create parent row: %v", err)
	}
	voiceRow := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            voiceID,
		Name:                    "voice-harvest-test",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "process",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Brief:                   registry.BriefRef{SHA256: "0000000000000000000000000000000000000000000000000000000000000001", Path: "/dev/null", Bytes: 0},
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisApplied,
		ParentEngagementID:      &parentID,
		CreatedAt:               now,
	}
	if err := registry.Create(registryRoot, voiceRow); err != nil {
		t.Fatalf("create voice row: %v", err)
	}
	secondVoice := *voiceRow
	secondVoice.EngagementID = secondVoiceID
	secondVoice.Name = "voice-harvest-second-test"
	secondVoice.Brief.SHA256 = "0000000000000000000000000000000000000000000000000000000000000002"
	if err := registry.Create(registryRoot, &secondVoice); err != nil {
		t.Fatalf("create second voice row: %v", err)
	}

	realGetenv := os.Getenv("PEER_REGISTRY_ROOT")
	os.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Cleanup(func() { os.Setenv("PEER_REGISTRY_ROOT", realGetenv) })

	stdout, stderr := withFakeStdio(t, dir, "")
	if got := runHireHarvest([]string{"--json", parentID}, stdout, stderr); got != exitOK {
		t.Fatalf("runHireHarvest exit = %d (stderr=%q)", got, readFile(t, stderr.Name()))
	}

	out := readFile(t, stdout.Name())
	var decoded map[string]interface{}
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("decode --json output %q: %v", out, err)
	}

	for _, key := range []string{"parent_engagement_id", "family_engagement_id", "family_kind", "parent_state", "winner_engagement_id", "gate_source", "bead_id", "base_ref", "base_oid", "base_error", "base_source", "errors", "voices", "diff"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("--json output missing top-level key %q; got keys %v (raw: %s)", key, mapKeys(decoded), out)
		}
	}
	if got := decoded["base_source"]; got != "recorded" {
		t.Fatalf("--json base_source = %#v, want recorded (raw: %s)", got, out)
	}
	if got := decoded["base_ref"]; got != baseOID {
		t.Fatalf("--json base_ref = %#v, want recorded OID %q (raw: %s)", got, baseOID, out)
	}
	if got := decoded["base_oid"]; got != baseOID {
		t.Fatalf("--json base_oid = %#v, want %q (raw: %s)", got, baseOID, out)
	}
	voices, ok := decoded["voices"].([]interface{})
	if !ok || len(voices) != 2 {
		t.Fatalf("expected voices to be a 2-element array, got %+v (raw: %s)", decoded["voices"], out)
	}
	for _, entry := range voices {
		voice, ok := entry.(map[string]interface{})
		if !ok {
			t.Fatalf("voice entry is not an object: %+v", entry)
		}
		for _, key := range []string{"engagement_id", "state", "terminal", "healthy", "branch", "head_oid", "commits_ahead_of_base", "diffstat", "worktree_missing", "has_response", "envelope_status", "error"} {
			if _, ok := voice[key]; !ok {
				t.Fatalf("voice entry missing §4 key %q; got keys %v (raw: %s)", key, mapKeys(voice), out)
			}
		}
	}
	for _, wrongKey := range []string{"EngagementID", "ParentEngagementID", "CommitsAheadOfBase"} {
		if _, ok := decoded[wrongKey]; ok {
			t.Fatalf("--json output leaked a Go field name %q — json tags regressed (raw: %s)", wrongKey, out)
		}
		for _, entry := range voices {
			voice := entry.(map[string]interface{})
			if _, ok := voice[wrongKey]; ok {
				t.Fatalf("--json voice output leaked a Go field name %q — json tags regressed (raw: %s)", wrongKey, out)
			}
		}
	}
	validateHireHarvest(t, out)
}

func TestRunHireHarvest_JSONErrorsMatchSchema(t *testing.T) {
	registryRoot := filepath.Join(t.TempDir(), "registry")
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	parentID := "eng_01m30harvestmissingparent"
	childID := "eng_01m30harvestorphanvoice"
	parent := statusTestRow(parentID, registry.StateIdle)
	parent.Verb = "hire"
	if err := registry.Create(registryRoot, parent); err != nil {
		t.Fatalf("create parent: %v", err)
	}
	child := statusTestRow(childID, registry.StateIdle)
	child.Verb = "hire"
	child.ParentEngagementID = &parentID
	if err := registry.Create(registryRoot, child); err != nil {
		t.Fatalf("create orphaned voice: %v", err)
	}
	if err := os.Remove(filepath.Join(registryRoot, parentID+".json")); err != nil {
		t.Fatalf("remove parent fixture: %v", err)
	}

	for _, tc := range []struct {
		name string
		args []string
		code int
	}{
		{name: "missing id", args: []string{"--json"}, code: exitUsage},
		{name: "bad page bound", args: []string{"--json", "--max-bytes", "0", childID}, code: exitUsage},
		{name: "missing row", args: []string{"--json", "eng_01m30harvestabsent"}, code: exitTransactionError},
		{name: "unresolvable family", args: []string{"--json", childID}, code: exitTransactionError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr := withFakeStdio(t, t.TempDir(), "")
			if got := runHireHarvest(tc.args, stdout, stderr); got != tc.code {
				t.Fatalf("exit=%d want=%d stderr=%s", got, tc.code, readFile(t, stderr.Name()))
			}
			raw := readFile(t, stdout.Name())
			var decoded map[string]interface{}
			if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded["kind"] != "cli_error" {
				t.Fatalf("JSON=%s err=%v", raw, err)
			}
			validateHireHarvest(t, raw)
		})
	}
}

func TestParseHireHarvestArgs_DiffPaging(t *testing.T) {
	parsed, id, err := parseHireHarvestArgs([]string{"--json", "--diff-voice", "eng_voice", "--max-bytes", "128", "--offset", "4", "eng_parent"})
	if err != nil || id != "eng_parent" || !parsed.JSON || parsed.DiffVoice != "eng_voice" || parsed.MaxBytes != 128 || parsed.Offset != 4 {
		t.Fatalf("parse = %+v id=%q err=%v", parsed, id, err)
	}
	for _, args := range [][]string{
		{"--diff-voice", "eng_voice", "--offset", "33554433", "eng_parent"},
		{"--max-bytes", "128", "eng_parent"},
		{"--max-bytes", "65536", "eng_parent"},
		{"--diff-voice", "eng_voice", "--max-bytes", "1048577", "eng_parent"},
		{"-x", "eng_parent"},
		{"--diff-voice", "--json", "eng_parent"},
	} {
		if _, _, err := parseHireHarvestArgs(args); err == nil {
			t.Fatalf("expected paging parse error for %v", args)
		}
	}
	if hasHireHarvestJSONFlag([]string{"--diff-voice", "--json", "eng_parent"}) {
		t.Fatal("--json consumed as a --diff-voice value must not select JSON error output")
	}
}

func TestHireHarvestSchemaCoversCallerBaseSourceAndDiffPage(t *testing.T) {
	oid := strings.Repeat("a", 40)
	zero := 0
	result := engage.HarvestResult{
		ParentEngagementID: "eng_01m30harvestvoice00000001",
		FamilyEngagementID: "eng_01m30harvestvoice00000001",
		FamilyKind:         "single_voice",
		ParentState:        "idle",
		BaseRef:            "HEAD",
		BaseOID:            &oid,
		BaseSource:         "caller",
		Errors:             false,
		Voices: []engage.HarvestVoice{{
			EngagementID:       "eng_01m30harvestvoice00000001",
			State:              "idle",
			Terminal:           true,
			Healthy:            true,
			Branch:             "hire/codex-eng_01m30harvestvoice00000001",
			HeadOID:            &oid,
			CommitsAheadOfBase: &zero,
			Diffstat:           &engage.HarvestDiffstat{},
			WorktreeMissing:    false,
			HasResponse:        true,
			EnvelopeStatus:     "success",
		}},
		Diff: &engage.HarvestDiffPage{
			EngagementID:  "eng_01m30harvestvoice00000001",
			BaseOID:       oid,
			HeadOID:       oid,
			Offset:        0,
			MaxBytes:      16,
			ContentBase64: "AA==",
		},
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal harvest success: %v", err)
	}
	var decoded struct {
		BaseSource string `json:"base_source"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded.BaseSource != "caller" {
		t.Fatalf("caller base source did not survive JSON encoding: decoded=%+v err=%v raw=%s", decoded, err, raw)
	}
	validateHireHarvest(t, string(raw))
}

var hireHarvestCheckout, _ = filepath.Abs("../..")

func validateHireHarvest(t *testing.T, raw string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("node is required for hire harvest schema validation in CI: %v", err)
		}
		t.Skip("node unavailable for schema validation")
	}
	script := `const fs=require('fs');const Ajv=require('ajv/dist/2020');const ajv=new Ajv({strict:false});const v=ajv.compile(JSON.parse(fs.readFileSync('schemas/peer-hire-harvest.v1.json')));const r=JSON.parse(fs.readFileSync(0,'utf8'));if(!v(r))throw Error(JSON.stringify(v.errors));`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = hireHarvestCheckout
	cmd.Stdin = strings.NewReader(raw)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("hire harvest object violates schemas/peer-hire-harvest.v1.json: %v %s\n%s", err, out, raw)
	}
}

func mapKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
