package claude

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func TestRosterMatches(t *testing.T) {
	cases := []struct {
		name string
		got  []string
		want []string
		ok   bool
	}{
		{"exact", []string{"Glob", "Grep", "Read"}, []string{"Glob", "Grep", "Read"}, true},
		{"different order", []string{"Read", "Glob", "Grep"}, []string{"Glob", "Grep", "Read"}, true},
		{"narrower", []string{"Glob", "Grep"}, []string{"Glob", "Grep", "Read"}, false},
		{"wider", []string{"Bash", "Glob", "Grep", "Read"}, []string{"Glob", "Grep", "Read"}, false},
		{"disjoint same length", []string{"Bash", "Write", "Edit"}, []string{"Glob", "Grep", "Read"}, false},
		{"empty vs empty", nil, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := rosterMatches(tc.got, tc.want); got != tc.ok {
				t.Errorf("rosterMatches(%v, %v) = %v, want %v", tc.got, tc.want, got, tc.ok)
			}
		})
	}
}

func want3() []string { return []string{"Glob", "Grep", "Read"} }

func TestReadGatedStream_HappyPath(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"system","subtype":"init","tools":["Glob","Grep","Read"],"mcp_servers":[],"session_id":"s1"}`,
		`{"type":"assistant","message":{"model":"claude-haiku-4-5","content":[{"type":"text","text":"ok"}]}}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"s1"}`,
	}, "\n") + "\n"

	lines, mismatch, err := readGatedStream(strings.NewReader(stream), want3())
	if err != nil {
		t.Fatalf("unexpected read error: %v", err)
	}
	if mismatch != nil {
		t.Fatalf("unexpected mismatch: %v", mismatch)
	}
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want 3", len(lines))
	}
	reassembled := reassembleStreamJSON(lines)
	parsed, perr := parseClaudeEnvelope(reassembled)
	if perr != nil {
		t.Fatalf("reassembled stream did not parse: %v", perr)
	}
	if parsed.Body != "ok" {
		t.Fatalf("parsed.Body = %q, want %q", parsed.Body, "ok")
	}
}

func TestReadGatedStream_ToolMismatch(t *testing.T) {
	stream := `{"type":"system","subtype":"init","tools":["Bash","Glob","Grep","Read"],"mcp_servers":[]}` + "\n" +
		`{"type":"result","result":"ok"}` + "\n"
	lines, mismatch, err := readGatedStream(strings.NewReader(stream), want3())
	if err != nil {
		t.Fatalf("unexpected read error: %v", err)
	}
	if mismatch == nil {
		t.Fatal("expected a roster mismatch for a wider-than-expected roster")
	}
	if lines != nil {
		t.Fatalf("lines must be nil on mismatch (no further bytes forwarded), got %v", lines)
	}
	if len(mismatch.Got) != 4 {
		t.Fatalf("mismatch.Got = %v, want the 4-tool observed roster", mismatch.Got)
	}
}

func TestReadGatedStream_ToolMismatch_Narrower(t *testing.T) {
	stream := `{"type":"system","subtype":"init","tools":["Glob","Read"],"mcp_servers":[]}` + "\n"
	_, mismatch, err := readGatedStream(strings.NewReader(stream), want3())
	if err != nil {
		t.Fatalf("unexpected read error: %v", err)
	}
	if mismatch == nil {
		t.Fatal("expected a roster mismatch for a narrower-than-expected roster")
	}
}

func TestReadGatedStream_MCPServersNonEmpty(t *testing.T) {
	stream := `{"type":"system","subtype":"init","tools":["Glob","Grep","Read"],"mcp_servers":[{"name":"leaked"}]}` + "\n"
	_, mismatch, err := readGatedStream(strings.NewReader(stream), want3())
	if err != nil {
		t.Fatalf("unexpected read error: %v", err)
	}
	if mismatch == nil {
		t.Fatal("expected a roster mismatch for a non-empty mcp_servers array")
	}
	if mismatch.MCPServers != 1 {
		t.Fatalf("mismatch.MCPServers = %d, want 1", mismatch.MCPServers)
	}
}

func TestReadGatedStream_FirstRecordNotInit(t *testing.T) {
	stream := `{"type":"system","subtype":"hook_started","hook_name":"SessionStart:startup"}` + "\n" +
		`{"type":"system","subtype":"init","tools":["Glob","Grep","Read"],"mcp_servers":[]}` + "\n"
	_, mismatch, err := readGatedStream(strings.NewReader(stream), want3())
	if err != nil {
		t.Fatalf("unexpected read error: %v", err)
	}
	if mismatch == nil {
		t.Fatal("expected a roster mismatch when the first record is not system/init, even though init follows")
	}
	if !strings.Contains(mismatch.Reason, "hook_started") {
		t.Fatalf("mismatch.Reason = %q, want it to name the observed type/subtype", mismatch.Reason)
	}
}

func TestReadGatedStream_EmptyStream(t *testing.T) {
	lines, mismatch, err := readGatedStream(strings.NewReader(""), want3())
	if mismatch != nil {
		t.Fatalf("expected NO roster mismatch for an empty stream (this is a process failure, not a contract violation), got %v", mismatch)
	}
	if !errors.Is(err, errNoStreamOutput) {
		t.Fatalf("err = %v, want errNoStreamOutput", err)
	}
	if lines != nil {
		t.Fatalf("lines must be nil on an empty stream, got %v", lines)
	}
}

func TestReadGatedStream_UnparseableFirstLine(t *testing.T) {
	stream := "not json at all\n" + `{"type":"system","subtype":"init","tools":["Glob","Grep","Read"],"mcp_servers":[]}` + "\n"
	_, mismatch, err := readGatedStream(strings.NewReader(stream), want3())
	if err != nil {
		t.Fatalf("unexpected read error: %v", err)
	}
	if mismatch == nil {
		t.Fatal("expected a roster mismatch for an unparseable first line")
	}
}

type errReader struct{ err error }

func (r errReader) Read(p []byte) (int, error) { return 0, r.err }

func TestReadGatedStream_ReadErrorIsNotAMismatch(t *testing.T) {
	sentinel := errors.New("boom")
	_, mismatch, err := readGatedStream(errReader{sentinel}, want3())
	if mismatch != nil {
		t.Fatalf("expected no mismatch on a read error, got %v", mismatch)
	}
	if err == nil {
		t.Fatal("expected a read error to be reported")
	}
}

func TestReadGatedStream_MidStreamReadError_PreservesLines(t *testing.T) {
	sentinel := errors.New("boom mid-stream")
	r := &firstLineThenErrReader{
		first: []byte(`{"type":"system","subtype":"init","tools":["Glob","Grep","Read"],"mcp_servers":[]}` + "\n"),
		err:   sentinel,
	}
	lines, mismatch, err := readGatedStream(r, want3())
	if mismatch != nil {
		t.Fatalf("expected no mismatch (the roster itself was clean), got %v", mismatch)
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want it to wrap %v", err, sentinel)
	}
	if len(lines) != 1 {
		t.Fatalf("lines = %v, want the one valid init line preserved, not dropped", lines)
	}
}

type firstLineThenErrReader struct {
	first []byte
	err   error
	done  bool
}

func (r *firstLineThenErrReader) Read(p []byte) (int, error) {
	if !r.done {
		r.done = true
		n := copy(p, r.first)
		return n, nil
	}
	return 0, r.err
}

func TestReassembleStreamJSON_Empty(t *testing.T) {
	if got := string(reassembleStreamJSON(nil)); got != "[]" {
		t.Fatalf("reassembleStreamJSON(nil) = %q, want []", got)
	}
}

func TestInvoke_RosterMismatch_MapsToDriverContractViolation(t *testing.T) {
	root := t.TempDir()
	mismatch := &RosterMismatchError{Got: []string{"Bash", "Glob", "Grep", "Read"}, Want: want3(), Reason: "tool set mismatch"}
	d := New(Config{Runner: &fakeRunner{err: mismatch}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "brief")
	if err != nil {
		t.Fatalf("Invoke returned a Go error (should be an envelope): %v", err)
	}
	if env.Status != envelope.StatusError {
		t.Fatalf("Status = %q, want %q", env.Status, envelope.StatusError)
	}
	if env.Error == nil || env.Error.Code != "driver_contract_violation" {
		t.Fatalf("Error = %+v, want code driver_contract_violation", env.Error)
	}
	if !strings.Contains(env.Error.Message, "limits on this run should not be trusted") {
		t.Fatalf("Error.Message = %q, must say the limits should not be trusted until reconciled", env.Error.Message)
	}
}

func TestReadGatedStream_RealCaptureFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "claude-stream-2.1.283.ndjson"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	lines, mismatch, readErr := readGatedStream(bytes.NewReader(raw), expectedRosterTools)
	if readErr != nil {
		t.Fatalf("unexpected read error against a real capture: %v", readErr)
	}
	if mismatch != nil {
		t.Fatalf("unexpected mismatch against a real, roster-clean capture: %v", mismatch)
	}
	if len(lines) != 6 {
		t.Fatalf("got %d lines, want 6 (the exact line count of the real capture)", len(lines))
	}

	reassembled := reassembleStreamJSON(lines)
	parsed, perr := parseClaudeEnvelope(reassembled)
	if perr != nil {
		t.Fatalf("parseClaudeEnvelope on the reassembled real capture: %v", perr)
	}
	if parsed.Body != "ok" {
		t.Fatalf("parsed.Body = %q, want %q", parsed.Body, "ok")
	}
	if parsed.IsError {
		t.Fatal("parsed.IsError = true on a real successful capture")
	}
	if parsed.SessionID != "7909c7b1-c66c-4e78-b470-0d4790dc66da" {
		t.Fatalf("parsed.SessionID = %q, want the real captured session id", parsed.SessionID)
	}
	if parsed.Usage == nil || parsed.Usage.ListEquivalentMicros == nil {
		t.Fatal("parsed.Usage / ListEquivalentMicros nil — the real capture's cost/usage fields did not survive the pipeline")
	}
	if got := *parsed.Usage.ListEquivalentMicros; got < 4900 || got > 4970 {
		t.Fatalf("ListEquivalentMicros = %d, want ~4934 (from the fixture's real total_cost_usd)", got)
	}
	if parsed.Usage.ListBasis == nil || *parsed.Usage.ListBasis != envelope.BasisProviderReported {
		t.Fatalf("expected list_basis=%q, got %+v", envelope.BasisProviderReported, parsed.Usage.ListBasis)
	}
	if parsed.Billing.Mode != envelope.BillingSubscription || parsed.Billing.Observed != "apiKeySource=none" {
		t.Fatalf("the real fixture's system/init carries apiKeySource=none, which must observe a subscription, got %+v", parsed.Billing)
	}
}

func TestRosterMismatchError_MessageNamesTheBeadAndTheRoster(t *testing.T) {
	err := &RosterMismatchError{Got: []string{"Bash", "Glob", "Grep", "Read"}, Want: want3(), Reason: "tool set mismatch"}
	msg := err.Error()
	for _, want := range []string{"should not be trusted", "Bash", "Glob", "Grep", "Read"} {
		if !strings.Contains(msg, want) {
			t.Errorf("RosterMismatchError.Error() = %q, must contain %q", msg, want)
		}
	}
}

func TestRosterHasNoWriteTool(t *testing.T) {
	cases := []struct {
		name   string
		roster []string
		want   bool
	}{
		{"shipped argv order", strings.Split(toolsFlagValue, ","), true},
		{"shipped CLI-reported order", expectedRosterTools, true},
		{"plus Write", []string{"Read", "Glob", "Grep", "Write"}, false},
		{"plus Edit", []string{"Read", "Glob", "Grep", "Edit"}, false},
		{"plus NotebookEdit", []string{"Read", "Glob", "Grep", "NotebookEdit"}, false},
		{"plus Bash", []string{"Read", "Glob", "Grep", "Bash"}, false},
		{"plus Monitor (shell-bearing)", []string{"Read", "Glob", "Grep", "Monitor"}, false},
		{"plus an unclassified tool", []string{"Read", "Glob", "Grep", "FutureTool"}, false},
		{"empty roster", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := rosterHasNoWriteTool(c.roster); got != c.want {
				t.Fatalf("rosterHasNoWriteTool(%q) = %v, want %v", c.roster, got, c.want)
			}
		})
	}
}

func TestNoFSWriteTool_DerivedFromShippedRoster(t *testing.T) {
	d := &Driver{}
	if got, want := d.NoFSWriteTool(), shippedRosterHasNoWriteTool(); got != want {
		t.Fatalf("NoFSWriteTool() = %v, want the roster-derived %v", got, want)
	}
	if !d.NoFSWriteTool() {
		t.Fatal("NoFSWriteTool() = false for the shipped Read,Glob,Grep roster, want true")
	}
}
