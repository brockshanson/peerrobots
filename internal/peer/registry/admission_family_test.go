package registry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestM6AdmissionFamilyFullBinding(t *testing.T) {
	load := func(name string) *Row {
		b, e := os.ReadFile(filepath.Join("testdata", "mcp_storage", name))
		if e != nil {
			t.Fatal(e)
		}
		r, e := DecodeStoredRow(b)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	p, c := load("valid-parent-two.json"), load("valid-voice-two-0.json")
	if e := ValidateMCPAdmissionFamily(p, c); e != nil {
		t.Fatal("matching positive", e)
	}
	parentAdmission, ok := MCPAdmissionOf(p)
	if !ok {
		t.Fatal("missing parent MCP admission")
	}
	p.BaseCommit = parentAdmission.Execution.BaseCommit
	if _, e := EncodeStoredRow(p); e != nil {
		t.Fatal("matching row and admission base_commit rejected", e)
	}
	p.BaseCommit = strings.Repeat("d", 40)
	if _, e := EncodeStoredRow(p); e == nil {
		t.Fatal("mismatched row and admission base_commit accepted")
	}
	p.BaseCommit = ""
	if e := ValidateMCPAdmissionFamily(&Row{}, &Row{}); e != nil {
		t.Fatal("plain compatibility", e)
	}
	if e := ValidateMCPAdmissionFamily(p, &Row{}); e == nil {
		t.Fatal("mixed accepted")
	}
	b, e := EncodeStoredRow(c)
	if e != nil {
		t.Fatal(e)
	}
	var obj map[string]interface{}
	if e = json.Unmarshal(b, &obj); e != nil {
		t.Fatal(e)
	}
	admission, ok := obj["admission"].(map[string]interface{})
	if !ok {
		t.Fatal("encoded MCP row missing admission object")
	}
	execution, ok := admission["execution"].(map[string]interface{})
	if !ok {
		t.Fatal("encoded MCP row missing execution object")
	}
	execution["base_commit"] = strings.Repeat("c", 40)
	b, e = json.Marshal(obj)
	if e != nil {
		t.Fatal(e)
	}
	changed, e := DecodeStoredRow(b)
	if e != nil {
		t.Fatal("individually valid", e)
	}
	if e = ValidateMCPAdmissionFamily(p, changed); e == nil {
		t.Fatal("full execution mismatch accepted")
	}
	if e = ValidateMCPAdmissionFamily(c, p); e == nil {
		t.Fatal("reversed roles accepted")
	}
	if e = ValidateMCPAdmissionFamily(nil, c); e == nil {
		t.Fatal("nil accepted")
	}
}
