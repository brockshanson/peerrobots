package main

import (
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"testing"
	"time"
)

func TestDefaultAskTimeout_Precedence(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cases := []struct {
		name string
		seat string
		vars map[string]string
		want time.Duration
	}{
		{"unset is unbounded", "codex", nil, 0},
		{"global applies", "codex", map[string]string{"PEER_ASK_TIMEOUT": "90s"}, 90 * time.Second},
		{"per-seat wins", "claude", map[string]string{"PEER_ASK_TIMEOUT": "90s", "PEER_ASK_TIMEOUT_CLAUDE": "5m"}, 5 * time.Minute},
		{"other seat's var ignored", "gemini", map[string]string{"PEER_ASK_TIMEOUT_CODEX": "5m"}, 0},
		{"dash maps to underscore", "my-seat", map[string]string{"PEER_ASK_TIMEOUT_MY_SEAT": "2s"}, 2 * time.Second},
	}
	for _, c := range cases {
		got, err := defaultAskTimeout(c.seat, env(c.vars))
		if err != nil || got != c.want {
			t.Errorf("%s: got %v, %v; want %v", c.name, got, err, c.want)
		}
	}
	for _, bad := range []string{"soon", "0s", "-1m"} {
		if _, err := defaultAskTimeout("codex", env(map[string]string{"PEER_ASK_TIMEOUT": bad})); err == nil || !strings.Contains(err.Error(), "PEER_ASK_TIMEOUT") {
			t.Errorf("PEER_ASK_TIMEOUT=%q: err=%v, want a usage error naming the variable", bad, err)
		}
	}
}

func TestAskTimeout_EnvBudgetBehavesLikeTheFlag(t *testing.T) {
	h := newAskTimeoutEnv(t)
	h.holdWorkerExits(t)
	h.env = append(h.env, "PEER_ASK_TIMEOUT_CODEX=1s")
	t.Cleanup(func() { h.releaseProvider(t) })

	_, stderr, code := h.run(t, "ask", "codex", "slow work")
	if code != exitWaitTimeout {
		t.Fatalf("ask with PEER_ASK_TIMEOUT_CODEX=1s exit=%d, want %d; stderr=%s", code, exitWaitTimeout, stderr)
	}
	id := engagementIDPattern.FindString(stderr)
	if id == "" || !strings.Contains(stderr, "still running") {
		t.Fatalf("env-budget expiry stderr lacks id/still-running hint: %q", stderr)
	}
	h.releaseProvider(t)
	waitForDetachedTerminalState(t, h.registryRoot, id, registry.StateIdle, h.workerDoneDir)
}

func TestAskTimeout_EnvBudgetIgnoredByDetach(t *testing.T) {
	h := newAskTimeoutEnv(t)
	h.holdWorkerExits(t)
	h.env = append(h.env, "PEER_ASK_TIMEOUT=1s")
	t.Cleanup(func() { h.releaseProvider(t) })

	stdout, stderr, code := h.run(t, "ask", "codex", "slow work", "--detach")
	if code != exitOK {
		t.Fatalf("ask --detach with PEER_ASK_TIMEOUT set exit=%d, want 0 (not a usage error); stderr=%s", code, stderr)
	}
	if id := engagementIDPattern.FindString(stdout + stderr); id != "" {
		h.releaseProvider(t)
		waitForDetachedTerminalState(t, h.registryRoot, id, registry.StateIdle, h.workerDoneDir)
	}
}
