package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAnAskThatIsSlowToStartStillAnswersTheHost(t *testing.T) {
	was := startGrace
	startGrace = 20 * time.Millisecond
	t.Cleanup(func() { startGrace = was })
	argv := []string{"ask", "codex", "--detach", "--json", "--", "hi"}
	for name, call := range map[string]func(*Server, context.Context) *toolResult{
		"one seat": func(s *Server, ctx context.Context) *toolResult { return s.callTimedAsk(ctx, argv, 0) },
		"a panel":  func(s *Server, ctx context.Context) *toolResult { return s.callPanelAsk(ctx, argv, false, 0) },
	} {
		t.Run(name, func(t *testing.T) {
			srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
			release := make(chan struct{})
			defer close(release)
			recordingCLI(srv, func([]string) ([]byte, error) {
				select {
				case <-release:
				case <-time.After(3 * time.Second):
				}
				return nil, nil
			})
			res := call(srv, context.Background())
			if !res.IsError || !strings.Contains(res.Content[0].Text, "still starting") || !strings.Contains(res.Content[0].Text, "peer_status") {
				t.Fatalf("answer %+v", res)
			}
		})
	}
	if limit := defaultAskWaitSeconds*time.Second + was; limit >= codexToolTimeoutSeconds*time.Second {
		t.Errorf("the answer may take %s, past Codex's own limit", limit)
	}
}

func TestACancelledAskThatIsSlowToStartIsStopped(t *testing.T) {
	was := startGrace
	startGrace = time.Millisecond
	t.Cleanup(func() { startGrace = was })
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	call := &inflightCall{cancel: func() {}}
	var killed atomic.Bool
	recordingCLI(srv, func(args []string) ([]byte, error) {
		if args[1] == "kill" {
			killed.Store(true)
			return []byte(`{}`), nil
		}
		srv.inflight.mu.Lock()
		call.cancelled = true
		srv.inflight.mu.Unlock()
		time.Sleep(100 * time.Millisecond)
		return []byte(detachedObject), nil
	})
	ctx := context.WithValue(context.Background(), inflightKey{}, call)
	if res := srv.callTimedAsk(ctx, []string{"ask", "codex", "--detach", "--json", "--", "hi"}, 0); !res.IsError || !killed.Load() {
		t.Fatalf("the ask was left running: %+v", res)
	}
}

func TestASlowStartSendsProgress(t *testing.T) {
	was := progressInterval
	progressInterval = 10 * time.Millisecond
	t.Cleanup(func() { progressInterval = was })
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	var out bytes.Buffer
	srv.cfg.Stdout = &out
	recordingCLI(srv, func([]string) ([]byte, error) { time.Sleep(200 * time.Millisecond); return nil, nil })
	ctx := srv.withProgress(context.Background(), json.RawMessage(`{"_meta":{"progressToken":"t"}}`))
	if _, _, err := srv.startAsk(ctx, nil, 1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Still starting the ask") {
		t.Errorf("progress %q", out.String())
	}
}
