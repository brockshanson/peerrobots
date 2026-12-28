package findings

import (
	"encoding/json"
	"strings"
	"testing"
)

const block = "Review done.\n\n```json\n" + `{"findings": [{"severity": "high", "file": "a.go", "line": 12, "claim": "nil deref", "evidence": "x.y", "confidence": "medium"}, {"severity": "info", "file": null, "line": null, "claim": "style"}]}` + "\n```\n"

func TestParseAcceptsTheRequestedBlock(t *testing.T) {
	got, err := Parse(block)
	if err != nil || len(got) != 2 || got[0].Severity != "high" || *got[0].File != "a.go" || *got[0].Line != 12 || got[1].File != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	empty, err := Parse("nothing\n```json\n{\"findings\": []}\n```")
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("an explicit empty list must parse as zero findings, got %v, %v", empty, err)
	}
}

func TestParseRefusesRatherThanGuessing(t *testing.T) {
	for name, answer := range map[string]string{
		"no block":       "looks fine to me",
		"two blocks":     block + block,
		"no array":       "```json\n{\"items\": []}\n```",
		"unknown key":    "```json\n{\"findings\": [{\"severity\": \"low\", \"file\": null, \"line\": null, \"claim\": \"c\", \"extra\": 1}]}\n```",
		"bad severity":   "```json\n{\"findings\": [{\"severity\": \"urgent\", \"file\": null, \"line\": null, \"claim\": \"c\"}]}\n```",
		"empty claim":    "```json\n{\"findings\": [{\"severity\": \"low\", \"file\": null, \"line\": null, \"claim\": \" \"}]}\n```",
		"line no file":   "```json\n{\"findings\": [{\"severity\": \"low\", \"file\": null, \"line\": 3, \"claim\": \"c\"}]}\n```",
		"line zero":      "```json\n{\"findings\": [{\"severity\": \"low\", \"file\": \"a\", \"line\": 0, \"claim\": \"c\"}]}\n```",
		"empty file":     "```json\n{\"findings\": [{\"severity\": \"low\", \"file\": \"\", \"line\": null, \"claim\": \"c\"}]}\n```",
		"bad confidence": "```json\n{\"findings\": [{\"severity\": \"low\", \"file\": null, \"line\": null, \"claim\": \"c\", \"confidence\": \"sure\"}]}\n```",
		"trailing":       "```json\n{\"findings\": []} {}\n```",
	} {
		if got, err := Parse(answer); err == nil {
			t.Errorf("%s: parsed %v", name, got)
		}
	}
}

func TestBuildNeverReportsZeroFindingsOnFailure(t *testing.T) {
	resp := &Response{SHA256: strings.Repeat("a", 64), Bytes: 3}
	for _, c := range []struct {
		resp   *Response
		answer string
		status string
	}{{resp, "no block", StatusUnparseable}, {nil, "", StatusNoAnswer}} {
		d := Build("eng_x", 1, c.resp, c.answer)
		b, _ := json.Marshal(d)
		if d.Status != c.status || d.Error == "" || !strings.Contains(string(b), `"findings":null`) {
			t.Fatalf("%s: %s", c.status, b)
		}
	}
	d := Build("eng_x", 1, resp, "```json\n{\"findings\": []}\n```")
	b, _ := json.Marshal(d)
	if d.Status != StatusParsed || !strings.Contains(string(b), `"findings":[]`) || strings.Contains(string(b), `"error"`) {
		t.Fatalf("parsed empty: %s", b)
	}
}
