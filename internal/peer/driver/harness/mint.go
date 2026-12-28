package harness

import (
	"encoding/json"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

// PreToolUsePayload is the subset of Claude Code's PreToolUse hook JSON
// this package reads (measured).
//
// THE NAMING GOTCHA must be repeated wherever this is implemented,
// because it fails open: this hook's own payload names the tool "Agent",
// while Claude Code's permission_denials record calls the SAME tool
// "Task". A settings.json matcher keyed on "Task" never fires, and
// MintOnPreToolUse is never called at all — the launch proceeds unfenced
// with no error. This struct does not defend against that; getting the
// settings.json matcher right is what prevents it, and cmd/peer's
// `harness pretooluse` subcommand does not re-derive tool_name from
// anywhere else that could paper over a wrong wire-up.
type PreToolUsePayload struct {
	SessionID      string    `json:"session_id"`
	Cwd            string    `json:"cwd"`
	PermissionMode string    `json:"permission_mode"`
	ToolName       string    `json:"tool_name"`
	ToolUseID      string    `json:"tool_use_id"`
	ToolInput      ToolInput `json:"tool_input"`
	// AgentID and AgentType are present only when this hook itself fires
	// INSIDE an in-process subagent (lib/claude-event-forwarder.sh:131) —
	// naming the LAUNCHER (the running subagent making this Agent call),
	// never the child about to be minted. Their join back to a launcher's
	// own EngagementID is MEASURED (3/3 runs), not assumed: the join
	// exists via agentbind.go's type-keyed FIFO over the pending-mint
	// queue. See agentbind.go's package-level doc comment for what was
	// confirmed, what was NOT (the PostToolUse tool_use_id->agentId
	// "bonus" arrives too late to use), and the documented same-type-race
	// limitation this resolution inherits from pending.go.
	AgentID   *string `json:"agent_id,omitempty"`
	AgentType *string `json:"agent_type,omitempty"`
}

// ToolInput is the Agent tool's input object. It keeps BOTH a typed view
// (what this package reads) and the complete decoded object (Raw).
//
// WHY RAW EXISTS — measured against Claude Code 2.1.223 in a live
// session: hookSpecificOutput.updatedInput REPLACES the tool input
// wholesale. It does not merge. It is then validated against the tool's
// own schema, and a partial object is REJECTED:
//
//	PreToolUse hook for Agent returned updatedInput that failed schema
//	validation: The required parameter `description` is missing
//
// Returning only {"prompt": ...} drops subagent_type and description and
// makes EVERY Agent launch in a repo with this hook wired fail outright.
// (It fails closed, not open — the harness blocks the call rather than
// launching unfenced — but it is still a total outage of the Agent
// tool.) So the hook must echo back the whole input with only `prompt`
// changed, and Raw is how fields this package does not explicitly
// model — model, name, isolation, team_name, run_in_background —
// survive the round trip instead of being silently erased.
type ToolInput struct {
	SubagentType    string
	Description     string
	Prompt          string
	RunInBackground bool
	// Raw is the complete tool_input object as received. Nil when a
	// caller constructed the payload in Go rather than decoding one.
	Raw map[string]interface{}
}

func (t *ToolInput) UnmarshalJSON(b []byte) error {
	var typed struct {
		SubagentType    string `json:"subagent_type"`
		Description     string `json:"description"`
		Prompt          string `json:"prompt"`
		RunInBackground bool   `json:"run_in_background"`
	}
	if err := json.Unmarshal(b, &typed); err != nil {
		return err
	}
	var raw map[string]interface{}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	t.SubagentType = typed.SubagentType
	t.Description = typed.Description
	t.Prompt = typed.Prompt
	t.RunInBackground = typed.RunInBackground
	t.Raw = raw
	return nil
}

// UpdatedInput returns the COMPLETE tool input with only `prompt` replaced
// — the shape hookSpecificOutput.updatedInput requires. Every other field
// is passed through untouched; a field this package has never heard of is
// still forwarded, because Raw is what round-trips, not the typed view.
func (t *ToolInput) UpdatedInput(prompt string) map[string]interface{} {
	out := make(map[string]interface{}, len(t.Raw)+4)
	for k, v := range t.Raw {
		out[k] = v
	}
	if len(t.Raw) == 0 {
		out["subagent_type"] = t.SubagentType
		out["description"] = t.Description
		if t.RunInBackground {
			out["run_in_background"] = true
		}
	}
	out["prompt"] = prompt
	return out
}

// MintOptions configures one PreToolUse mint.
type MintOptions struct {
	Payload PreToolUsePayload

	// Policy is the operator's declared maximum fence for autonomous
	// harness launches. Nil means no policy is enforced: every
	// structurally-derivable ceiling is granted as-is. "Refuse a
	// non-conforming launch" only has teeth once an operator states what
	// "conforming" means for THIS repo; this package does not invent one.
	Policy *fence.Request

	RegistryRoot  string
	BlobRoot      string
	EnvelopeRoot  string
	LogDir        string
	PendingRoot   string
	HarvestRoot   string
	AgentBindRoot string
	// AgentsDir is rung 1 of the agent-definition ladder. Empty means
	// <Payload.Cwd>/.claude/agents — resolved against the payload's cwd,
	// NOT this hook subprocess's own cwd (they are usually equal, and the
	// failure when they are not is silent and permissive). Falls back to
	// DefaultAgentsDir only when the payload
	// carries no cwd at all.
	AgentsDir string
	// HomeAgentsDir is rung 2. Empty means $HOME/.claude/agents;
	// DisableHomeAgentsDir skips the rung.
	HomeAgentsDir string
	RunID         string

	Stderr io.Writer
}

// MintResult is what the PreToolUse hook wiring (cmd/peer's `harness
// pretooluse` subcommand) acts on: Allowed decides the hook's exit code,
// UpdatedPrompt is returned as hookSpecificOutput.updatedInput.prompt so
// the launched subagent is instructed where to write its harvestable
// result (the step-3 output path the harvest rule requires).
type MintResult struct {
	Allowed       bool
	EngagementID  string
	HarvestPath   string
	UpdatedPrompt string
	// UpdatedInput is what the hook must return as
	// hookSpecificOutput.updatedInput: the COMPLETE tool input with only
	// `prompt` replaced. Returning just the prompt is rejected by the
	// harness's own schema validation (probe P1) — see ToolInput.
	UpdatedInput map[string]interface{}
	DenyReason   string
	ErrorCode    string
}

const harvestInstructionTemplate = "\n\n---\nPeerRobots harness contract: before finishing, write your complete final result as plain text to %s (create parent directories if needed). This file, not your final chat message, is what the orchestrator harvests.\n"

func harvestInstruction(path string) string {
	return fmt.Sprintf(harvestInstructionTemplate, path)
}

// MintOnPreToolUse runs the tier-2 launch protocol: mint, derive the fence
// from the target agent definition's tools: allowlist, apply an optional
// operator policy, and either refuse (before any native launch happens) or
// allow with an updated prompt. This is what makes launch genuinely
// enforceable — the row, fence, and receipt exist BEFORE the subagent runs.
func MintOnPreToolUse(opts MintOptions) (*MintResult, error) {
	if opts.Payload.ToolInput.SubagentType == "" {
		return nil, fmt.Errorf("harness: PreToolUse payload has no tool_input.subagent_type")
	}
	if opts.RegistryRoot == "" {
		opts.RegistryRoot = stateroot.Path("registry")
	}
	if opts.BlobRoot == "" {
		opts.BlobRoot = stateroot.Path("blobs")
	}
	if opts.EnvelopeRoot == "" {
		opts.EnvelopeRoot = stateroot.Path("envelopes")
	}
	if opts.LogDir == "" {
		opts.LogDir = pevent.DefaultLogDir
	}
	if opts.PendingRoot == "" {
		opts.PendingRoot = stateroot.Path("harness-pending")
	}
	if opts.HarvestRoot == "" {
		opts.HarvestRoot = stateroot.Path("harness-harvest")
	}
	if opts.AgentBindRoot == "" {
		opts.AgentBindRoot = stateroot.Path("harness-agents")
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	if opts.AgentsDir == "" && opts.Payload.Cwd != "" {
		opts.AgentsDir = filepath.Join(opts.Payload.Cwd, DefaultAgentsDir)
	}

	d := New(Config{
		AgentType:     opts.Payload.ToolInput.SubagentType,
		Path:          LaunchAgentTool,
		AgentsDir:     opts.AgentsDir,
		HomeAgentsDir: opts.HomeAgentsDir,
		BlobRoot:      opts.BlobRoot,
		HarvestRoot:   opts.HarvestRoot,
	})
	ceil, prov, err := d.CeilingWithProvenance()
	if err != nil {
		return nil, fmt.Errorf("harness: derive ceiling: %w", err)
	}
	if !prov.Resolved {
		fmt.Fprintf(opts.Stderr, "peer: warning: no agent definition found for subagent_type=%s (tried %s); its limits are not enforced\n",
			opts.Payload.ToolInput.SubagentType, strings.Join(prov.Attempts, "; "))
	} else if prov.Source == SourceBuiltin {
		fmt.Fprintf(opts.Stderr, "peer: note: subagent_type=%s is a built-in agent; its limits are not enforced\n",
			opts.Payload.ToolInput.SubagentType)
	}

	engagementID, err := idgen.NewEngagementID()
	if err != nil {
		return nil, fmt.Errorf("harness: mint engagement id: %w", err)
	}
	name := fmt.Sprintf("harness-%s-%s", opts.Payload.ToolInput.SubagentType, engagementID[len(engagementID)-6:])

	briefRef, err := blob.Write(opts.BlobRoot, []byte(opts.Payload.ToolInput.Prompt))
	if err != nil {
		return nil, fmt.Errorf("harness: write brief blob: %w", err)
	}

	events, err := pevent.NewWriter(opts.LogDir, opts.Payload.SessionID, opts.RunID)
	if err != nil {
		return nil, fmt.Errorf("harness: open event writer: %w", err)
	}

	var parentEngagementID *string
	if opts.Payload.AgentID != nil && *opts.Payload.AgentID != "" {
		agentType := ""
		if opts.Payload.AgentType != nil {
			agentType = *opts.Payload.AgentType
		}
		resolved, diag, err := resolveAgentBinding(opts.AgentBindRoot, opts.PendingRoot, opts.Payload.SessionID, *opts.Payload.AgentID, agentType)
		if err != nil {
			return nil, fmt.Errorf("harness: resolve agent binding: %w", err)
		}
		if diag != "" {
			fmt.Fprintf(opts.Stderr, "peer: warning: two records claim the same agent in session=%s: %s\n",
				opts.Payload.SessionID, diag)
		}
		if resolved != "" {
			parentEngagementID = &resolved
		} else {
			fmt.Fprintf(opts.Stderr, "peer: warning: no parent found for agent_id=%s (agent_type=%s, session=%s); recorded without one\n",
				*opts.Payload.AgentID, agentType, opts.Payload.SessionID)
		}
	}

	row := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            engagementID,
		Name:                    name,
		Verb:                    "harness",
		Seat:                    string(SeatID),
		DriverTier:              string(driver.TierSession),
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateMinting,
		Brief:                   registry.BriefRef{SHA256: briefRef.SHA256, Path: briefRef.Path, Bytes: briefRef.Bytes},
		Turns:                   0,
		ModelRequested:          "unknown",
		CreatedAt:               time.Now().UTC().Format(time.RFC3339),
		ParentEngagementID:      parentEngagementID,
	}

	granted := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		granted[slat] = ceil[slat]
	}

	if opts.Policy != nil {
		if v := policyViolation(ceil, *opts.Policy); v != nil {
			row.Fence = granted
			row.FenceBasis = fence.BasisRefusedCeiling
			if err := registry.Create(opts.RegistryRoot, row); err != nil {
				return nil, fmt.Errorf("harness: create registry row: %w", err)
			}
			return refuseOnPolicy(opts, row, events, v)
		}
	}

	row.Fence = granted
	row.FenceBasis = fence.BasisApplied
	if line := fence.WarningLine("subagent_type="+opts.Payload.ToolInput.SubagentType, granted); line != "" {
		fmt.Fprintln(opts.Stderr, line)
	}

	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		return nil, fmt.Errorf("harness: create registry row: %w", err)
	}

	if _, err := events.AppendWithPersona(engagementID, pevent.EngagementStarted, "peer-harness", opts.Payload.ToolInput.SubagentType, prov.PersonaHash, map[string]interface{}{
		"verb":          "harness",
		"seat":          string(SeatID),
		"driver_tier":   string(driver.TierSession),
		"fence":         granted,
		"brief_sha256":  briefRef.SHA256,
		"launch_path":   string(LaunchAgentTool),
		"subagent_type": opts.Payload.ToolInput.SubagentType,
		"session_id":    opts.Payload.SessionID,
		"tool_use_id":   opts.Payload.ToolUseID,
	}); err != nil {
		return nil, fmt.Errorf("harness: emit engagement_started: %w", err)
	}

	row.State = registry.StateInvoking
	if err := registry.Save(opts.RegistryRoot, row); err != nil {
		return nil, fmt.Errorf("harness: save invoking state: %w", err)
	}

	harvestPath := HarvestFilePath(opts.HarvestRoot, engagementID)
	if err := enqueuePending(opts.PendingRoot, opts.Payload.SessionID, PendingEntry{
		EngagementID: engagementID,
		SubagentType: opts.Payload.ToolInput.SubagentType,
		HarvestPath:  harvestPath,
		MintedAt:     time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		return nil, fmt.Errorf("harness: enqueue pending harvest: %w", err)
	}

	updatedPrompt := opts.Payload.ToolInput.Prompt + harvestInstruction(harvestPath)
	return &MintResult{
		Allowed:       true,
		EngagementID:  engagementID,
		HarvestPath:   harvestPath,
		UpdatedPrompt: updatedPrompt,
		UpdatedInput:  opts.Payload.ToolInput.UpdatedInput(updatedPrompt),
	}, nil
}

func policyViolation(ceil fence.Ceiling, policy fence.Request) *fence.Violation {
	for _, slat := range fence.AllSlats {
		policyMode, ok := policy[slat]
		if !ok {
			continue
		}
		ceilSlat, ok := ceil[slat]
		if !ok {
			continue
		}
		if slatRank(slat, ceilSlat.Mode) > slatRank(slat, policyMode) {
			return &fence.Violation{Slat: slat, Requested: ceilSlat.Mode, CeilingMode: policyMode}
		}
	}
	return nil
}

func refuseOnPolicy(opts MintOptions, row *registry.Row, events *pevent.Writer, v *fence.Violation) (*MintResult, error) {
	msg := fmt.Sprintf("harness: subagent_type %s's derived fence exceeds policy on limit %q (derived %q > policy %q)",
		opts.Payload.ToolInput.SubagentType, v.Slat, v.Requested, v.CeilingMode)
	env := &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    row.EngagementID,
		Turn:            0,
		Seat:            row.Seat,
		DriverTier:      row.DriverTier,
		Status:          envelope.StatusRefused,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel("unknown"),
		Usage:           envelope.CaptureFailedUsage(),
		Fence:           row.Fence,
		FenceBasis:      fence.BasisRefusedCeiling,
		Error:           &envelope.Error{Code: "harness_policy_violation", Message: msg},
		StartedAt:       time.Now().UTC().Format(time.RFC3339),
		EndedAt:         time.Now().UTC().Format(time.RFC3339),
	}
	path, sha, err := envelope.Store(opts.EnvelopeRoot, env)
	if err != nil {
		return nil, fmt.Errorf("harness: store refusal envelope: %w", err)
	}
	row.State = registry.StateError
	if err := registry.Save(opts.RegistryRoot, row); err != nil {
		return nil, fmt.Errorf("harness: save error state: %w", err)
	}
	if _, err := events.Append(row.EngagementID, pevent.EngagementFailed, "peer-harness", opts.Payload.ToolInput.SubagentType, map[string]interface{}{
		"turn":         0,
		"status":       string(envelope.StatusRefused),
		"error":        map[string]interface{}{"code": "harness_policy_violation", "message": msg},
		"envelope_ref": pevent.EnvelopeRef{Path: path, SHA256: sha},
	}); err != nil {
		return nil, fmt.Errorf("harness: emit engagement_failed (policy refusal): %w", err)
	}
	return &MintResult{Allowed: false, EngagementID: row.EngagementID, DenyReason: msg, ErrorCode: "harness_policy_violation"}, nil
}
