package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func stdoutFrames(t *testing.T, stdout *bytes.Buffer) []map[string]interface{} {
	t.Helper()
	var frames []map[string]interface{}
	sc := bufio.NewScanner(bytes.NewReader(stdout.Bytes()))
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		var m map[string]interface{}
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("bad frame %q: %v", sc.Text(), err)
		}
		frames = append(frames, m)
	}
	return frames
}

func TestProgressSilentWithoutToken(t *testing.T) {
	srv, stdout, _ := newTestServer(t, succeedingLauncher(t))
	srv.handleLine(context.Background(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"hi"}}}`)
	frames := stdoutFrames(t, stdout)
	if len(frames) != 1 || frames[0]["method"] != nil {
		t.Fatalf("frames without a token = %v, want only the result", frames)
	}
}

func TestProgressBeforeResultWithToken(t *testing.T) {
	before := progressInterval
	progressInterval = 20 * time.Millisecond
	t.Cleanup(func() { progressInterval = before })
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	var polls atomic.Int32
	twoPolls := make(chan struct{})
	a3CLI(srv, func(args []string) ([]byte, error) {
		if args[0] == "status" {
			if polls.Add(1) == 2 {
				close(twoPolls)
			}
			return []byte(`{"rows":[{"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","state":"invoking"}]}`), nil
		}
		select {
		case <-twoPolls:
		case <-time.After(10 * time.Second):
			t.Error("the progress ticker never polled status twice")
		}
		return []byte(timeoutObject), cliExit(exitAskWaitTimeout)
	})
	srv.handleLine(context.Background(), `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"_meta":{"progressToken":"tok-1"},"name":"peer_ask","arguments":{"seat":"codex","request":"hi","wait_seconds":5}}}`)
	frames := stdoutFrames(t, stdout)
	if len(frames) < 3 {
		t.Fatalf("frames = %v, want 2+ notifications then the result", frames)
	}
	last := 0.0
	for i, f := range frames[:len(frames)-1] {
		if f["method"] != "notifications/progress" {
			t.Fatalf("frame %d is not a progress notification: %v", i, f)
		}
		p := f["params"].(map[string]interface{})
		if p["progressToken"] != "tok-1" {
			t.Fatalf("token not echoed: %v", p)
		}
		if _, has := p["total"]; has {
			t.Fatalf("a total was sent: %v", p)
		}
		n := p["progress"].(float64)
		if n <= last {
			t.Fatalf("progress did not increase: %v after %v", n, last)
		}
		last = n
		if msg, _ := p["message"].(string); !strings.Contains(msg, "eng_01m6vq5rb8qv646cmt1g839myg") {
			t.Fatalf("message does not name the engagement: %q", msg)
		}
	}
	if frames[len(frames)-1]["id"] != float64(7) {
		t.Fatalf("the result is not last: %v", frames[len(frames)-1])
	}
	ticked := false
	for _, f := range frames {
		if p, ok := f["params"].(map[string]interface{}); ok && strings.Contains(p["message"].(string), "state invoking") {
			ticked = true
		}
	}
	if !ticked {
		t.Fatalf("no in-wait notification read the status state: %v", frames)
	}
}

func TestProgressIgnoresAMalformedToken(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	for _, params := range []string{`{"_meta":{"progressToken":{"x":1}}}`, `{"_meta":{"progressToken":null}}`, `{}`} {
		if srv.wantsProgress(srv.withProgress(context.Background(), json.RawMessage(params))) {
			t.Errorf("%s was taken as a progress token", params)
		}
	}
	if !srv.wantsProgress(srv.withProgress(context.Background(), json.RawMessage(`{"_meta":{"progressToken":42}}`))) {
		t.Error("an integer token was refused")
	}
}
