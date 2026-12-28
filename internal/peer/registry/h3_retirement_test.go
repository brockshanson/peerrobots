package registry

import (
	"bytes"
	"encoding/json"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func TestH3RefusedRetirementSchemaGoAndActualAjv(t *testing.T) {
	raw := fixtureBytes(t, "valid-voice-two-0.json")
	r, e := DecodeStoredRow(raw)
	if e != nil {
		t.Fatal(e)
	}
	r.State = StateError
	r.FenceBasis = fence.BasisRefusedCeiling
	r.Turns = 0
	birth, e := EncodeStoredRow(r)
	if e != nil {
		t.Fatal(e)
	}
	type testCase struct {
		Name string          `json:"name"`
		Data json.RawMessage `json:"data"`
		Want bool            `json:"want"`
	}
	var cases []testCase
	add := func(name, state string, metadata int, want bool) {
		var outer map[string]json.RawMessage
		if e := json.Unmarshal(birth, &outer); e != nil {
			t.Fatal(e)
		}
		var row map[string]interface{}
		if e := json.Unmarshal(outer["row"], &row); e != nil || row == nil {
			t.Fatalf("encoded MCP fixture row is not an object: %v", e)
		}
		row["state"] = state
		if metadata == 1 {
			row["retired_at"] = "2026-10-17T10:00:00Z"
			row["retire_reason"] = "original refusal archived"
		}
		if metadata == 2 {
			row["retired_at"] = nil
			row["retire_reason"] = nil
		}
		if metadata == 3 {
			row["retired_at"] = "2026-10-17T10:00:00Z"
			row["retire_reason"] = ""
		}
		outer["row"], _ = json.Marshal(row)
		b, _ := json.Marshal(outer)
		cases = append(cases, testCase{name, b, want})
	}
	add("born_error", "error", 0, true)
	add("retired_with_metadata", "retired", 1, true)
	for _, state := range []string{"minting", "invoking", "idle"} {
		add(state, state, 0, false)
	}
	add("retired_missing_metadata", "retired", 0, false)
	add("retired_null_metadata", "retired", 2, false)
	add("retired_empty_reason", "retired", 3, false)
	var want []bool
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			e := validateStorageSchema(c.Data)
			if (e == nil) != c.Want {
				t.Fatalf("canonical Go schema accepted=%v want=%v", e == nil, c.Want)
			}
			row, e := DecodeStoredRow(c.Data)
			if (e == nil) != c.Want {
				t.Fatalf("codec accepted=%v want=%v", e == nil, c.Want)
			}
			if c.Want {
				if row.FenceBasis != fence.BasisRefusedCeiling {
					t.Fatal("refusal claim changed")
				}
				if _, e = EncodeStoredRow(row); e != nil {
					t.Fatal("roundtrip", e)
				}
			}
		})
		want = append(want, c.Want)
	}
	input, _ := json.Marshal(cases)
	script := `const fs=require('fs'),path=require('path'),Ajv=require('ajv/dist/2020'),formats=require('ajv-formats');const ajv=new Ajv({strict:false,allErrors:true});formats(ajv);const dir='storage_schema';for(const n of fs.readdirSync(dir).filter(n=>n.endsWith('.json')))ajv.addSchema(JSON.parse(fs.readFileSync(path.join(dir,n),'utf8')));const validate=ajv.getSchema('https://peerrobots/schemas/mcp-admitted-row.v1.json');const rows=JSON.parse(fs.readFileSync(0,'utf8'));process.stdout.write(JSON.stringify(rows.map(c=>validate(c.data))));`
	cmd := exec.Command("node", "-e", script)
	cmd.Stdin = bytes.NewReader(input)
	out, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatalf("actual Ajv unavailable/failed: %v %s", e, out)
	}
	var got []bool
	if json.Unmarshal(out, &got) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("actual Ajv differs: %s want%v", out, want)
	}
	public, e := os.ReadFile(filepath.Join("..", "..", "..", "schemas", "engagement.v1.json"))
	if e != nil {
		t.Fatal(e)
	}
	embedded, e := storedSchemas.ReadFile("storage_schema/engagement.v1.json")
	if e != nil || !bytes.Equal(public, embedded) {
		t.Fatal("public/embedded schema differs", e)
	}
	t.Logf("actual independent Ajv outcomes=%v match Go/codec; original refusal basis retained", got)
}
