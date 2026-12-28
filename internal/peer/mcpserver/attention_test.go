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
	rows        []attentionRow
	statusErr   error
	statusCalls int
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
