// redispatch_test.go pins the registry-level promise of the schema 3.2.0 ->
// 3.3.0 bump: RedispatchOf is additive and optional, so a pre-3.3.0 row (no
// redispatch_of at all, and written at the prior schema version literal)
// still decodes cleanly through the same Load path every other row uses,
// and a row that DOES carry RedispatchOf round-trips it faithfully.
package registry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLoad_PreRedispatchRow_DecodesWithNilRedispatchOf(t *testing.T) {
	root := mustRoot(t)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// Hand-authored JSON, not minimalRow + Create, so this test cannot
	// accidentally start passing just because the CURRENT writer happens to
	// omit the field — it pins what a genuinely OLDER binary's row looks
	// like on disk.
	raw := `{
		"engagement_schema_version": "3.2.0",
		"engagement_id": "eng_01jq4z8k7m3fa9x2vb6ncwe1aa",
		"name": "test-preredispatch",
		"verb": "hire",
		"seat": "codex",
		"driver_tier": "process",
		"tenure": "bounded",
		"integration": "none",
		"state": "idle",
		"brief": {"sha256": "9999999999999999999999999999999999999999999999999999999999999999", "path": "/tmp/brief.md", "bytes": 10},
		"fence": {},
		"fence_basis": "no_invocation",
		"created_at": "2026-09-01T00:00:00Z"
	}`
	path := filepath.Join(root, "eng_01jq4z8k7m3fa9x2vb6ncwe1aa.json")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatalf("write pre-redispatch row: %v", err)
	}
	if _, err := TrustAll(root); err != nil {
		t.Fatal(err)
	}

	row, err := Load(root, "eng_01jq4z8k7m3fa9x2vb6ncwe1aa")
	if err != nil {
		t.Fatalf("Load a pre-3.3.0 row: %v", err)
	}
	if row.RedispatchOf != nil {
		t.Fatalf("expected RedispatchOf nil on a pre-3.3.0 row, got %+v", *row.RedispatchOf)
	}
	if row.EngagementSchemaVersion != "3.2.0" {
		t.Fatalf("expected the row's own recorded version 3.2.0 preserved, got %s", row.EngagementSchemaVersion)
	}
}

func TestSaveLoad_RedispatchOf_RoundTrips(t *testing.T) {
	if SchemaVersion != "3.14.0" {
		t.Fatalf("expected registry.SchemaVersion 3.14.0, got %s", SchemaVersion)
	}
	root := mustRoot(t)
	priorID := "eng_01jq4z8k7m3fa9x2vb6ncwe2bb"
	row := minimalRow("eng_01jq4z8k7m3fa9x2vb6ncwe3cc", StateInvoking, nil)
	row.RedispatchOf = strPtr(priorID)

	if err := Create(root, row); err != nil {
		t.Fatalf("Create: %v", err)
	}
	loaded, err := Load(root, row.EngagementID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.RedispatchOf == nil || *loaded.RedispatchOf != priorID {
		t.Fatalf("expected RedispatchOf=%s to round-trip, got %+v", priorID, loaded.RedispatchOf)
	}

	data, err := os.ReadFile(filepath.Join(root, row.EngagementID+".json"))
	if err != nil {
		t.Fatalf("read raw row: %v", err)
	}
	var raw map[string]interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal raw row: %v", err)
	}
	if raw["redispatch_of"] != priorID {
		t.Fatalf("expected on-disk redispatch_of=%q, got %v", priorID, raw["redispatch_of"])
	}
}
