package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	startGrace = 100 * time.Millisecond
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
		time.Sleep(time.Second)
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

func TestACancelThatFailsIsTriedAgain(t *testing.T) {
	was := stopAskPause
	stopAskPause = time.Millisecond
	t.Cleanup(func() { stopAskPause = was })
	for name, stop := range map[string]func(*Server){
		"an ask":  func(s *Server) { s.stopAsk("eng_01m6vq5rb8qv646cmt1g839myg") },
		"a panel": func(s *Server) { s.cancelPanel([]string{"eng_01m6vq5rb8qv646cmt1g839myg"}) },
	} {
		for failures, wantCalls := range map[int]int{1: 2, 9: stopAskAttempts} {
			t.Run(fmt.Sprintf("%s, %d failures", name, failures), func(t *testing.T) {
				srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
				var said bytes.Buffer
				srv.cfg.Stderr = &said
				calls := 0
				srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
					if calls++; calls <= failures {
						return nil, []byte("not yet"), errors.New("exit status 1")
					}
					return []byte(`{}`), nil, nil
				}
				stop(srv)
				if calls != wantCalls {
					t.Errorf("%d tries, want %d", calls, wantCalls)
				}
				if told := strings.Contains(said.String(), "run peer ask kill eng_01m6vq5rb8qv646cmt1g839myg"); told != (failures > 1) {
					t.Errorf("told the operator: %v, %q", told, said.String())
				}
			})
		}
	}
}
