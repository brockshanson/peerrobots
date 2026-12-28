package supervisor

import (
	"bytes"
	"encoding/json"
	"testing"
)

func decodeJSONL(t *testing.T, data []byte) []map[string]interface{} {
	t.Helper()
	var out []map[string]interface{}
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var m map[string]interface{}
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatalf("decode JSONL line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}
