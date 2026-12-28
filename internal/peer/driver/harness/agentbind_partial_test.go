package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// appendRaw writes raw bytes to a session's bind file WITHOUT the trailing
// newline Bind always writes — the only way to reproduce what a reader sees
// when it observes the file mid-append.
func appendRaw(t *testing.T, root, sessionID, raw string) {
	t.Helper()
	path := agentBindPath(root, sessionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	if _, err := f.WriteString(raw); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestAgentBind_IncompleteTailIsInvisibleNotFatal(t *testing.T) {
	root := filepath.Join(t.TempDir(), "agentbind")
	if err := Bind(root, "sess-tail", "agent-a", "nester", "eng_a"); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	appendRaw(t, root, "sess-tail", `{"agent_id":"agent-b","agent_type":"nester","engagement_i`)

	got, err := Lookup(root, "sess-tail", "agent-a")
	if err != nil {
		t.Fatalf("Lookup over an incomplete tail must not error, got %v", err)
	}
	if got != "eng_a" {
		t.Fatalf("Lookup = %q, want eng_a — the committed record before the partial", got)
	}

	pending, err := Lookup(root, "sess-tail", "agent-b")
	if err != nil {
		t.Fatalf("Lookup of the half-written agent must not error, got %v", err)
	}
	if pending != "" {
		t.Fatalf("Lookup of a half-written binding = %q, want empty", pending)
	}

	bound, err := boundEngagementIDs(root, "sess-tail")
	if err != nil {
		t.Fatalf("boundEngagementIDs over an incomplete tail must not error, got %v", err)
	}
	if !bound["eng_a"] || len(bound) != 1 {
		t.Fatalf("boundEngagementIDs = %v, want exactly {eng_a}", bound)
	}
	if _, err := duplicateBindings(root, "sess-tail"); err != nil {
		t.Fatalf("duplicateBindings over an incomplete tail must not error, got %v", err)
	}

	appendRaw(t, root, "sess-tail", "d\":\"eng_b\"}\n")
	resolved, err := Lookup(root, "sess-tail", "agent-b")
	if err != nil {
		t.Fatalf("Lookup after the writer committed the line: %v", err)
	}
	if resolved != "eng_b" {
		t.Fatalf("Lookup after commit = %q, want eng_b", resolved)
	}
}

func TestAgentBind_MalformedCompleteRecordStaysFailLoud(t *testing.T) {
	root := filepath.Join(t.TempDir(), "agentbind")
	if err := Bind(root, "sess-bad", "agent-a", "nester", "eng_a"); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	appendRaw(t, root, "sess-bad", "this line is complete and unparseable\n")

	if _, err := Lookup(root, "sess-bad", "agent-zzz"); err == nil {
		t.Fatal("a malformed COMPLETE record must still be reported by Lookup, not skipped")
	} else if !strings.Contains(err.Error(), "parse") {
		t.Fatalf("expected a parse error, got %v", err)
	}
	if _, err := boundEngagementIDs(root, "sess-bad"); err == nil {
		t.Fatal("a malformed COMPLETE record must still be reported by boundEngagementIDs")
	}
	if _, err := duplicateBindings(root, "sess-bad"); err == nil {
		t.Fatal("a malformed COMPLETE record must still be reported by duplicateBindings")
	}
}

func TestAgentBind_ResolveSucceedsDespiteIncompleteTail(t *testing.T) {
	tmp := t.TempDir()
	bindRoot := filepath.Join(tmp, "agentbind")
	pendingRoot := filepath.Join(tmp, "pending")

	if err := Bind(bindRoot, "sess-wedge", "agent-nester-1", "nester", "eng_nester_1"); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	appendRaw(t, bindRoot, "sess-wedge", `{"agent_id":"agent-mid-write"`)

	resolved, _, err := resolveAgentBinding(bindRoot, pendingRoot, "sess-wedge", "agent-nester-1", "nester")
	if err != nil {
		t.Fatalf("resolveAgentBinding wedged on an incomplete tail: %v", err)
	}
	if resolved != "eng_nester_1" {
		t.Fatalf("resolveAgentBinding = %q, want eng_nester_1", resolved)
	}
}
