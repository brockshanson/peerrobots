package claude

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"io"
	"sort"
	"strings"
)

var errNoStreamOutput = errors.New("claude: the stream produced no output at all before EOF")

var expectedRosterTools = []string{"Glob", "Grep", "Read"}

const toolsFlagValue = "Read,Glob,Grep"

var noWriteTools = map[string]bool{"Read": true, "Glob": true, "Grep": true}

func rosterHasNoWriteTool(roster []string) bool {
	if len(roster) == 0 {
		return false
	}
	for _, t := range roster {
		if !noWriteTools[t] {
			return false
		}
	}
	return true
}

func shippedRosterHasNoWriteTool() bool {
	return rosterHasNoWriteTool(strings.Split(toolsFlagValue, ",")) &&
		rosterHasNoWriteTool(expectedRosterTools)
}

func rosterMatches(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	g := append([]string(nil), got...)
	w := append([]string(nil), want...)
	sort.Strings(g)
	sort.Strings(w)
	for i := range g {
		if g[i] != w[i] {
			return false
		}
	}
	return true
}

// RosterMismatchError is the roster gate's own sentinel: the FIRST
// stream-json record off a `claude --output-format stream-json`
// subprocess was not a system/init record whose tools array is set-equal
// to expectedRosterTools and whose mcp_servers array is empty.
// finishInvoke (claude.go) maps this to a driver_contract_violation
// envelope rather than the usual provider_invocation_failed — the
// mechanism itself failed to confirm its own contract, not the model's
// turn — following the same Fence()-vs-Invoke asymmetry codex's secrets
// slat uses: Fence() cannot spawn a subprocess to check, so it can only
// assert what the shipped argv SHOULD produce (still Enforced, per the
// measurement cited on expectedRosterTools); Invoke/Resume check the
// REAL spawn and hard-refuse on mismatch.
type RosterMismatchError struct {
	Got        []string
	Want       []string
	MCPServers int
	Reason     string
	Said       string
	// Stderr is the subprocess's captured, truncated stderr — attached by
	// the caller (runner.go) after the kill+wait, so the
	// driver_contract_violation envelope this error produces carries at
	// least as much diagnostic evidence as the ordinary
	// provider_invocation_failed path it supersedes, which always
	// appended stderr. A roster mismatch is also evidence-bearing about
	// why the CLI behaved unexpectedly (e.g. a plugin or managed-settings
	// warning printed to stderr), so omitting it here would be a real
	// regression, not a stylistic choice.
	Stderr string
}

func (e *RosterMismatchError) Error() string {
	if e.Said != "" {
		return "claude did not start: " + e.Said
	}
	msg := fmt.Sprintf(
		"claude: system/init roster %v does not match the expected closed roster %v (%s) — "+
			"the shipped claude CLI may have added a tool this driver's --tools list does not "+
			"anticipate; fs/services/net/ledger limits on this run should not be trusted "+
			"until reconciled", e.Got, e.Want, e.Reason)
	if e.Stderr != "" {
		msg += fmt.Sprintf("; stderr: %s", e.Stderr)
	}
	return msg
}

func readGatedStream(r io.Reader, want []string, taps ...*provstream.Tap) (lines [][]byte, mismatch *RosterMismatchError, readErr error) {
	var tap *provstream.Tap
	if len(taps) > 0 {
		tap = taps[0]
	}
	return readGatedStreamObserved(r, want, tap, "", nil)
}

func readGatedStreamObserved(r io.Reader, want []string, tap *provstream.Tap, token string, admitted func()) (lines [][]byte, mismatch *RosterMismatchError, readErr error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return nil, nil, err
		}
		return nil, nil, errNoStreamOutput
	}
	first := hideToken(scanner.Bytes(), token)

	var rec struct {
		Type       string            `json:"type"`
		Subtype    string            `json:"subtype"`
		Tools      []string          `json:"tools"`
		MCPServers []json.RawMessage `json:"mcp_servers"`
		Errors     []string          `json:"errors"`
	}
	if err := json.Unmarshal(first, &rec); err != nil {
		return nil, &RosterMismatchError{Want: want, Reason: fmt.Sprintf("the first record did not parse as JSON: %v", err)}, nil
	}
	if rec.Type != "system" || rec.Subtype != "init" {
		said := ""
		if rec.Type == "result" {
			said = truncate(strings.Join(rec.Errors, "; "), 1000)
		}
		return nil, &RosterMismatchError{Want: want, Said: said, Reason: fmt.Sprintf(
			"the first record was %q/%q, not system/init — failing closed rather "+
				"than scanning ahead for one (a SessionStart hook record arriving first is exactly the "+
				"failure mode --restricted exists to suppress)", rec.Type, rec.Subtype)}, nil
	}
	if !rosterMatches(rec.Tools, want) {
		return nil, &RosterMismatchError{Got: rec.Tools, Want: want, Reason: "tool set mismatch"}, nil
	}
	if len(rec.MCPServers) != 0 {
		return nil, &RosterMismatchError{Got: rec.Tools, Want: want, MCPServers: len(rec.MCPServers), Reason: fmt.Sprintf(
			"mcp_servers has %d entries despite --strict-mcp-config", len(rec.MCPServers))}, nil
	}

	if admitted != nil {
		admitted()
	}
	lines = append(lines, first)
	tap.Line(first)
	for scanner.Scan() {
		line := hideToken(scanner.Bytes(), token)
		lines = append(lines, line)
		tap.Line(line)
	}
	if err := scanner.Err(); err != nil {
		return lines, nil, err
	}
	return lines, nil, nil
}

func reassembleStreamJSON(lines [][]byte) []byte {
	if len(lines) == 0 {
		return []byte("[]")
	}
	out := make([]byte, 0, 2+len(lines))
	out = append(out, '[')
	for i, l := range lines {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, l...)
	}
	out = append(out, ']')
	return out
}
