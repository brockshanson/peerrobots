package harness

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

const workflowFixturePath = "testdata/workflow-hook-pair-2026-08-05.jsonl"

func workflowTestRoots(t *testing.T) MintWorkflowOptions {
	t.Helper()
	tmp := t.TempDir()
	return MintWorkflowOptions{
		RegistryRoot:        filepath.Join(tmp, "registry"),
		BlobRoot:            filepath.Join(tmp, "blobs"),
		EnvelopeRoot:        filepath.Join(tmp, "envelopes"),
		LogDir:              filepath.Join(tmp, "events"),
		WorkflowPendingRoot: filepath.Join(tmp, "workflow-pending"),
		AgentsDir:           filepath.Join(tmp, "agents"),
		HomeAgentsDir:       DisableHomeAgentsDir,
		Stderr:              &bytes.Buffer{},
	}
}

func archivedWorkflowHookPair(t *testing.T) (WorkflowPreToolUsePayload, WorkflowPostToolUsePayload) {
	t.Helper()
	f, err := os.Open(workflowFixturePath)
	if err != nil {
		t.Fatalf("open current wrapped workflow fixture: %v", err)
	}
	defer f.Close()

	var inputs []json.RawMessage
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var record struct {
			Data struct {
				Input json.RawMessage `json:"input"`
			} `json:"data"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			t.Fatalf("decode wrapped workflow fixture record: %v", err)
		}
		inputs = append(inputs, record.Data.Input)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan current wrapped workflow fixture: %v", err)
	}
	if len(inputs) != 2 {
		t.Fatalf("fixture record count = %d, want exactly the archived pre/post pair", len(inputs))
	}

	var pre WorkflowPreToolUsePayload
	if err := json.Unmarshal(inputs[0], &pre); err != nil {
		t.Fatalf("decode archived Workflow PreToolUse payload: %v", err)
	}
	var post WorkflowPostToolUsePayload
	if err := json.Unmarshal(inputs[1], &post); err != nil {
		t.Fatalf("decode archived Workflow PostToolUse payload: %v", err)
	}
	return pre, post
}

func eventRecords(t *testing.T, logDir string) []map[string]interface{} {
	t.Helper()
	f, err := os.Open(filepath.Join(logDir, "events.jsonl"))
	if err != nil {
		t.Fatalf("open events: %v", err)
	}
	defer f.Close()

	var out []map[string]interface{}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), pevent.ReaderMaxLineBytes)
	for scanner.Scan() {
		var event map[string]interface{}
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			t.Fatalf("decode event: %v", err)
		}
		out = append(out, event)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan events: %v", err)
	}
	return out
}

func TestWorkflowEventRecordsReadsWriterMaxLine(t *testing.T) {
	logDir := t.TempDir()
	path := filepath.Join(logDir, pevent.StreamFile)
	for attempt := 0; attempt < 32; attempt++ {
		if attempt > 0 {
			if err := os.Truncate(path, 0); err != nil {
				t.Fatalf("clear prior boundary attempt: %v", err)
			}
		}
		w, err := pevent.NewWriter(logDir, "workflow-reader-cap-session", "workflow-reader-cap-run")
		if err != nil {
			t.Fatalf("NewWriter: %v", err)
		}
		if _, err := w.Append("eng_workflow_reader_cap", pevent.EngagementStarted, "agent", "role", map[string]interface{}{"payload": ""}); err != nil {
			t.Fatalf("calibration Append: %v", err)
		}
		base, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read calibration line: %v", err)
		}
		if err := os.Truncate(path, 0); err != nil {
			t.Fatalf("truncate calibration line: %v", err)
		}
		payloadBytes := pevent.MaxLineBytes - (len(base) - 1)
		if _, err := w.Append("eng_workflow_reader_cap", pevent.EngagementStarted, "agent", "role", map[string]interface{}{"payload": strings.Repeat("x", payloadBytes)}); err != nil {
			t.Fatalf("boundary Append: %v", err)
		}
		line, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read boundary line: %v", err)
		}
		if len(line) != pevent.MaxLineBytes+1 {
			continue // RFC3339Nano's width changed between calibration and write.
		}
		records := eventRecords(t, logDir)
		if len(records) != 1 || records[0]["engagement_id"] != "eng_workflow_reader_cap" {
			t.Fatalf("eventRecords = %#v, want the writer-max event", records)
		}
		return
	}
	t.Fatalf("writer did not produce a line of exactly MaxLineBytes = %d", pevent.MaxLineBytes)
}

func TestWorkflowBoundary_ArchivedPairMintsAndEnrichesMatchedEngagement(t *testing.T) {
	opts := workflowTestRoots(t)
	pre, post := archivedWorkflowHookPair(t)
	opts.Payload = pre

	first, err := MintOnWorkflowPreToolUse(opts)
	if err != nil {
		t.Fatalf("MintOnWorkflowPreToolUse(archived pre) = %v", err)
	}
	if !first.Allowed {
		t.Fatalf("workflow boundary unexpectedly refused: %s", first.DenyReason)
	}
	row, err := registry.Load(opts.RegistryRoot, first.EngagementID)
	if err != nil {
		t.Fatalf("load minted workflow row: %v", err)
	}
	if row.Name == "" || !strings.HasPrefix(row.Name, "harness-workflow-") {
		t.Fatalf("row.Name = %q, want harness-workflow-*", row.Name)
	}
	if row.Verb != "harness" || row.Seat != "harness" || row.Tenure != "bounded" || row.ModelRequested != "unknown" {
		t.Fatalf("workflow row shape = %+v, want harness/harness/bounded/unknown", row)
	}
	briefSHA := sha256.Sum256([]byte(pre.ToolInput.Script))
	if row.Brief.SHA256 != hex.EncodeToString(briefSHA[:]) {
		t.Fatalf("row brief sha = %s, want script sha %x", row.Brief.SHA256, briefSHA)
	}
	for _, slat := range fence.AllSlats {
		if got := row.Fence[slat].Enforcement; got != fence.Honor {
			t.Fatalf("workflow boundary %s enforcement = %q, want honor", slat, got)
		}
	}

	secondPayload := pre
	secondPayload.ToolUseID = "toolu_interleaved_workflow"
	secondOpts := opts
	secondOpts.Payload = secondPayload
	second, err := MintOnWorkflowPreToolUse(secondOpts)
	if err != nil {
		t.Fatalf("MintOnWorkflowPreToolUse(interleaved pre) = %v", err)
	}

	enriched, err := EnrichWorkflowPostToolUse(WorkflowEnrichmentOptions{
		Payload:             post,
		RegistryRoot:        opts.RegistryRoot,
		LogDir:              opts.LogDir,
		WorkflowPendingRoot: opts.WorkflowPendingRoot,
		Stderr:              opts.Stderr,
	})
	if err != nil {
		t.Fatalf("EnrichWorkflowPostToolUse(archived post) = %v", err)
	}
	if !enriched.Matched || enriched.EngagementID != first.EngagementID {
		t.Fatalf("enrichment = %+v, want only first engagement %s", enriched, first.EngagementID)
	}

	events := eventRecords(t, opts.LogDir)
	var enrichment map[string]interface{}
	for _, event := range events {
		if event["event_type"] == "workflow_launch_enriched" {
			if event["engagement_id"] != first.EngagementID {
				t.Fatalf("enrichment landed on %v, want tool_use_id-matched %s (not interleaved %s)", event["engagement_id"], first.EngagementID, second.EngagementID)
			}
			enrichment = event
		}
	}
	if enrichment == nil {
		t.Fatal("expected one workflow_launch_enriched event")
	}
	data, ok := enrichment["data"].(map[string]interface{})
	if !ok {
		t.Fatalf("enrichment data = %#v, want object", enrichment["data"])
	}
	for key, want := range map[string]string{
		"launch_path":    string(LaunchWorkflowBoundary),
		"tool_use_id":    post.ToolUseID,
		"run_id":         post.ToolResponse.RunID,
		"task_id":        post.ToolResponse.TaskID,
		"transcript_dir": post.ToolResponse.TranscriptDir,
		"workflow_name":  post.ToolResponse.WorkflowName,
	} {
		if got := data[key]; got != want {
			t.Fatalf("enrichment data[%q] = %#v, want %q", key, got, want)
		}
	}
}

func TestWorkflowBoundary_PostToolUseWithoutMintIsLoudNoOp(t *testing.T) {
	opts := workflowTestRoots(t)
	_, post := archivedWorkflowHookPair(t)
	post.ToolUseID = "toolu_never_minted"

	result, err := EnrichWorkflowPostToolUse(WorkflowEnrichmentOptions{
		Payload:             post,
		RegistryRoot:        opts.RegistryRoot,
		LogDir:              opts.LogDir,
		WorkflowPendingRoot: opts.WorkflowPendingRoot,
		Stderr:              opts.Stderr,
	})
	if err != nil {
		t.Fatalf("unmatched PostToolUse must be a no-op, got %v", err)
	}
	if result.Matched {
		t.Fatalf("unmatched PostToolUse = %+v, want Matched=false", result)
	}
	if got := opts.Stderr.(*bytes.Buffer).String(); !strings.Contains(got, "no minted boundary") || !strings.Contains(got, "never minting from PostToolUse") {
		t.Fatalf("unmatched PostToolUse must be loud, stderr = %q", got)
	}
	if _, err := os.Stat(filepath.Join(opts.LogDir, "events.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("unmatched PostToolUse must not append an event, stat error = %v", err)
	}
}

func TestWorkflowInspection_LexicalCases(t *testing.T) {
	tests := []struct {
		name     string
		script   string
		complete bool
		want     []string
	}{
		{"single literal", `await agent('x', { agentType: 'lean-worker' })`, true, []string{"lean-worker"}},
		{"parallel literals", `await parallel([() => agent('a', {agentType: 'lean-worker'}), () => agent('b', {agentType: "handoff-worker"})])`, true, []string{"handoff-worker", "lean-worker"}},
		{"template literal is undeterminable", "await agent('x', { agentType: `lean-worker` })", false, nil},
		{"identifier is undeterminable", `await agent('x', { agentType: workerType })`, false, nil},
		{"omitted type is undeterminable", `await agent('x', {})`, false, nil},
		{"zero calls is a complete empty interior", `phase('only orchestration')`, true, nil},
		{"comment false positive is permissive", `// agentType: 'lean-worker'`, false, []string{"lean-worker"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := inspectWorkflowScript(tc.script)
			if got.StaticallyComplete != tc.complete {
				t.Fatalf("StaticallyComplete = %v, want %v (%+v)", got.StaticallyComplete, tc.complete, got)
			}
			if strings.Join(got.AgentTypes, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("AgentTypes = %v, want %v", got.AgentTypes, tc.want)
			}
		})
	}
}

func TestWorkflowBoundary_CeilingJoinsModesAndForcesHonor(t *testing.T) {
	opts := workflowTestRoots(t)
	withAgentDef(t, opts.AgentsDir, "lean-worker", "name: lean-worker\ntools: Read, Grep, Glob")
	withAgentDef(t, opts.AgentsDir, "handoff-worker", "name: handoff-worker\ntools: Read, Write, Edit, Bash")
	opts.Payload.SessionID = "workflow-join"
	opts.Payload.ToolName = "Workflow"
	opts.Payload.ToolUseID = "toolu_workflow_join"
	opts.Payload.ToolInput.Script = `await agent('x', {agentType: 'lean-worker'}); await agent('y', {agentType: 'handoff-worker'})`

	result, err := MintOnWorkflowPreToolUse(opts)
	if err != nil {
		t.Fatalf("MintOnWorkflowPreToolUse = %v", err)
	}
	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Fence[fence.SlatFS].Mode != "live" || row.Fence[fence.SlatServices].Mode != "allow" {
		t.Fatalf("least-restrictive workflow join = fs:%+v services:%+v, want live/allow", row.Fence[fence.SlatFS], row.Fence[fence.SlatServices])
	}
	for _, slat := range fence.AllSlats {
		profile := row.Fence[slat]
		if profile.Enforcement != fence.Honor {
			t.Fatalf("workflow %s enforcement = %q, want honor", slat, profile.Enforcement)
		}
		if profile.Detail == nil || !strings.Contains(*profile.Detail, "refusal before launch is enforced") || !strings.Contains(*profile.Detail, "confinement after launch is not enforced") {
			t.Fatalf("workflow %s detail = %v, want both enforcement halves", slat, profile.Detail)
		}
	}
}

func TestWorkflowBoundary_RejectsAgentPayloadAndAgentMintRejectsWorkflowPayload(t *testing.T) {
	opts := workflowTestRoots(t)
	opts.Payload.ToolName = "Agent"
	opts.Payload.ToolUseID = "toolu_wrong_tool"
	opts.Payload.ToolInput.Script = `await agent('x', {agentType: 'lean-worker'})`
	if _, err := MintOnWorkflowPreToolUse(opts); err == nil {
		t.Fatal("Workflow entry point must reject an Agent payload")
	}

	if _, err := MintOnPreToolUse(MintOptions{Payload: PreToolUsePayload{ToolName: "Workflow"}}); err == nil {
		t.Fatal("Agent entry point must reject a Workflow payload lacking subagent_type")
	}
}

const workflowTerminusFixtureRoot = "testdata"

func workflowNotificationFixture(t *testing.T, name string) WorkflowNotificationPayload {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(workflowTerminusFixtureRoot, name))
	if err != nil {
		t.Fatalf("read terminus fixture %s: %v", name, err)
	}
	var wrapper struct {
		PayloadRaw string `json:"payload_raw"`
	}
	if err := json.Unmarshal(data, &wrapper); err != nil {
		t.Fatalf("decode terminus fixture wrapper %s: %v", name, err)
	}
	var payload WorkflowNotificationPayload
	if err := json.Unmarshal([]byte(wrapper.PayloadRaw), &payload); err != nil {
		t.Fatalf("decode terminus fixture payload %s: %v", name, err)
	}
	return payload
}

func mintWorkflowForNotification(t *testing.T, opts MintWorkflowOptions, notification WorkflowNotificationPayload, runID string) WorkflowMintResult {
	t.Helper()
	toolUseID, err := requiredWorkflowNotificationField(workflowNotificationToolUseID, notification.Prompt, "tool-use-id")
	if err != nil {
		t.Fatal(err)
	}
	taskID, err := requiredWorkflowNotificationField(workflowNotificationTaskID, notification.Prompt, "task-id")
	if err != nil {
		t.Fatal(err)
	}
	sessionDir := filepath.Join(filepath.Dir(opts.RegistryRoot), "workflow-sessions", notification.SessionID)
	pre := WorkflowPreToolUsePayload{SessionID: notification.SessionID, TranscriptPath: filepath.Join(sessionDir, notification.SessionID+".jsonl"), ToolName: "Workflow", ToolUseID: toolUseID}
	pre.ToolInput.Script = "phase('terminus fixture')"
	pre.ToolInput.Description = "terminus fixture"
	opts.Payload = pre
	minted, err := MintOnWorkflowPreToolUse(opts)
	if err != nil {
		t.Fatalf("mint workflow boundary: %v", err)
	}
	if !minted.Allowed {
		t.Fatalf("mint workflow boundary refused: %s", minted.DenyReason)
	}
	post := WorkflowPostToolUsePayload{SessionID: notification.SessionID, TranscriptPath: pre.TranscriptPath, ToolName: "Workflow", ToolUseID: toolUseID}
	post.ToolResponse.Status = "async_launched"
	post.ToolResponse.TaskID = taskID
	post.ToolResponse.WorkflowName = "terminus fixture"
	post.ToolResponse.RunID = runID
	post.ToolResponse.TranscriptDir = filepath.Join(sessionDir, "subagents", "workflows", runID)
	if _, err := EnrichWorkflowPostToolUse(WorkflowEnrichmentOptions{
		Payload:             post,
		RegistryRoot:        opts.RegistryRoot,
		LogDir:              opts.LogDir,
		WorkflowPendingRoot: opts.WorkflowPendingRoot,
		Stderr:              opts.Stderr,
	}); err != nil {
		t.Fatalf("enrich workflow boundary: %v", err)
	}
	return *minted
}

func TestWorkflowNotification_HotPathDoesNotReadFilesystem_B1(t *testing.T) {
	read := false
	result, err := HandleWorkflowNotification(WorkflowNotificationOptions{
		Payload: WorkflowNotificationPayload{Prompt: "please summarize the current diff"},
		Stderr:  &bytes.Buffer{},
		ReadFile: func(string) ([]byte, error) {
			read = true
			return nil, os.ErrNotExist
		},
	})
	if err != nil {
		t.Fatalf("hot path = %v", err)
	}
	if read {
		t.Fatal("non-notification hot path read a workflow pending file")
	}
	if result.Matched {
		t.Fatalf("hot path result = %+v, want unmatched no-op", result)
	}
}

func TestWorkflowNotification_CompletedFixtureTerminatesExactlyOnce_B2(t *testing.T) {
	opts := workflowTestRoots(t)
	notification := workflowNotificationFixture(t, "notification-completed-wfterminus-run1.jsonl")
	minted := mintWorkflowForNotification(t, opts, notification, "wf_completed_fixture")
	stderr := opts.Stderr.(*bytes.Buffer)
	stderr.Reset()

	first, err := HandleWorkflowNotification(WorkflowNotificationOptions{
		Payload:             notification,
		RegistryRoot:        opts.RegistryRoot,
		BlobRoot:            opts.BlobRoot,
		EnvelopeRoot:        opts.EnvelopeRoot,
		LogDir:              opts.LogDir,
		WorkflowPendingRoot: opts.WorkflowPendingRoot,
		Stderr:              stderr,
	})
	if err != nil {
		t.Fatalf("completed notification = %v", err)
	}
	if !first.Matched || !first.Captured || first.EngagementID != minted.EngagementID {
		t.Fatalf("completed notification result = %+v, want captured %s", first, minted.EngagementID)
	}
	row, err := registry.Load(opts.RegistryRoot, minted.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != registry.StateIdle {
		t.Fatalf("completed row state = %s, want idle", row.State)
	}

	events := eventRecords(t, opts.LogDir)
	var terminus map[string]interface{}
	for _, event := range events {
		if event["event_type"] == "workflow_terminated" && event["engagement_id"] == minted.EngagementID {
			terminus = event
		}
	}
	if terminus == nil {
		t.Fatal("expected workflow_terminated provenance event")
	}
	data := terminus["data"].(map[string]interface{})
	if data["mechanism"] != "hook" || data["status"] != "captured" {
		t.Fatalf("terminus provenance = %#v, want hook/captured", data)
	}
	spend := data["spend"].(map[string]interface{})
	for key, want := range map[string]float64{"subagent_tokens": 48982, "duration_ms": 4185, "agent_count": 2, "agents_done": 2, "agents_error": 0} {
		if got := spend[key]; got != want {
			t.Fatalf("notification spend[%s] = %#v, want %v", key, got, want)
		}
	}

	second, err := HandleWorkflowNotification(WorkflowNotificationOptions{
		Payload:             notification,
		RegistryRoot:        opts.RegistryRoot,
		BlobRoot:            opts.BlobRoot,
		EnvelopeRoot:        opts.EnvelopeRoot,
		LogDir:              opts.LogDir,
		WorkflowPendingRoot: opts.WorkflowPendingRoot,
		Stderr:              stderr,
	})
	if err != nil {
		t.Fatalf("replayed completed notification = %v", err)
	}
	if !second.AlreadyTerminal || second.Captured {
		t.Fatalf("replayed completed notification = %+v, want already-terminal no-op", second)
	}
	if !strings.Contains(stderr.String(), "already terminal") {
		t.Fatalf("replayed notification must be loud, stderr = %q", stderr.String())
	}
	events = eventRecords(t, opts.LogDir)
	terminated := 0
	for _, event := range events {
		if event["event_type"] == "engagement_captured" && event["engagement_id"] == minted.EngagementID {
			terminated++
		}
	}
	if terminated != 1 {
		t.Fatalf("captured event count = %d, want exactly one", terminated)
	}
}

func TestWorkflowNotification_FailedFixtureStoresNotificationReason_B3(t *testing.T) {
	opts := workflowTestRoots(t)
	notification := workflowNotificationFixture(t, "notification-failed-wffail-A.jsonl")
	minted := mintWorkflowForNotification(t, opts, notification, "wf_failed_fixture")
	result, err := HandleWorkflowNotification(WorkflowNotificationOptions{
		Payload:             notification,
		RegistryRoot:        opts.RegistryRoot,
		BlobRoot:            opts.BlobRoot,
		EnvelopeRoot:        opts.EnvelopeRoot,
		LogDir:              opts.LogDir,
		WorkflowPendingRoot: opts.WorkflowPendingRoot,
		Stderr:              opts.Stderr,
	})
	if err != nil {
		t.Fatalf("failed notification = %v", err)
	}
	if !result.Matched || result.Captured {
		t.Fatalf("failed notification result = %+v, want matched failed terminal", result)
	}
	row, err := registry.Load(opts.RegistryRoot, minted.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != registry.StateError {
		t.Fatalf("failed row state = %s, want error", row.State)
	}
	envData, err := os.ReadFile(filepath.Join(opts.EnvelopeRoot, minted.EngagementID, "1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var env envelope.Envelope
	if err := json.Unmarshal(envData, &env); err != nil {
		t.Fatal(err)
	}
	if env.Error == nil || env.Error.Code != "workflow_notification_failed" || env.Error.Message != notification.Prompt {
		t.Fatalf("failed envelope error = %+v, want fixture notification text", env.Error)
	}
}

func TestWorkflowNotification_AgentFixtureIsLoudNoOp_B4(t *testing.T) {
	opts := workflowTestRoots(t)
	notification := workflowNotificationFixture(t, "notification-agenttask-agentbg-run1.jsonl")
	result, err := HandleWorkflowNotification(WorkflowNotificationOptions{
		Payload:             notification,
		RegistryRoot:        opts.RegistryRoot,
		WorkflowPendingRoot: opts.WorkflowPendingRoot,
		Stderr:              opts.Stderr,
	})
	if err != nil {
		t.Fatalf("Agent task notification no-op = %v", err)
	}
	if result.Matched {
		t.Fatalf("Agent task notification result = %+v, want unmatched", result)
	}
	if !strings.Contains(opts.Stderr.(*bytes.Buffer).String(), "Agent and Bash") {
		t.Fatalf("Agent task notification must be loud, stderr = %q", opts.Stderr.(*bytes.Buffer).String())
	}
	if _, err := os.Stat(opts.RegistryRoot); !os.IsNotExist(err) {
		t.Fatalf("Agent notification must not create a boundary registry row, stat = %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(opts.RegistryRoot), "agent-pending")); !os.IsNotExist(err) {
		t.Fatalf("Agent notification must not touch Agent pending queue, stat = %v", err)
	}
}

func TestWorkflowNotification_InterleavedBoundariesUseExactJoins_B7(t *testing.T) {
	opts := workflowTestRoots(t)
	firstNotification := workflowNotificationFixture(t, "notification-completed-wfterminus-run1.jsonl")
	secondNotification := firstNotification
	secondNotification.Prompt = strings.ReplaceAll(secondNotification.Prompt, "toolu_01YHzNMdHEFYTpjUmCEKLiaj", "toolu_second_boundary")
	secondNotification.Prompt = strings.ReplaceAll(secondNotification.Prompt, "w0anddnil", "wsecondtask")
	first := mintWorkflowForNotification(t, opts, firstNotification, "wf_first-boundary")
	second := mintWorkflowForNotification(t, opts, secondNotification, "wf_second-boundary")

	for _, sighting := range []SubagentStopPayload{
		{SessionID: firstNotification.SessionID, AgentID: "agent-second", AgentType: "worker", AgentTranscriptPath: "/tmp/subagents/workflows/wf_second-boundary/agent-second.jsonl"},
		{SessionID: firstNotification.SessionID, AgentID: "agent-first", AgentType: "worker", AgentTranscriptPath: "/tmp/subagents/workflows/wf_first-boundary/agent-first.jsonl"},
	} {
		result, err := RecordWorkflowInteriorSighting(opts.WorkflowPendingRoot, sighting)
		if err != nil || !result.Matched {
			t.Fatalf("interior sighting %#v = %+v, %v", sighting, result, err)
		}
	}
	for _, tc := range []struct {
		name         string
		notification WorkflowNotificationPayload
		want         string
	}{
		{"second arrives first", secondNotification, second.EngagementID},
		{"first arrives second", firstNotification, first.EngagementID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := HandleWorkflowNotification(WorkflowNotificationOptions{
				Payload:             tc.notification,
				RegistryRoot:        opts.RegistryRoot,
				BlobRoot:            opts.BlobRoot,
				EnvelopeRoot:        opts.EnvelopeRoot,
				LogDir:              opts.LogDir,
				WorkflowPendingRoot: opts.WorkflowPendingRoot,
				Stderr:              opts.Stderr,
			})
			if err != nil || !result.Captured || result.EngagementID != tc.want {
				t.Fatalf("interleaved notification result = %+v, %v; want captured %s", result, err, tc.want)
			}
		})
	}
	events := eventRecords(t, opts.LogDir)
	seen := map[string]string{}
	for _, event := range events {
		if event["event_type"] != "workflow_terminated" {
			continue
		}
		data := event["data"].(map[string]interface{})
		sightings := data["interior_sightings"].([]interface{})
		if len(sightings) != 1 {
			t.Fatalf("boundary %s interior sightings = %#v, want exactly one", event["engagement_id"], sightings)
		}
		seen[event["engagement_id"].(string)] = sightings[0].(map[string]interface{})["agent_id"].(string)
	}
	if seen[first.EngagementID] != "agent-first" || seen[second.EngagementID] != "agent-second" {
		t.Fatalf("interior joins = %#v, want first/agent-first and second/agent-second", seen)
	}
}

func TestWorkflowFixture_RedactionIsNarrowAndPinned(t *testing.T) {
	dashMarker := "-" + "Users" + "-" + "fixture-account"
	slashMarker := "/" + "Users" + "/" + "fixture-account"

	raw, err := os.ReadFile(workflowFixturePath)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	if strings.Contains(string(raw), dashMarker) {
		t.Fatal("fixture still contains the dash-mangled capturing-host home path — redaction reverted")
	}
	if strings.Contains(string(raw), slashMarker) {
		t.Fatal("fixture still contains the real capturing-host home path — redaction reverted")
	}

	pre, post := archivedWorkflowHookPair(t)
	const wantTranscriptPath = "/home/user/.claude/projects/fixture-workspace/0d8399ce-fee1-44d0-9725-726361767193.jsonl"
	const wantTranscriptDir = "/home/user/.claude/projects/fixture-workspace/0d8399ce-fee1-44d0-9725-726361767193/subagents/workflows/wf_00c90398-0c6"
	const wantScriptPath = "/home/user/.claude/projects/fixture-workspace/0d8399ce-fee1-44d0-9725-726361767193/workflows/scripts/hook-coverage-probe-wf_00c90398-0c6.js"

	if pre.TranscriptPath != wantTranscriptPath {
		t.Fatalf("pre.TranscriptPath redacted value drifted: got %q, want %q", pre.TranscriptPath, wantTranscriptPath)
	}
	if post.TranscriptPath != wantTranscriptPath {
		t.Fatalf("post.TranscriptPath redacted value drifted: got %q, want %q", post.TranscriptPath, wantTranscriptPath)
	}
	if post.ToolResponse.TranscriptDir != wantTranscriptDir {
		t.Fatalf("post.ToolResponse.TranscriptDir redacted value drifted: got %q, want %q", post.ToolResponse.TranscriptDir, wantTranscriptDir)
	}
	if post.ToolResponse.ScriptPath != wantScriptPath {
		t.Fatalf("post.ToolResponse.ScriptPath redacted value drifted: got %q, want %q", post.ToolResponse.ScriptPath, wantScriptPath)
	}
}

func TestWorkflowNotificationFixtures_RedactionIsNarrowAndPinned(t *testing.T) {
	dashMarker := "-" + "Users" + "-" + "fixture-account"
	slashMarker := "/" + "Users" + "/" + "fixture-account"

	shas := map[string]string{
		"notification-completed-wfterminus-run1.jsonl": "b930265ca979925240c89a05c2f4713e0b8420dca92e29a10466c044ab7b331c",
		"notification-failed-wffail-A.jsonl":           "df313553772e86dd2edf461bb99497fa2b4f73277dcdd80d68fc47a6d424e8ee",
		"notification-agenttask-agentbg-run1.jsonl":    "fb73b865536fc76c30513f16f3bfbe7b12ad5895c8d01c89a0b651e159f65b44",
	}
	for name, wantSHA := range shas {
		raw, err := os.ReadFile(filepath.Join(workflowTerminusFixtureRoot, name))
		if err != nil {
			t.Fatalf("read notification fixture %s: %v", name, err)
		}
		if strings.Contains(string(raw), dashMarker) {
			t.Fatalf("%s still contains the dash-mangled capturing-host home path — redaction reverted", name)
		}
		if strings.Contains(string(raw), slashMarker) {
			t.Fatalf("%s still contains the real capturing-host home path — redaction reverted", name)
		}
		sum := sha256.Sum256(raw)
		if got := hex.EncodeToString(sum[:]); got != wantSHA {
			t.Fatalf("%s sha256 drifted: got %s, want %s", name, got, wantSHA)
		}
	}
}
