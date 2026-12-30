package jsoncheck

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestARuleRefusesWhatBreaksIt(t *testing.T) {
	for _, c := range []struct{ schema, good, bad string }{
		{`{"type":"integer","minimum":2,"maximum":4}`, `3.0`, `5`},
		{`{"type":["string","null"],"pattern":"^a","maxLength":2}`, `"ab"`, `"abc"`},
		{`{"type":"object","required":["a"],"properties":{"a":{"const":1}},"additionalProperties":false}`, `{"a":1}`, `{"a":1,"b":2}`},
		{`{"$defs":{"x":{"properties":{"a":{}}}},"$ref":"#/$defs/x","unevaluatedProperties":false}`, `{"a":1}`, `{"b":1}`},
		{`{"oneOf":[{"type":"number"},{"minimum":3}]}`, `2`, `4`},
		{`{"if":{"required":["a"]},"then":{"required":["b"]},"else":{"required":["c"]}}`, `{"a":1,"b":1}`, `{"a":1,"c":1}`},
		{`{"items":{"enum":["x","y"]},"uniqueItems":true,"minItems":1}`, `["x","y"]`, `["x","x"]`},
		{`{"not":{"type":"null"}}`, `0`, `null`},
		{`{"type":"string","format":"date-time"}`, `"2026-01-02T03:04:05.6Z"`, `"2026-01-02"`},
		{`{"type":"string"}`, `"a"`, `"a" "b"`},
	} {
		var doc object
		if err := json.Unmarshal([]byte(c.schema), &doc); err != nil {
			t.Fatal(err)
		}
		raw, err := Decode([]byte(c.schema))
		if err != nil {
			t.Fatal(err)
		}
		all := Schemas{"https://x/s.json": raw.(object)}
		if err := all.Check("s.json", []byte(c.good)); err != nil {
			t.Errorf("%s refuses %s: %v", c.schema, c.good, err)
		}
		if all.Check("s.json", []byte(c.bad)) == nil {
			t.Errorf("%s accepts %s", c.schema, c.bad)
		}
	}
	if err := (Schemas{"https://x/s.json": {"minContains": 1}}).Check("s.json", []byte(`1`)); err == nil {
		t.Error("a keyword that is not checked was passed over")
	}
}

func TestThePublishedExamplesFit(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "schemas")
	all, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	for file, schema := range map[string]string{"examples-peer-ask-output.v1.jsonl": "peer-ask-output.v1.json", "examples-peer-status.v1.jsonl": "peer-status.v1.json", "examples-peer-ledger-output.v1.jsonl": "peer-ledger-output.v1.json"} {
		f, err := os.Open(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		lines := bufio.NewScanner(f)
		lines.Buffer(nil, 1<<24)
		n := 0
		for lines.Scan() {
			if strings.TrimSpace(lines.Text()) == "" {
				continue
			}
			n++
			if err := all.Check(schema, lines.Bytes()); err != nil {
				t.Errorf("%s line %d: %v", file, n, err)
			}
		}
		if err := lines.Err(); err != nil || n == 0 {
			t.Errorf("%s: %d lines, %v", file, n, err)
		}
	}
}
