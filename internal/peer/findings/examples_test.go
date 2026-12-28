package findings

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestExamplesAreWhatBuildEmits(t *testing.T) {
	raw, err := os.ReadFile("../../../schemas/examples-findings.v1.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	resp := &Response{SHA256: strings.Repeat("0", 64), Bytes: 120}
	want := []Document{
		Build("eng_01hzy8v2q3r4s5t6v7w8x9y0za", 1, resp, block),
		Build("eng_01hzy8v2q3r4s5t6v7w8x9y0za", 1, resp, "```json\n{\"findings\": []}\n```"),
		Build("eng_01hzy8v2q3r4s5t6v7w8x9y0za", 2, resp, "no block"),
		Build("eng_01hzy8v2q3r4s5t6v7w8x9y0za", 3, nil, ""),
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != len(want) {
		t.Fatalf("%d example lines, want %d", len(lines), len(want))
	}
	for i, d := range want {
		b, _ := json.Marshal(d)
		if string(b) != lines[i] {
			t.Errorf("line %d:\n got %s\nwant %s", i+1, lines[i], b)
		}
	}
}
