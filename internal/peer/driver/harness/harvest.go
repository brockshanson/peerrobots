package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

// SubagentStopPayload is the subset of Claude Code's SubagentStop hook
// JSON this package reads (measured against real isolated-scratch-project
// runs). No tool_name field exists on this hook at all — matching is on
// agent_type/agent_id, not a tool-name string, so the "Agent" vs "Task"
// naming gotcha PreToolUse has (mint.go) does NOT recur here.
type SubagentStopPayload struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Cwd            string `json:"cwd"`
	PromptID       string `json:"prompt_id"`
	PermissionMode string `json:"permission_mode"`
	AgentID        string `json:"agent_id"`
	AgentType      string `json:"agent_type"`
	Effort         struct {
		Level string `json:"level"`
	} `json:"effort"`
	HookEventName        string        `json:"hook_event_name"`
	StopHookActive       bool          `json:"stop_hook_active"`
	AgentTranscriptPath  string        `json:"agent_transcript_path"`
	LastAssistantMessage string        `json:"last_assistant_message"`
	BackgroundTasks      []interface{} `json:"background_tasks"`
	SessionCrons         []interface{} `json:"session_crons"`
}

// LaunchPathFromTranscript applies the SOFT discriminator this package
// found: a Workflow-internal agent's agent_transcript_path nests under
// "subagents/workflows/wf_*/"; a direct Agent-tool launch's does not. This
// is a path-string match, not a dedicated field, and it could shift
// silently across harness versions — this function is the one place that
// soft signal is consulted, so a future harness-version break has one
// call site to fix, not a scattered one.
func LaunchPathFromTranscript(agentTranscriptPath string) LaunchPath {
	if strings.Contains(agentTranscriptPath, "/subagents/workflows/wf_") {
		return LaunchWorkflowInternal
	}
	return LaunchAgentTool
}

// HarvestOptions configures one SubagentStop harvest.
type HarvestOptions struct {
	Payload SubagentStopPayload

	RegistryRoot        string
	PendingRoot         string
	WorkflowPendingRoot string
	EnvelopeRoot        string
	BlobRoot            string
	LogDir              string
	HarvestRoot         string
	AgentsDir           string
	RunID               string
	HarvestClaimRoot    string
}

// DefaultHarvestClaimRoot is where the harvest-side "this engagement_id has
// already been harvested this session" markers live.
const DefaultHarvestClaimRoot = ".peerrobots/harness-harvested"

func claimHarvest(root, sessionID, engagementID string) (bool, error) {
	if root == "" {
		root = stateroot.Path("harness-harvested")
	}
	dir := filepath.Join(root, sessionID)
	if err := stateroot.MkdirAll(dir, 0o755); err != nil {
		return false, fmt.Errorf("harness: harvest: mkdir %s: %w", dir, err)
	}
	path := filepath.Join(dir, engagementID+".harvested")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, fmt.Errorf("harness: harvest: claim %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return false, fmt.Errorf("harness: harvest: claim %s: %w", path, err)
	}
	return true, nil
}

// HarvestResult reports what this SubagentStop event resolved to.
type HarvestResult struct {
	// Matched is false when no pending mint correlated to this
	// SubagentStop event — a SubagentStop with nothing to attribute it to.
	// This is reported LOUDLY by the caller (never silently dropped): it
	// is either a Workflow-internal agent this driver never minted a row
	// for at launch (Workflow interiors get capture coverage, but no
	// pre-launch mint in this implementation unless the caller also wires
	// a Workflow-boundary mint), or unattributed harness spend.
	Matched          bool
	EngagementID     string
	Envelope         *envelope.Envelope
	Captured         bool
	InteriorRecorded bool
}

// HarvestOnSubagentStop implements the tier-2 Capture obligation as an
// EXPLICIT HARVEST WITH A SUCCESS PREDICATE — never satisfied by
// observing idle, and never satisfied by treating last_assistant_message
// as the artifact.
func HarvestOnSubagentStop(opts HarvestOptions) (*HarvestResult, error) {
	if opts.RegistryRoot == "" {
		opts.RegistryRoot = stateroot.Path("registry")
	}
	if opts.PendingRoot == "" {
		opts.PendingRoot = stateroot.Path("harness-pending")
	}
	if opts.EnvelopeRoot == "" {
		opts.EnvelopeRoot = stateroot.Path("envelopes")
	}
	if opts.LogDir == "" {
		opts.LogDir = pevent.DefaultLogDir
	}
	if opts.HarvestRoot == "" {
		opts.HarvestRoot = stateroot.Path("harness-harvest")
	}
	if opts.HarvestClaimRoot == "" {
		opts.HarvestClaimRoot = stateroot.Path("harness-harvested")
	}
	if LaunchPathFromTranscript(opts.Payload.AgentTranscriptPath) == LaunchWorkflowInternal {
		// A Workflow interior never has an Agent-path pending entry to pop.
		interior, err := RecordWorkflowInteriorSighting(opts.WorkflowPendingRoot, opts.Payload)
		if err != nil {
			return nil, fmt.Errorf("harness: record workflow interior sighting: %w", err)
		}
		return &HarvestResult{Matched: interior.Matched, EngagementID: interior.EngagementID, InteriorRecorded: interior.Matched}, nil
	}

	entry, err := popOldestPending(opts.PendingRoot, opts.Payload.SessionID, opts.Payload.AgentType)
	if err != nil {
		return nil, fmt.Errorf("harness: read pending queue: %w", err)
	}
	if entry == nil {
		return &HarvestResult{Matched: false}, nil
	}

	claimed, err := claimHarvest(opts.HarvestClaimRoot, opts.Payload.SessionID, entry.EngagementID)
	if err != nil {
		return nil, fmt.Errorf("harness: claim harvest %s: %w", entry.EngagementID, err)
	}
	if !claimed {
		return nil, fmt.Errorf("harness: duplicate harvest attempt for engagement_id=%s in session=%s agent_type=%s — this engagement was already harvested once this session; refusing to capture, save, or emit events a second time", entry.EngagementID, opts.Payload.SessionID, opts.Payload.AgentType)
	}

	row, err := registry.Load(opts.RegistryRoot, entry.EngagementID)
	if err != nil {
		return nil, fmt.Errorf("harness: load registry row %s: %w", entry.EngagementID, err)
	}

	launchPath := LaunchPathFromTranscript(opts.Payload.AgentTranscriptPath)
	d := New(Config{AgentType: opts.Payload.AgentType, Path: launchPath, AgentsDir: opts.AgentsDir, BlobRoot: opts.BlobRoot, HarvestRoot: opts.HarvestRoot})

	payloadJSON, err := json.Marshal(opts.Payload)
	if err != nil {
		return nil, fmt.Errorf("harness: remarshal SubagentStop payload: %w", err)
	}

	driverEngagement := &driver.Engagement{EngagementID: entry.EngagementID, Seat: SeatID, Turn: 1}
	env, capErr := d.Capture(context.Background(), bytes.NewReader(payloadJSON), driverEngagement)
	if capErr != nil {
		return nil, fmt.Errorf("harness: capture: %w", capErr)
	}

	if env.Fence == nil {
		env.Fence = row.Fence
	}
	if env.FenceBasis == "" {
		env.FenceBasis = row.FenceBasis
	}
	if !fence.IsComplete(env.Fence) {
		env.Fence = fence.DegenerateProfile()
		env.FenceBasis = fence.BasisRefusedCeiling
	}

	events, err := pevent.NewWriter(opts.LogDir, opts.Payload.SessionID, opts.RunID)
	if err != nil {
		return nil, fmt.Errorf("harness: open event writer: %w", err)
	}

	path, sha, err := envelope.Store(opts.EnvelopeRoot, env)
	if err != nil {
		return nil, fmt.Errorf("harness: store envelope: %w", err)
	}

	result := &HarvestResult{Matched: true, EngagementID: entry.EngagementID, Envelope: env}

	finalState := registry.StateError
	if env.Status == envelope.StatusSuccess {
		finalState = registry.StateIdle
		result.Captured = true
	}
	capturedAt := time.Now().UTC().Format(time.RFC3339)
	if _, err := registry.Update(opts.RegistryRoot, entry.EngagementID, func(r *registry.Row) error {
		r.State = finalState
		r.Turns = env.Turn
		r.LastTurnAt = &capturedAt
		return nil
	}); err != nil {
		return nil, fmt.Errorf("harness: save %s state: %w", finalState, err)
	}

	if env.Status == envelope.StatusSuccess {
		if _, err := events.Append(entry.EngagementID, pevent.EngagementCaptured, "peer-harness", opts.Payload.AgentType, map[string]interface{}{
			"turn":         env.Turn,
			"status":       string(env.Status),
			"envelope_ref": pevent.EnvelopeRef{Path: path, SHA256: sha},
			"launch_path":  string(launchPath),
		}); err != nil {
			return nil, fmt.Errorf("harness: emit engagement_captured: %w", err)
		}
		return result, nil
	}

	errCode, errMsg := "unknown", "no error detail captured"
	if env.Error != nil {
		errCode, errMsg = env.Error.Code, env.Error.Message
	}
	if _, err := events.Append(entry.EngagementID, pevent.EngagementFailed, "peer-harness", opts.Payload.AgentType, map[string]interface{}{
		"turn":         env.Turn,
		"status":       string(env.Status),
		"error":        map[string]interface{}{"code": errCode, "message": errMsg},
		"envelope_ref": pevent.EnvelopeRef{Path: path, SHA256: sha},
		"launch_path":  string(launchPath),
	}); err != nil {
		return nil, fmt.Errorf("harness: emit engagement_failed: %w", err)
	}
	return result, nil
}
