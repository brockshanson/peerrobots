// Package findings turns a verify-style seat answer into the structured
// findings.v1 document. It never edits the answer: the raw response stays in
// its blob, named here by digest, and a parse failure is reported as
// unparseable, never as zero findings.
package findings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const (
	Schema        = "peer-findings.v1"
	SchemaVersion = "1.0.0"
)

// Status values. Parsed with an empty list is a real "no findings".
const (
	StatusParsed      = "parsed"
	StatusUnparseable = "unparseable"
	StatusNoAnswer    = "no_answer"
)

// Instruction is appended to a request by `peer ask --findings`.
const Instruction = "\n\nEnd your answer with exactly one fenced ```json block holding " +
	`{"findings": [...]}, where each finding is {"severity": "critical"|"high"|"medium"|"low"|"info", ` +
	`"file": "<repo-relative path>" or null, "line": <positive integer> or null, "claim": "<one sentence>", ` +
	`"evidence": "<what you saw>", "confidence": "high"|"medium"|"low"}. ` +
	`Use {"findings": []} when you found nothing. Put no other fenced json block in your answer.`

// Finding is one claim with its location.
type Finding struct {
	Severity   string  `json:"severity"`
	File       *string `json:"file"`
	Line       *int    `json:"line"`
	Claim      string  `json:"claim"`
	Evidence   string  `json:"evidence,omitempty"`
	Confidence string  `json:"confidence,omitempty"`
}

// Response names the raw answer the findings were parsed from.
type Response struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// Document is findings.v1.json.
type Document struct {
	Schema        string    `json:"schema"`
	SchemaVersion string    `json:"schema_version"`
	EngagementID  string    `json:"engagement_id"`
	Turn          int       `json:"turn"`
	Status        string    `json:"status"`
	Error         string    `json:"error,omitempty"`
	Response      *Response `json:"response"`
	Findings      []Finding `json:"findings"`
}

var (
	fence      = regexp.MustCompile("(?s)```json[ \t]*\r?\n(.*?)\r?\n[ \t]*```")
	severities = map[string]bool{"critical": true, "high": true, "medium": true, "low": true, "info": true}
	confidence = map[string]bool{"": true, "high": true, "medium": true, "low": true}
)

// Parse extracts the single fenced json findings block from answer.
func Parse(answer string) ([]Finding, error) {
	blocks := fence.FindAllStringSubmatch(answer, -1)
	switch len(blocks) {
	case 0:
		return nil, errors.New("no fenced json block in the answer")
	case 1:
	default:
		return nil, fmt.Errorf("%d fenced json blocks; exactly one is required", len(blocks))
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(blocks[0][1])))
	dec.DisallowUnknownFields()
	var body struct {
		Findings *[]Finding `json:"findings"`
	}
	if err := dec.Decode(&body); err != nil {
		return nil, fmt.Errorf("findings block is not valid: %v", err)
	}
	if dec.More() {
		return nil, errors.New("findings block has trailing content")
	}
	if body.Findings == nil {
		return nil, errors.New(`findings block has no "findings" array`)
	}
	out := *body.Findings
	for i, f := range out {
		switch {
		case !severities[f.Severity]:
			return nil, fmt.Errorf("finding %d: severity %q is not one of critical, high, medium, low, info", i, f.Severity)
		case strings.TrimSpace(f.Claim) == "":
			return nil, fmt.Errorf("finding %d: claim is empty", i)
		case f.Line != nil && *f.Line < 1:
			return nil, fmt.Errorf("finding %d: line %d is not positive", i, *f.Line)
		case f.Line != nil && f.File == nil:
			return nil, fmt.Errorf("finding %d: line without a file", i)
		case f.File != nil && strings.TrimSpace(*f.File) == "":
			return nil, fmt.Errorf("finding %d: file is empty; use null", i)
		case !confidence[f.Confidence]:
			return nil, fmt.Errorf("finding %d: confidence %q is not high, medium or low", i, f.Confidence)
		}
	}
	if out == nil {
		out = []Finding{}
	}
	return out, nil
}

// Build returns the document for one recorded turn. A nil response means
// the turn captured no answer.
func Build(engagementID string, turn int, resp *Response, answer string) Document {
	d := Document{Schema: Schema, SchemaVersion: SchemaVersion, EngagementID: engagementID, Turn: turn, Response: resp}
	if resp == nil {
		d.Status, d.Error = StatusNoAnswer, "this turn captured no answer"
		return d
	}
	list, err := Parse(answer)
	if err != nil {
		d.Status, d.Error = StatusUnparseable, err.Error()
		return d
	}
	d.Status, d.Findings = StatusParsed, list
	return d
}
