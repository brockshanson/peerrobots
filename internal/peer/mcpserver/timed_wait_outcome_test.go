package mcpserver

import (
	"context"
	"encoding/json"
	"testing"
)

func TestTimedWaitExplainsDeadlinePublicationAndAbandonment(t *testing.T) {
	const id = "eng_01m6vq5rb8qv646cmt1g839myg"
	deadlineStatus := `{"rows":[{"engagement_id":"` + id + `","state":"idle","lease_state":"invoking","lease":{"pid":42}}]}`
	publishedResult := `{"engagement_id":"` + id + `","turn":1,"seat":"codex","state":"idle","status":"success","digest_verified":true,"response_text":"published after the lease released"}`
	abandonedStatus := `{"rows":[{"engagement_id":"` + id + `","state":"invoking","lease_state":"abandoned","lease":{"pid":42}}]}`
	changedStatus := `{"rows":[{"engagement_id":"` + id + `","state":"invoking","lease_state":"invoking","lease":{"pid":42}}]}`

	t.Run("deadline before publication", func(t *testing.T) {
		srv := &Server{cfg: Config{Getenv: func(string) string { return "" }, RunCLI: func(_ context.Context, args []string) ([]byte, []byte, error) {
			if args[0] != "wait" {
				t.Fatalf("first read argv = %q, want peer wait", args)
			}
			return []byte(deadlineStatus), nil, cliExit(exitAskWaitTimeout)
		}}}
		res := srv.callCLITool(context.Background(), peerStatusTool.Name, json.RawMessage(`{"id":"`+id+`","wait_seconds":1}`))
		if res.IsError {
			t.Fatalf("deadline status = %+v", res)
		}
		got := res.StructuredContent.(map[string]interface{})
		wait := waitFact(t, got)
		if wait["ended"] != "deadline" || got["rows"].([]interface{})[0].(map[string]interface{})["lease_state"] != "invoking" {
			t.Fatalf("deadline must be distinct from the idle row and live lease: %#v", got)
		}
		if len(res.Content) != 1 || res.Content[0].Text == "published after the lease released" {
			t.Fatalf("deadline status offered an unpublished answer: %+v", res.Content)
		}
	})

	t.Run("published result after lease release", func(t *testing.T) {
		srv := &Server{cfg: Config{Getenv: func(string) string { return "" }, RunCLI: func(_ context.Context, args []string) ([]byte, []byte, error) {
			if args[0] != "result" || !hasArg(args, "--wait") {
				t.Fatalf("second read argv = %q, want peer result --wait", args)
			}
			return []byte(publishedResult), nil, nil
		}}}
		res := srv.callCLITool(context.Background(), peerResultTool.Name, json.RawMessage(`{"id":"`+id+`","wait_seconds":1}`))
		if res.IsError || res.StructuredContent.(map[string]interface{})["response_text"] != "published after the lease released" {
			t.Fatalf("published result = %+v", res)
		}
		if wait := waitFact(t, res.StructuredContent.(map[string]interface{})); wait["ended"] != "terminal" {
			t.Fatalf("published terminal result wait = %#v", wait)
		}
	})

	t.Run("abandonment is terminal, not a deadline", func(t *testing.T) {
		srv := &Server{cfg: Config{Getenv: func(string) string { return "" }, RunCLI: func(_ context.Context, args []string) ([]byte, []byte, error) {
			if args[0] != "wait" {
				t.Fatalf("abandoned wait argv = %q", args)
			}
			return []byte(abandonedStatus), nil, nil
		}}}
		res := srv.callCLITool(context.Background(), peerStatusTool.Name, json.RawMessage(`{"id":"`+id+`","wait_seconds":1}`))
		if res.IsError {
			t.Fatalf("abandoned status = %+v", res)
		}
		got := res.StructuredContent.(map[string]interface{})
		if wait := waitFact(t, got); wait["ended"] != "terminal" || got["rows"].([]interface{})[0].(map[string]interface{})["lease_state"] != "abandoned" {
			t.Fatalf("abandonment must remain separately observable: %#v", got)
		}
	})

	t.Run("a native terminal wait survives a present-but-expired lease row", func(t *testing.T) {
		nativeTerminalStaleLease := `{"rows":[{"engagement_id":"` + id + `","state":"idle","lease_state":"idle","lease":{"pid":42,"lease_expires_at":"2000-01-01T00:00:00Z"}}],"wait":{"ended":"terminal","waited_ms":5}}`
		srv := &Server{cfg: Config{Getenv: func(string) string { return "" }, RunCLI: func(_ context.Context, args []string) ([]byte, []byte, error) {
			if args[0] != "wait" {
				t.Fatalf("stale-lease wait argv = %q", args)
			}
			return []byte(nativeTerminalStaleLease), nil, nil
		}}}
		res := srv.callCLITool(context.Background(), peerStatusTool.Name, json.RawMessage(`{"id":"`+id+`","wait_seconds":1}`))
		if res.IsError {
			t.Fatalf("native-wait status = %+v", res)
		}
		got := res.StructuredContent.(map[string]interface{})
		if wait := waitFact(t, got); wait["ended"] != "terminal" {
			t.Fatalf("native wait.ended=terminal was overwritten: %#v", wait)
		}
	})

	t.Run("material change is not a terminal claim", func(t *testing.T) {
		srv := &Server{cfg: Config{Getenv: func(string) string { return "" }, RunCLI: func(_ context.Context, args []string) ([]byte, []byte, error) {
			if args[0] != "wait" {
				t.Fatalf("changed wait argv = %q", args)
			}
			return []byte(changedStatus), nil, nil
		}}}
		res := srv.callCLITool(context.Background(), peerStatusTool.Name, json.RawMessage(`{"id":"`+id+`","wait_seconds":1}`))
		if res.IsError {
			t.Fatalf("changed status = %+v", res)
		}
		if wait := waitFact(t, res.StructuredContent.(map[string]interface{})); wait["ended"] != "changed" {
			t.Fatalf("changed status wait = %#v", wait)
		}
	})
}

func waitFact(t *testing.T, structured map[string]interface{}) map[string]interface{} {
	t.Helper()
	wait, ok := structured["wait"].(map[string]interface{})
	if !ok {
		t.Fatalf("timed read omitted wait outcome: %#v", structured)
	}
	switch wait["waited_ms"].(type) {
	case float64, int64:
	default:
		t.Fatalf("waited_ms is absent or non-numeric: %#v", wait)
	}
	return wait
}

func TestTimedWaitOutcomeIsOnTheMCPWire(t *testing.T) {
	const id = "eng_01m6vq5rb8qv646cmt1g839myg"
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		if args[0] != "wait" {
			t.Fatalf("argv = %q, want peer wait", args)
		}
		return []byte(`{"rows":[{"engagement_id":"` + id + `","state":"idle","lease_state":"invoking"}]}`), nil, cliExit(exitAskWaitTimeout)
	}
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_status","arguments":{"id":"`+id+`","wait_seconds":1}}}`)
	result := responseResult(t, responses[0])
	wait := waitFact(t, structuredContent(t, result))
	if wait["ended"] != "deadline" {
		t.Fatalf("wire wait = %#v, want deadline", wait)
	}
}
