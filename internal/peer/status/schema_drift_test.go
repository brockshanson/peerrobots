// schema_drift_test.go is the structural guard the owner review asked
// for: schemas/peer-status.v1.json is additionalProperties:false and is
// also the MCP peer_status outputSchema (mcpserver.go), so a field added
// to jsonSnapshot (or its nested wire types) with no matching schema key
// is a silent contract break, not a compile error. This reads the real
// schema file and compares its declared property sets against what
// reflection says these types actually marshal — in both directions, so
// neither side can drift from the other unnoticed.
package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func repoRootForSchemaTest(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not find repo root (no go.mod found walking up)")
		}
		dir = parent
	}
}

func loadPeerStatusSchema(t *testing.T) map[string]interface{} {
	t.Helper()
	path := filepath.Join(repoRootForSchemaTest(t), "schemas", "peer-status.v1.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return doc
}

func schemaDefProperties(t *testing.T, doc map[string]interface{}, defName string) []string {
	t.Helper()
	defs, ok := doc["$defs"].(map[string]interface{})
	if !ok {
		t.Fatal("peer-status.v1.json has no $defs object")
	}
	def, ok := defs[defName].(map[string]interface{})
	if !ok {
		t.Fatalf("peer-status.v1.json has no $defs.%s", defName)
	}
	props, ok := def["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("$defs.%s has no properties object", defName)
	}
	var out []string
	for k := range props {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func structJSONTags(ty reflect.Type) []string {
	var out []string
	for i := 0; i < ty.NumField(); i++ {
		tag := ty.Field(i).Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		out = append(out, structTagName(tag))
	}
	sort.Strings(out)
	return out
}

func structTagName(tag string) string {
	for i := 0; i < len(tag); i++ {
		if tag[i] == ',' {
			return tag[:i]
		}
	}
	return tag
}

func TestPeerStatusSchema_RowKeysMatchJSONSnapshot(t *testing.T) {
	doc := loadPeerStatusSchema(t)
	schemaKeys := schemaDefProperties(t, doc, "row")
	goKeys := structJSONTags(reflect.TypeOf(jsonSnapshot{}))
	if !reflect.DeepEqual(schemaKeys, goKeys) {
		t.Fatalf("schemas/peer-status.v1.json $defs.row.properties = %v\njsonSnapshot json tags       = %v\nthese must match exactly: a new field on either side needs the other updated too", schemaKeys, goKeys)
	}
}

func TestPeerStatusSchema_RunningUsageKeysMatchGoType(t *testing.T) {
	doc := loadPeerStatusSchema(t)
	schemaKeys := schemaDefProperties(t, doc, "running_usage")
	goKeys := structJSONTags(reflect.TypeOf(RunningUsage{}))
	if !reflect.DeepEqual(schemaKeys, goKeys) {
		t.Fatalf("$defs.running_usage.properties = %v\nRunningUsage json tags        = %v", schemaKeys, goKeys)
	}
}

func TestPeerStatusSchema_OutcomeKeysMatchGoType(t *testing.T) {
	doc := loadPeerStatusSchema(t)
	schemaKeys := schemaDefProperties(t, doc, "outcome")
	goKeys := structJSONTags(reflect.TypeOf(jsonOutcome{}))
	if !reflect.DeepEqual(schemaKeys, goKeys) {
		t.Fatalf("$defs.outcome.properties = %v\njsonOutcome json tags     = %v", schemaKeys, goKeys)
	}
}

func TestPeerStatusSchema_OutcomeUsageKeysMatchEnvelopeUsage(t *testing.T) {
	doc := loadPeerStatusSchema(t)
	schemaKeys := schemaDefProperties(t, doc, "outcome_usage")
	goKeys := structJSONTags(reflect.TypeOf(envelope.Usage{}))
	if !reflect.DeepEqual(schemaKeys, goKeys) {
		t.Fatalf("$defs.outcome_usage.properties = %v\nenvelope.Usage json tags       = %v", schemaKeys, goKeys)
	}
}

func TestPeerStatusSchema_FreshnessKeysMatchGoType(t *testing.T) {
	doc := loadPeerStatusSchema(t)
	schemaKeys := schemaDefProperties(t, doc, "freshness")
	goKeys := structJSONTags(reflect.TypeOf(jsonFreshness{}))
	if !reflect.DeepEqual(schemaKeys, goKeys) {
		t.Fatalf("$defs.freshness.properties = %v\njsonFreshness json tags     = %v", schemaKeys, goKeys)
	}
}
