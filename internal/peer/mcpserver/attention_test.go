package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	attnEngA = "eng_01hzy8v2q3r4s5t6v7w8x9y0za"
	attnDlgA = "dlg_01hzy8v2q3r4s5t6v7w8x9y0za"
	attnEngB = "eng_01hzy8v2q3r4s5t6v7w8x9y0zb"
	attnDlgB = "dlg_01hzy8v2q3r4s5t6v7w8x9y0zb"
)

type attnFake struct {
	rows         []attentionRow
	statusErr    error
	statusCalls  int
	resultFor    string
	resultAnswer string
}

func (f *attnFake) run(_ context.Context, args []string) ([]byte, []byte, error) {
	if args[0] == "status" && args[len(args)-1] != "--all" {
		return []byte(`{"rows":[],"status_version":"v1:x"}`), nil, nil
	}
	if args[0] == "status" {
		f.statusCalls++
		if f.statusErr != nil {
			return nil, nil, f.statusErr
		}
		b, _ := json.Marshal(map[string]interface{}{"rows": f.rows, "status_version": "v1:x"})
		return b, nil, nil
	}
	if args[0] == "result" && f.resultFor != "" {
		b, _ := json.Marshal(map[string]interface{}{
			"engagement_id": f.resultFor,
			"turn":          1,
			"seat":          "codex",
			"status":        "success",
			"response_text": f.resultAnswer,
			"warnings":      []interface{}{},
			"model":         map[string]interface{}{},
			"receipt": map[string]interface{}{
				"answerer":        "a",
				"record_location": "b",
				"allowance":       "c",
			},
		})
		return b, nil, nil
	}
	return []byte(`{"ready":true}`), nil, nil
}

func attnServer(f *attnFake, on bool) *Server {
	s := New(Config{RunCLI: f.run, AttentionFooter: on, Getenv: func(string) string { return "" }})
	s.attention.every = 0
	return s
}

func attnCall(t *testing.T, s *Server, name, args string) *toolResult {
	t.Helper()
	params, _ := json.Marshal(map[string]interface{}{"name": name, "arguments": json.RawMessage(args)})
	got, rpcErr := s.handleToolsCall(context.Background(), params, eraModern)
	if rpcErr != nil {
		t.Fatalf("%s: rpc error %+v", name, rpcErr)
	}
	return got.(*toolResult)
}

var attnFooterShape = regexp.MustCompile(`^peer: \d+ other delegations? changed: (?:(?:dlg|eng)_[0-9a-z]{26} (?:failed|needs-you|result-ready)(?:; |))+(?:; \+\d+ more)?\. Call peer_status for details\.$`)

func attnFooter(res *toolResult) string {
	for _, b := range res.Content {
		if strings.HasPrefix(b.Text, "peer: ") && strings.Contains(b.Text, "Call peer_status") {
			return b.Text
		}
	}
	return ""
}

func TestAttentionFooterFiresOncePerTransition(t *testing.T) {
	f := &attnFake{rows: []attentionRow{
		{EngagementID: attnEngA, DelegationID: attnDlgA, State: "running", Disposition: "active"},
		{EngagementID: attnEngB, DelegationID: attnDlgB, State: "idle", Disposition: "recent"},
	}}
	s := attnServer(f, true)

	if got := attnFooter(attnCall(t, s, "peer_doctor", `{}`)); got != "" {
		t.Fatalf("the first call is a silent baseline, even with an unharvested result already waiting: %q", got)
	}
	if got := attnFooter(attnCall(t, s, "peer_doctor", `{}`)); got != "" {
		t.Fatalf("nothing changed, so no footer: %q", got)
	}

	f.rows[0].State, f.rows[0].Disposition = "error", "needs-you"
	res := attnCall(t, s, "peer_doctor", `{}`)
	got := attnFooter(res)
	if got != "peer: 1 other delegation changed: "+attnDlgA+" failed. Call peer_status for details." {
		t.Fatalf("footer = %q", got)
	}
	if !attnFooterShape.MatchString(got) {
		t.Fatalf("footer leaves the closed vocabulary: %q", got)
	}
	if res.Content[0].Text == got {
		t.Fatal("the footer must follow the reply, not replace it")
	}

	if got := attnFooter(attnCall(t, s, "peer_doctor", `{}`)); got != "" {
		t.Fatalf("a transition is reported once, not on every later call: %q", got)
	}
}

func TestAttentionFooterSkipsTheDelegationTheCallNamed(t *testing.T) {
	f := &attnFake{rows: []attentionRow{
		{EngagementID: attnEngA, DelegationID: attnDlgA, State: "running", Disposition: "active"},
		{EngagementID: attnEngB, DelegationID: attnDlgB, State: "running", Disposition: "active"},
	}}
	s := attnServer(f, true)
	attnCall(t, s, "peer_doctor", `{}`)
	f.rows[0].State, f.rows[0].Disposition = "idle", "recent"
	f.rows[1].State, f.rows[1].Disposition = "idle", "recent"

	got := attnFooter(attnCall(t, s, "peer_result", `{"id":"`+attnDlgA+`"}`))
	if strings.Contains(got, attnDlgA) || !strings.Contains(got, attnDlgB+" result-ready") {
		t.Fatalf("the named delegation is the call's own answer; only the other one belongs in the footer: %q", got)
	}
}

func TestAttentionFooterPeerStatusRebaselinesSilently(t *testing.T) {
	f := &attnFake{rows: []attentionRow{{EngagementID: attnEngA, State: "running", Disposition: "active"}}}
	s := attnServer(f, true)
	attnCall(t, s, "peer_doctor", `{}`)
	f.rows[0].Disposition = "needs-you"
	if got := attnFooter(attnCall(t, s, "peer_status", `{}`)); got != "" {
		t.Fatalf("peer_status is the observe surface itself; it carries no footer: %q", got)
	}
	if got := attnFooter(attnCall(t, s, "peer_doctor", `{}`)); got != "" {
		t.Fatalf("what peer_status already showed is not news: %q", got)
	}
}

func TestAttentionFooterNamesAtMostThree(t *testing.T) {
	var rows []attentionRow
	for _, c := range "abcde" {
		rows = append(rows, attentionRow{EngagementID: "eng_01hzy8v2q3r4s5t6v7w8x9y0z" + string(c), State: "running", Disposition: "active"})
	}
	f := &attnFake{rows: rows}
	s := attnServer(f, true)
	attnCall(t, s, "peer_doctor", `{}`)
	for i := range f.rows {
		f.rows[i].Disposition = "needs-you"
	}
	got := attnFooter(attnCall(t, s, "peer_doctor", `{}`))
	if !strings.HasPrefix(got, "peer: 5 other delegations changed: ") || !strings.Contains(got, "; +2 more.") || !attnFooterShape.MatchString(got) {
		t.Fatalf("footer = %q", got)
	}
}

func TestAttentionFooterOffOrUnreadableLeavesTheReplyAlone(t *testing.T) {
	f := &attnFake{}
	off := attnServer(f, false)
	attnCall(t, off, "peer_doctor", `{}`)
	if f.statusCalls != 0 {
		t.Fatalf("a server without AttentionFooter must not read status: %d calls", f.statusCalls)
	}

	f.statusErr = errors.New("registry unreadable")
	on := attnServer(f, true)
	res := attnCall(t, on, "peer_doctor", `{}`)
	if len(res.Content) != 1 || res.IsError {
		t.Fatalf("a failed status read must leave the reply as it was: %+v", res)
	}
}

func TestAttentionFooterIgnoresHandlesQuotedInAnswerText(t *testing.T) {
	f := &attnFake{
		rows: []attentionRow{
			{EngagementID: attnEngA, DelegationID: attnDlgA, State: "running", Disposition: "active"},
			{EngagementID: attnEngB, DelegationID: attnDlgB, State: "running", Disposition: "active"},
		},
		resultFor:    attnDlgA,
		resultAnswer: "see " + attnDlgB + " for the related run",
	}
	s := attnServer(f, true)
	clock := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	s.attention.now = func() time.Time { return clock }
	s.attention.every = attentionReadEvery

	attnCall(t, s, "peer_doctor", `{}`)

	f.rows[1].State, f.rows[1].Disposition = "error", "needs-you"

	for i := 0; i < 100; i++ {
		res := attnCall(t, s, "peer_result", `{"id":"`+attnDlgA+`"}`)
		if got := attnFooter(res); got != "" {
			t.Fatalf("refresh %d: no status read is due yet, so no footer should appear: %q", i, got)
		}
		if !strings.Contains(res.Content[0].Text, attnDlgB) {
			t.Fatalf("refresh %d: fixture answer should quote B's handle in the rendered text: %q", i, res.Content[0].Text)
		}
	}

	clock = clock.Add(attentionReadEvery)
	got := attnFooter(attnCall(t, s, "peer_doctor", `{}`))
	if got != "peer: 1 other delegation changed: "+attnDlgB+" failed. Call peer_status for details." {
		t.Fatalf("B's id merely being quoted inside A's answer text must not mark B touched; the next eligible turn must still get B's alert exactly once: footer = %q", got)
	}

	clock = clock.Add(attentionReadEvery)
	if got := attnFooter(attnCall(t, s, "peer_doctor", `{}`)); got != "" {
		t.Fatalf("B's alert must not repeat on a later turn: %q", got)
	}
}

func TestAttentionFooterIgnoresHandlesQuotedInRequestProse(t *testing.T) {
	f := &attnFake{rows: []attentionRow{
		{EngagementID: attnEngA, DelegationID: attnDlgA, State: "running", Disposition: "active"},
		{EngagementID: attnEngB, DelegationID: attnDlgB, State: "running", Disposition: "active"},
	}}
	s := attnServer(f, true)
	clock := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	s.attention.now = func() time.Time { return clock }
	s.attention.every = attentionReadEvery

	attnCall(t, s, "peer_doctor", `{}`)

	f.rows[1].State, f.rows[1].Disposition = "error", "needs-you"

	nudgeArgs := `{"id":"` + attnDlgA + `","message":"see ` + attnDlgB + ` for the related run"}`
	for i := 0; i < 100; i++ {
		res := attnCall(t, s, "peer_steer", nudgeArgs)
		if got := attnFooter(res); got != "" {
			t.Fatalf("refresh %d: no status read is due yet, so no footer should appear: %q", i, got)
		}
	}

	clock = clock.Add(attentionReadEvery)
	got := attnFooter(attnCall(t, s, "peer_doctor", `{}`))
	if got != "peer: 1 other delegation changed: "+attnDlgB+" failed. Call peer_status for details." {
		t.Fatalf("B's id merely being quoted inside A's nudge message must not mark B touched; the next eligible turn must still get B's alert exactly once: footer = %q", got)
	}

	clock = clock.Add(attentionReadEvery)
	if got := attnFooter(attnCall(t, s, "peer_doctor", `{}`)); got != "" {
		t.Fatalf("B's alert must not repeat on a later turn: %q", got)
	}
}

func TestAttentionFooterStructuredContentCoversResultEngagementID(t *testing.T) {
	f := &attnFake{
		rows: []attentionRow{
			{EngagementID: attnEngA, DelegationID: attnDlgA, State: "running", Disposition: "active"},
			{EngagementID: attnEngB, DelegationID: attnDlgB, State: "running", Disposition: "active"},
		},
		resultFor:    attnEngA,
		resultAnswer: "nothing relevant here",
	}
	s := attnServer(f, true)
	attnCall(t, s, "peer_doctor", `{}`)

	f.rows[0].State, f.rows[0].Disposition = "idle", "recent"
	f.rows[1].State, f.rows[1].Disposition = "error", "needs-you"

	res := attnCall(t, s, "peer_result", `{"latest":true}`)
	if touched := requestHandles(peerResultTool.Name, json.RawMessage(`{"latest":true}`)); len(touched) != 0 {
		t.Fatalf("latest=true carries no id field; request args must contribute nothing: %v", touched)
	}
	got := attnFooter(res)
	if got != "peer: 1 other delegation changed: "+attnDlgB+" failed. Call peer_status for details." {
		t.Fatalf("A's own transition - named only via StructuredContent's engagement_id, never in the request args - must be suppressed while B's unrelated transition is announced: footer = %q", got)
	}
}

func TestAttentionFooterStructuredContentCoversPanelChild(t *testing.T) {
	f := &attnFake{rows: []attentionRow{
		{EngagementID: attnEngA, DelegationID: attnDlgA, State: "running", Disposition: "active"},
		{EngagementID: attnEngB, DelegationID: attnDlgB, State: "running", Disposition: "active"},
	}}
	s := attnServer(f, true)
	attnCall(t, s, "peer_doctor", `{}`)

	f.rows[0].State, f.rows[0].Disposition = "idle", "recent"
	f.rows[1].State, f.rows[1].Disposition = "error", "needs-you"

	panel := map[string]interface{}{
		"parent_engagement_id": "eng_01hzy8v2q3r4s5t6v7w8x9y0zp",
		"state":                "done",
		"voices": []interface{}{
			map[string]interface{}{"voice": float64(0), "engagement_id": attnEngA, "result": map[string]interface{}{"response_text": "voice 0's answer"}},
		},
	}
	res := &toolResult{Content: []contentBlock{{Type: "text", Text: "voice 0: voice 0's answer"}}, StructuredContent: panel}
	got := attnFooter(s.withAttention(context.Background(), peerAskTool.Name, json.RawMessage(`{"seats":["codex"],"request":"go"}`), res))
	if got != "peer: 1 other delegation changed: "+attnDlgB+" failed. Call peer_status for details." {
		t.Fatalf("A's transition, named only as a panel child's engagement_id, must be suppressed while B's unrelated transition is announced: footer = %q", got)
	}
}

func TestAttentionFooterBypassesInspectorReads(t *testing.T) {
	f := &attnFake{rows: []attentionRow{
		{EngagementID: attnEngA, DelegationID: attnDlgA, State: "running", Disposition: "active"},
		{EngagementID: attnEngB, DelegationID: attnDlgB, State: "running", Disposition: "active"},
	}}
	s := New(Config{RunCLI: f.run, AttentionFooter: true, Getenv: func(k string) string {
		if k == experimentalEnv {
			return "1"
		}
		return ""
	}})
	s.attention.every = 0

	attnCall(t, s, "peer_doctor", `{}`)
	baseStatusCalls := f.statusCalls

	f.rows[1].State, f.rows[1].Disposition = "error", "needs-you"

	for i := 0; i < 100; i++ {
		res := attnCall(t, s, "peer_inspect", `{"id":"`+attnEngA+`"}`)
		if got := attnFooter(res); got != "" {
			t.Fatalf("inspector read %d: an inspector read must never carry a footer: %q", i, got)
		}
	}
	if f.statusCalls != baseStatusCalls {
		t.Fatalf("inspector reads must never run the tracker's own status --all read: before=%d after=%d", baseStatusCalls, f.statusCalls)
	}

	got := attnFooter(attnCall(t, s, "peer_doctor", `{}`))
	if got != "peer: 1 other delegation changed: "+attnDlgB+" failed. Call peer_status for details." {
		t.Fatalf("the next model-facing call must still get B's alert exactly once, undisturbed by 100 inspector reads: footer = %q", got)
	}

	if got := attnFooter(attnCall(t, s, "peer_doctor", `{}`)); got != "" {
		t.Fatalf("B's alert must not repeat on a later turn: %q", got)
	}
}

func TestAttentionFooterBypassesAppOnlyReadsByMeta(t *testing.T) {
	if !appOnlyToolNames()[peerInspectorReadTool.Name] {
		t.Fatal("peer_inspector_read's own ui.visibility is \"app\" (inspector.go); appOnlyToolNames must find it")
	}
	f := &attnFake{rows: []attentionRow{
		{EngagementID: attnEngA, DelegationID: attnDlgA, State: "running", Disposition: "active"},
		{EngagementID: attnEngB, DelegationID: attnDlgB, State: "running", Disposition: "active"},
	}}
	s := New(Config{RunCLI: f.run, AttentionFooter: true, Getenv: func(string) string { return "" }})
	baseStatusCalls := f.statusCalls

	res := &toolResult{Content: []contentBlock{{Type: "text", Text: "app-only read"}}, StructuredContent: map[string]interface{}{"engagement_id": attnEngA}}
	got := attnFooter(s.withAttention(context.Background(), peerInspectorReadTool.Name, json.RawMessage(`{"operation":"status","id":"`+attnEngA+`"}`), res))
	if got != "" {
		t.Fatalf("an app-only read must never carry a footer: %q", got)
	}
	if f.statusCalls != baseStatusCalls {
		t.Fatalf("an app-only read must never run the tracker's own status --all read: before=%d after=%d", baseStatusCalls, f.statusCalls)
	}
}

func TestAttentionFooterReadsAtMostOncePerInterval(t *testing.T) {
	f := &attnFake{rows: []attentionRow{
		{EngagementID: attnEngA, DelegationID: attnDlgA, State: "running", Disposition: "active"},
		{EngagementID: attnEngB, DelegationID: attnDlgB, State: "running", Disposition: "active"},
	}}
	s := attnServer(f, true)
	clock := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	s.attention.now = func() time.Time { return clock }
	s.attention.every = 30 * time.Second

	attnCall(t, s, "peer_doctor", `{}`)
	f.rows[0].State, f.rows[0].Disposition = "idle", "recent"
	f.rows[1].State, f.rows[1].Disposition = "error", "needs-you"
	clock = clock.Add(10 * time.Second)
	if got := attnFooter(attnCall(t, s, "peer_result", `{"id":"`+attnDlgA+`"}`)); got != "" || f.statusCalls != 1 {
		t.Fatalf("inside the interval the registry is not read: footer=%q reads=%d", got, f.statusCalls)
	}

	clock = clock.Add(25 * time.Second)
	got := attnFooter(attnCall(t, s, "peer_doctor", `{}`))
	if f.statusCalls != 2 || got != "peer: 1 other delegation changed: "+attnDlgB+" failed. Call peer_status for details." {
		t.Fatalf("after the interval the change is reported, minus the delegation an earlier call already named: footer=%q reads=%d", got, f.statusCalls)
	}

	clock = clock.Add(time.Second)
	attnCall(t, s, "peer_status", `{}`)
	if f.statusCalls != 3 {
		t.Fatalf("peer_status always re-baselines: reads=%d", f.statusCalls)
	}
}

var requestIDFieldIdLikeKey = regexp.MustCompile(`^(id|plan_id|voice|diff_voice)$`)

func TestRequestIDFieldsMatchToolSchemas(t *testing.T) {
	all := []tool{
		peerAskTool, peerStatusTool, peerResultTool, peerSteerTool, peerDoctorTool, peerAckTool,
		peerHireTool, peerHireReviewTool, peerHireLandTool, peerHireAbandonTool,
		peerConfirmProbeTool, peerInspectTool, peerInspectorReadTool,
	}
	bypassed := func(name string) bool { return name == peerInspectTool.Name || appOnlyToolNames()[name] }

	seen := map[string]bool{}
	for _, tl := range all {
		if seen[tl.Name] {
			t.Fatalf("test fixture lists %s twice; fix the fixture, not the production map", tl.Name)
		}
		seen[tl.Name] = true

		schema, ok := tl.InputSchema.(map[string]interface{})
		if !ok {
			t.Fatalf("%s: InputSchema is not an object", tl.Name)
		}
		props, _ := schema["properties"].(map[string]interface{})

		for _, f := range requestIDFields[tl.Name] {
			if _, ok := props[f]; !ok {
				t.Errorf("%s: requestIDFields names %q but the tool's own InputSchema has no such property", tl.Name, f)
			}
		}

		if bypassed(tl.Name) {
			if len(requestIDFields[tl.Name]) != 0 {
				t.Errorf("%s: bypasses the attention tracker entirely, so requestIDFields must have no entry for it, found %v", tl.Name, requestIDFields[tl.Name])
			}
			continue
		}
		want := map[string]bool{}
		for _, f := range requestIDFields[tl.Name] {
			want[f] = true
		}
		for p := range props {
			if requestIDFieldIdLikeKey.MatchString(p) && !want[p] {
				t.Errorf("%s: schema property %q looks like a handle id but is not named in requestIDFields", tl.Name, p)
			}
		}
	}

	for name := range requestIDFields {
		if !seen[name] {
			t.Errorf("requestIDFields names tool %q, which this test's own tool list does not know about - add it to the `all` fixture above", name)
		}
	}
}
