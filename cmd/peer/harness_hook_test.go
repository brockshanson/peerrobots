package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// It asserts the EXIT CODE, not the error string, because the exit code is the only thing Claude
// Code reads: exit 2 blocks a PreToolUse; every other non-zero exit is a non-blocking hook error
// whose stderr is shown while the tool call PROCEEDS. If either failure path returned
// exitTransactionError (5) instead, a malformed payload or an unwritable registry would let an
// Agent launch through unminted and unfenced.
func TestRunHarnessPreToolUse_FailsClosed(t *testing.T) {
	validPayload := func(cwd string) string {
		b, err := json.Marshal(map[string]interface{}{
			"session_id":      "sess-failclosed",
			"cwd":             cwd,
			"permission_mode": "bypassPermissions",
			"tool_name":       "Agent",
			"tool_use_id":     "toolu_failclosed",
			"tool_input": map[string]interface{}{
				"subagent_type": "lean-worker",
				"description":   "probe",
				"prompt":        "do the thing",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	tests := []struct {
		name       string
		stdin      func(t *testing.T, dir string) string
		env        func(t *testing.T, dir string)
		wantExit   int
		wantStderr bool
	}{
		{
			name: "unparseable stdin blocks",
			stdin: func(t *testing.T, dir string) string {
				return "{this is not json"
			},
			wantExit:   exitHookBlock,
			wantStderr: true,
		},
		{
			name: "payload with no subagent_type blocks",
			stdin: func(t *testing.T, dir string) string {
				return `{"session_id":"s","tool_name":"Agent","tool_input":{}}`
			},
			wantExit:   exitHookBlock,
			wantStderr: true,
		},
		{
			name:  "registry root that cannot be created blocks",
			stdin: func(t *testing.T, dir string) string { return validPayload(dir) },
			env: func(t *testing.T, dir string) {
				blocker := filepath.Join(dir, "blocker")
				if err := os.WriteFile(blocker, []byte("not a directory"), 0o644); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PEER_REGISTRY_ROOT", filepath.Join(blocker, "registry"))
			},
			wantExit:   exitHookBlock,
			wantStderr: true,
		},
		{
			name:  "malformed PEER_HARNESS_POLICY blocks",
			stdin: func(t *testing.T, dir string) string { return validPayload(dir) },
			env: func(t *testing.T, dir string) {
				t.Setenv("PEER_HARNESS_POLICY", "{not valid json")
			},
			wantExit:   exitHookBlock,
			wantStderr: true,
		},
		{
			name:       "valid payload allows",
			stdin:      func(t *testing.T, dir string) string { return validPayload(dir) },
			wantExit:   exitOK,
			wantStderr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			writeTestAgentDef(t, filepath.Join(dir, ".claude", "agents"), "lean-worker", "name: lean-worker\ntools: Read, Grep, Glob")
			t.Setenv("PEER_REGISTRY_ROOT", filepath.Join(dir, "registry"))
			t.Setenv("PEER_BLOB_ROOT", filepath.Join(dir, "blobs"))
			t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(dir, "envelopes"))
			t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(dir, "events"))
			t.Setenv("PEER_HARNESS_POLICY", "")
			if tc.env != nil {
				tc.env(t, dir)
			}

			stdout, stderr := withFakeStdio(t, dir, tc.stdin(t, dir))
			got := runHarnessPreToolUse(stdout, stderr)
			if got != tc.wantExit {
				t.Fatalf("exit = %d, want %d (stderr: %s)", got, tc.wantExit, readFile(t, stderr.Name()))
			}
			gotStderr := readFile(t, stderr.Name())
			if tc.wantStderr && strings.TrimSpace(gotStderr) == "" {
				t.Fatalf("expected a non-empty stderr explaining the outcome, got none")
			}
			if tc.wantExit == exitHookBlock && !strings.Contains(gotStderr, "tool call blocked") {
				t.Fatalf("a blocking exit must say so on stderr (the model reads it); got: %q", gotStderr)
			}
			if tc.wantExit == exitOK {
				out := readFile(t, stdout.Name())
				if !strings.Contains(out, "hookSpecificOutput") {
					t.Fatalf("allow path must print hookSpecificOutput on stdout, got: %q", out)
				}
			} else if out := readFile(t, stdout.Name()); strings.TrimSpace(out) != "" {
				t.Fatalf("a blocked launch must not print an allow decision on stdout, got: %q", out)
			}
		})
	}
}

func TestRunHarnessPreToolUse_AllowOutputShape(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeTestAgentDef(t, filepath.Join(dir, ".claude", "agents"), "lean-worker", "name: lean-worker\ntools: Read, Grep, Glob")
	t.Setenv("PEER_REGISTRY_ROOT", filepath.Join(dir, "registry"))
	t.Setenv("PEER_BLOB_ROOT", filepath.Join(dir, "blobs"))
	t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(dir, "envelopes"))
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(dir, "events"))
	t.Setenv("PEER_WORKFLOW_PENDING_ROOT", filepath.Join(dir, "workflow-pending"))
	t.Setenv("PEER_HARNESS_POLICY", "")

	stdin := `{"session_id":"s","cwd":` + jsonString(dir) + `,"tool_name":"Agent","tool_use_id":"t1",
	  "tool_input":{"subagent_type":"lean-worker","description":"probe","prompt":"original","run_in_background":true,"model":"sonnet","name":"Scout"}}`

	stdout, stderr := withFakeStdio(t, dir, stdin)
	if got := runHarnessPreToolUse(stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", got, readFile(t, stderr.Name()))
	}

	var out struct {
		HookSpecificOutput map[string]interface{} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(readFile(t, stdout.Name())), &out); err != nil {
		t.Fatalf("hook output is not JSON: %v", err)
	}
	if _, seized := out.HookSpecificOutput["permissionDecision"]; seized {
		t.Fatal("the hook must NOT emit permissionDecision (probe P3): doing so replaces the permission system, auto-approving every Agent launch")
	}
	updated, ok := out.HookSpecificOutput["updatedInput"].(map[string]interface{})
	if !ok {
		t.Fatalf("updatedInput missing or not an object: %#v", out.HookSpecificOutput["updatedInput"])
	}
	for key, want := range map[string]interface{}{
		"subagent_type":     "lean-worker",
		"description":       "probe",
		"run_in_background": true,
		"model":             "sonnet",
		"name":              "Scout",
	} {
		if got := updated[key]; got != want {
			t.Fatalf("updatedInput[%q] = %#v, want %#v — updatedInput REPLACES the input, so every field must round-trip", key, got, want)
		}
	}
	prompt, _ := updated["prompt"].(string)
	if !strings.HasPrefix(prompt, "original") {
		t.Fatalf("prompt = %q, want the original text preserved", prompt)
	}
	if !strings.Contains(prompt, ".result") {
		t.Fatalf("prompt = %q, want the harvest-path instruction appended", prompt)
	}
}

func TestRunHarnessWorkflowHooks(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PEER_REGISTRY_ROOT", filepath.Join(dir, "registry"))
	t.Setenv("PEER_BLOB_ROOT", filepath.Join(dir, "blobs"))
	t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(dir, "envelopes"))
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(dir, "events"))
	t.Setenv("PEER_WORKFLOW_PENDING_ROOT", filepath.Join(dir, "workflow-pending"))
	t.Setenv("PEER_HARNESS_POLICY", "")

	pre := `{"session_id":"workflow-session","cwd":` + jsonString(dir) + `,"tool_name":"Workflow","tool_use_id":"toolu_workflow_pre","tool_input":{"script":"phase('no interior agents')","description":"workflow hook test"}}`
	stdout, stderr := withFakeStdio(t, dir, pre)
	if got := runHarness([]string{"workflow-pretooluse"}, stdout, stderr); got != exitOK {
		t.Fatalf("workflow pre exit = %d, want 0 (stderr: %s)", got, readFile(t, stderr.Name()))
	}
	if out := readFile(t, stdout.Name()); strings.TrimSpace(out) != "" {
		t.Fatalf("workflow pre must not rewrite the script through updatedInput, stdout = %q", out)
	}
	if got := readFile(t, stderr.Name()); !strings.Contains(got, "peer does not sandbox agents inside a workflow run") {
		t.Fatalf("workflow pre success must say the run is not limited, stderr = %q", got)
	}

	post := `{"session_id":"workflow-session","tool_name":"Workflow","tool_use_id":"toolu_never_minted","tool_response":{}}`
	stdout, stderr = withFakeStdio(t, dir, post)
	if got := runHarness([]string{"workflow-posttooluse"}, stdout, stderr); got != exitOK {
		t.Fatalf("unmatched workflow post exit = %d, want 0 (stderr: %s)", got, readFile(t, stderr.Name()))
	}
	if got := readFile(t, stderr.Name()); !strings.Contains(got, "no minted boundary") || !strings.Contains(got, "never minting from PostToolUse") {
		t.Fatalf("unmatched workflow post must be loud, stderr = %q", got)
	}
}

func TestRunHarnessWorkflowNotification_FailsOpen_B6(t *testing.T) {
	notification := `{"session_id":"notify-session","prompt":"<task-notification><task-id>task-notify</task-id><tool-use-id>toolu-notify</tool-use-id><status>completed</status><usage><subagent_tokens>1</subagent_tokens><duration_ms>2</duration_ms><agent_count>1</agent_count><agents_done>1</agents_done><agents_error>0</agents_error></usage></task-notification>"}`
	for _, tc := range []struct {
		name  string
		stdin string
		setup func(t *testing.T, dir string)
	}{
		{
			name:  "malformed stdin",
			stdin: `{not json`,
		},
		{
			name:  "missing pending boundary",
			stdin: notification,
		},
		{
			name:  "corrupt pending root",
			stdin: notification,
			setup: func(t *testing.T, dir string) {
				root := filepath.Join(dir, "pending-is-a-file")
				if err := os.WriteFile(root, []byte("not a directory"), 0o644); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PEER_WORKFLOW_PENDING_ROOT", root)
			},
		},
		{
			name:  "registry failure after a matching mint",
			stdin: notification,
			setup: func(t *testing.T, dir string) {
				pre := `{"session_id":"notify-session","transcript_path":` + jsonString(filepath.Join(dir, "notify-session.jsonl")) + `,"cwd":` + jsonString(dir) + `,"tool_name":"Workflow","tool_use_id":"toolu-notify","tool_input":{"script":"phase('x')","description":"x"}}`
				stdout, stderr := withFakeStdio(t, dir, pre)
				if got := runHarness([]string{"workflow-pretooluse"}, stdout, stderr); got != exitOK {
					t.Fatalf("setup mint exit = %d, stderr=%s", got, readFile(t, stderr.Name()))
				}
				post := `{"session_id":"notify-session","transcript_path":` + jsonString(filepath.Join(dir, "notify-session.jsonl")) + `,"tool_name":"Workflow","tool_use_id":"toolu-notify","tool_response":{"status":"async_launched","taskId":"task-notify","workflowName":"x","runId":"wf-notify","transcriptDir":` + jsonString(filepath.Join(dir, "subagents", "workflows", "wf-notify")) + `}}`
				stdout, stderr = withFakeStdio(t, dir, post)
				if got := runHarness([]string{"workflow-posttooluse"}, stdout, stderr); got != exitOK {
					t.Fatalf("setup enrich exit = %d, stderr=%s", got, readFile(t, stderr.Name()))
				}
				blocker := filepath.Join(dir, "registry-blocker")
				if err := os.WriteFile(blocker, []byte("not a directory"), 0o644); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PEER_REGISTRY_ROOT", filepath.Join(blocker, "registry"))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			t.Setenv("PEER_REGISTRY_ROOT", filepath.Join(dir, "registry"))
			t.Setenv("PEER_BLOB_ROOT", filepath.Join(dir, "blobs"))
			t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(dir, "envelopes"))
			t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(dir, "events"))
			t.Setenv("PEER_WORKFLOW_PENDING_ROOT", filepath.Join(dir, "workflow-pending"))
			if tc.setup != nil {
				tc.setup(t, dir)
			}
			stdout, stderr := withFakeStdio(t, dir, tc.stdin)
			if got := runHarness([]string{"workflow-notification"}, stdout, stderr); got != exitOK {
				t.Fatalf("workflow-notification exit = %d, want 0; stderr=%s", got, readFile(t, stderr.Name()))
			}
			if got := readFile(t, stderr.Name()); strings.TrimSpace(got) == "" {
				t.Fatal("fail-open path must emit a diagnostic")
			}
		})
	}
}

func TestExitHookBlockIsTwo(t *testing.T) {
	if exitHookBlock != 2 {
		t.Fatalf("exitHookBlock = %d, want 2 — Claude Code blocks a PreToolUse on exit 2 only", exitHookBlock)
	}
	if exitTransactionError == exitHookBlock {
		t.Fatalf("exitTransactionError must stay distinct from exitHookBlock (two exit-code namespaces)")
	}
}

func withFakeStdio(t *testing.T, dir, stdin string) (stdout, stderr *os.File) {
	t.Helper()
	inPath := filepath.Join(dir, "stdin")
	if err := os.WriteFile(inPath, []byte(stdin), 0o644); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(inPath)
	if err != nil {
		t.Fatal(err)
	}
	realStdin := os.Stdin
	os.Stdin = in
	t.Cleanup(func() { os.Stdin = realStdin; in.Close() })

	stdout, err = os.Create(filepath.Join(dir, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	stderr, err = os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdout.Close(); stderr.Close() })
	return stdout, stderr
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeTestAgentDef(t *testing.T, dir, agentType, frontmatter string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\n" + frontmatter + "\n---\n\n<role>test</role>\n"
	if err := os.WriteFile(filepath.Join(dir, agentType+".md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func jsonString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}
