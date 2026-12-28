package status

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func admissionFixture(t *testing.T, root, name string) *registry.Row {
	t.Helper()
	data, e := os.ReadFile(filepath.Join("..", "registry", "testdata", "mcp_storage", name))
	if e != nil {
		t.Fatal(e)
	}
	row, e := registry.DecodeStoredRow(data)
	if e != nil {
		t.Fatal("positive canonical fixture", e)
	}
	if e = os.WriteFile(filepath.Join(root, row.EngagementID+".json"), data, 0600); e != nil {
		t.Fatal(e)
	}
	return row
}
func admissionOptions(root, id string) Options {
	return Options{RegistryRoot: root, LeaseDir: root, LogDir: root, EnvelopeRoot: root, EngagementID: id, IncludeTerminal: true}
}
func TestM6StoredAdmissionVisibleAndPlainUnchanged(t *testing.T) {
	root := t.TempDir()
	plain := baseRow("eng_plain", registry.StateInvoking)
	writeRow(t, root, plain)
	old, e := Query(admissionOptions(root, plain.EngagementID))
	if e != nil {
		t.Fatal(e)
	}
	oldJSON, _ := FormatJSON(old)
	if strings.Contains(oldJSON, "hire_admission") || !strings.HasPrefix(old.StatusVersion, "v1:") {
		t.Fatal("plain shape changed", oldJSON)
	}
	row := admissionFixture(t, root, "valid-single.json")
	r, e := Query(admissionOptions(root, row.EngagementID))
	if e != nil {
		t.Fatal(e)
	}
	encoded, e := FormatJSON(r)
	if e != nil {
		t.Fatal(e)
	}
	var value map[string]interface{}
	json.Unmarshal([]byte(encoded), &value)
	rows := value["rows"].([]interface{})
	history, ok := rows[0].(map[string]interface{})["hire_admission"].(map[string]interface{})
	if !ok {
		t.Fatal("canonical original admission missing", encoded)
	}
	if history["source"] != "stored_original" || history["charged_units"] != float64(1) || history["mode"] != "enforced" || history["pool_scope"] != "workspace_initial_starts" {
		t.Fatal(history)
	}
	if !strings.HasPrefix(r.StatusVersion, "v2:") {
		t.Fatal("MCP equality scheme not advanced", r.StatusVersion)
	}
	capsule, _ := json.Marshal(history)
	for _, secret := range []string{"execution", "base_commit", "repository_root", "archive_root", "count_before", "count_after", "permit", "checked_at", "clock_clamped", "/fixture/"} {
		if strings.Contains(string(capsule), secret) {
			t.Fatal("private admission crossed", secret)
		}
	}
}
func TestM6StatusContradictoryFullFamilyRefuses(t *testing.T) {
	root := t.TempDir()
	parent := admissionFixture(t, root, "valid-parent-two.json")
	child := admissionFixture(t, root, "valid-voice-two-0.json")
	if _, e := Query(admissionOptions(root, parent.EngagementID)); e != nil {
		t.Fatal("agreeing family positive", e)
	}
	data, e := os.ReadFile(filepath.Join(root, child.EngagementID+".json"))
	if e != nil {
		t.Fatal(e)
	}
	var stored map[string]interface{}
	if e = json.Unmarshal(data, &stored); e != nil {
		t.Fatal(e)
	}
	admission := stored["admission"].(map[string]interface{})
	execution := admission["execution"].(map[string]interface{})
	execution["base_commit"] = strings.Repeat("c", 40)
	data, e = json.Marshal(stored)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = registry.DecodeStoredRow(data); e != nil {
		t.Fatal("individually valid changed execution", e)
	}
	if e = os.WriteFile(filepath.Join(root, child.EngagementID+".json"), data, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = Query(admissionOptions(root, parent.EngagementID)); e == nil {
		t.Fatal("contradictory full execution family accepted")
	}
}

func TestM6EveryPublicAdmissionFieldIsVersionMaterial(t *testing.T) {
	root := t.TempDir()
	row := admissionFixture(t, root, "valid-parent-two.json")
	a, e := HireAdmissionOf(row)
	if e != nil {
		t.Fatal(e)
	}
	base := VersionOf(Snapshot{EngagementID: row.EngagementID, HireAdmission: a})
	cases := []struct {
		name   string
		change func(*HireAdmission)
	}{
		{"source", func(a *HireAdmission) { a.Source = "retained_sidecar" }},
		{"plan", func(a *HireAdmission) { a.PlanID += "x" }},
		{"at", func(a *HireAdmission) { a.AdmittedAt = "2026-10-17T12:01:00Z" }},
		{"mode", func(a *HireAdmission) { a.Mode = "off" }},
		{"enforced", func(a *HireAdmission) { a.EnforcedAtAdmission = false }},
		{"charged", func(a *HireAdmission) { a.ChargedUnits++ }},
		{"unit", func(a *HireAdmission) { a.CountUnit += "x" }},
		{"scope", func(a *HireAdmission) { a.PoolScope += "x" }},
		{"voices", func(a *HireAdmission) { a.PlannedVoiceIDs[0].ID += "x" }},
		{"voice_order", func(a *HireAdmission) {
			a.PlannedVoiceIDs[0], a.PlannedVoiceIDs[1] = a.PlannedVoiceIDs[1], a.PlannedVoiceIDs[0]
		}},
		{"judge", func(a *HireAdmission) { a.JudgeSlotReserved = false }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			copy := *a
			copy.PlannedVoiceIDs = append([]PlannedVoiceID(nil), a.PlannedVoiceIDs...)
			c.change(&copy)
			if VersionOf(Snapshot{EngagementID: row.EngagementID, HireAdmission: &copy}) == base {
				t.Fatal("public change invisible")
			}
		})
	}
	if !strings.HasPrefix(base, "v2:") {
		t.Fatal(base)
	}
}

func TestM6SchemaTiesTheModeUnitsAndJudgeTogether(t *testing.T) {
	data, err := json.Marshal(loadPeerStatusSchema(t)["$defs"].(map[string]interface{})["hire_admission"])
	if err != nil {
		t.Fatal(err)
	}
	type rule struct {
		Properties map[string]struct {
			Const    any  `json:"const"`
			MinItems *int `json:"minItems"`
			MaxItems *int `json:"maxItems"`
		} `json:"properties"`
	}
	var schema struct {
		AllOf []struct {
			If   rule `json:"if"`
			Then rule `json:"then"`
		} `json:"allOf"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	modes, sizes := map[any]any{}, map[int][2]any{}
	for _, r := range schema.AllOf {
		if mode := r.If.Properties["mode"].Const; mode != nil {
			modes[mode] = r.Then.Properties["enforced_at_admission"].Const
		} else if ids := r.If.Properties["planned_voice_ids"]; ids.MinItems != nil && ids.MaxItems != nil && *ids.MinItems == *ids.MaxItems {
			sizes[*ids.MinItems] = [2]any{r.Then.Properties["charged_units"].Const, r.Then.Properties["judge_slot_reserved"].Const}
		}
	}
	if !maps.Equal(modes, map[any]any{"enforced": true, "off": false}) {
		t.Errorf("modes: %v", modes)
	}
	if !maps.Equal(sizes, map[int][2]any{1: {1.0, false}, 2: {3.0, true}, 3: {4.0, true}, 4: {5.0, true}}) {
		t.Errorf("sizes: %v", sizes)
	}
}

func TestThePublishedAdmissionSchemaRefusesWhatPeerRefuses(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	type record struct {
		Value json.RawMessage `json:"value"`
		Valid bool            `json:"valid"`
	}
	var records []record
	add := func(a HireAdmission, want bool) {
		t.Helper()
		if err := ValidateHireAdmission(&a); (err == nil) != want {
			t.Fatalf("peer's own check of %+v: %v", a, err)
		}
		raw, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, record{raw, want})
	}
	for n := 1; n <= 4; n++ {
		for _, mode := range []string{"off", "enforced"} {
			for _, source := range []string{"stored_original", "retained_sidecar"} {
				a := HireAdmission{Source: source, PlanID: "eng_plan", AdmittedAt: "2026-12-26T00:00:00Z", Mode: mode, EnforcedAtAdmission: mode == "enforced", ChargedUnits: n + 1, CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope, JudgeSlotReserved: n > 1}
				if n == 1 {
					a.ChargedUnits, a.PlannedVoiceIDs = 1, []PlannedVoiceID{{"eng_plan"}}
				} else {
					for i := range n {
						a.PlannedVoiceIDs = append(a.PlannedVoiceIDs, PlannedVoiceID{fmt.Sprintf("eng_voice%d", i)})
					}
				}
				add(a, true)
				for _, units := range []int{1, 3, 4, 5} {
					if wrong := a; units != a.ChargedUnits {
						wrong.ChargedUnits = units
						add(wrong, false)
					}
				}
				judge, enforced := a, a
				judge.JudgeSlotReserved, enforced.EnforcedAtAdmission = !a.JudgeSlotReserved, !a.EnforcedAtAdmission
				add(judge, false)
				add(enforced, false)
			}
		}
	}
	input, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	script := `const fs=require('fs'),Ajv=require('ajv/dist/2020'),add=require('ajv-formats');const ajv=new Ajv({strict:false});add(ajv);for(const f of ['peer-status','peer-hire-start'])ajv.addSchema(JSON.parse(fs.readFileSync('schemas/'+f+'.v1.json')));const records=JSON.parse(fs.readFileSync(0,'utf8'));for(const ref of ['peer-status.v1.json#/$defs/hire_admission','peer-hire-start.v1.json#/properties/hire_admission']){const check=ajv.compile({$ref:'https://peerrobots/schemas/'+ref});for(const r of records)if(check(r.value)!==r.valid)throw Error(ref+' says '+!r.valid+' to '+JSON.stringify(r.value))}`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir, cmd.Stdin = repoRootForSchemaTest(t), bytes.NewReader(input)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
