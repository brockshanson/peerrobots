package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

// WorkflowPreToolUsePayload is the deliberately small Workflow-specific
// PreToolUse shape measured in the 2026-08-05..08-09 archived hook records.
// It is separate from PreToolUsePayload because Workflow supplies script and
// description, never tool_input.subagent_type.
type WorkflowPreToolUsePayload struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Cwd            string `json:"cwd"`
	PermissionMode string `json:"permission_mode"`
	ToolName       string `json:"tool_name"`
	ToolUseID      string `json:"tool_use_id"`
	ToolInput      struct {
		Script      string `json:"script"`
		Description string `json:"description"`
	} `json:"tool_input"`
}

// WorkflowPostToolUsePayload is the launch acknowledgement for a Workflow.
// The tool_response data is admissible only as deterministic launch metadata:
// it has no model-authored output and it is explicitly not a terminus signal.
type WorkflowPostToolUsePayload struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	ToolName       string `json:"tool_name"`
	ToolUseID      string `json:"tool_use_id"`
	ToolResponse   struct {
		Status        string `json:"status"`
		TaskID        string `json:"taskId"`
		TaskType      string `json:"taskType"`
		WorkflowName  string `json:"workflowName"`
		RunID         string `json:"runId"`
		TranscriptDir string `json:"transcriptDir"`
		ScriptPath    string `json:"scriptPath"`
	} `json:"tool_response"`
}

// DefaultWorkflowPendingRoot contains boundary-mint correlation records. It
// is deliberately separate from DefaultPendingRoot: SubagentStop's
// type/FIFO pop must never consume a Workflow boundary, whose only measured
// direct join is tool_use_id on PostToolUse.
const DefaultWorkflowPendingRoot = ".peerrobots/harness-workflow-boundaries"

// WorkflowPendingEntry stores only the direct PreToolUse/PostToolUse join.
// Launch metadata itself belongs on the event stream, not on registry.Row.
type WorkflowPendingEntry struct {
	EngagementID   string `json:"engagement_id"`
	SessionID      string `json:"session_id"`
	ToolUseID      string `json:"tool_use_id"`
	TranscriptPath string `json:"transcript_path,omitempty"`
	RunID          string `json:"run_id,omitempty"`
	TaskID         string `json:"task_id,omitempty"`
	TranscriptDir  string `json:"transcript_dir,omitempty"`
	WorkflowName   string `json:"workflow_name,omitempty"`
	MintedAt       string `json:"minted_at"`
}

// WorkflowInteriorSighting is the durable attribution record for one
// Workflow-internal SubagentStop. The wf_ token in AgentTranscriptPath is the
// exact run_id join measured 3/3; it is intentionally not a session FIFO.
type WorkflowInteriorSighting struct {
	AgentID             string `json:"agent_id"`
	AgentType           string `json:"agent_type"`
	AgentTranscriptPath string `json:"agent_transcript_path"`
}

// WorkflowInspection is the lexical analysis result recorded at mint. A
// false StaticallyComplete is intentionally permissive: a computed or
// omitted agentType makes a tight interior fence indefensible.
type WorkflowInspection struct {
	AgentTypes         []string
	StaticallyComplete bool
	Reason             string
}

var (
	workflowSingleQuotedAgentType = regexp.MustCompile(`agentType\s*:\s*'([^']+)'`)
	workflowDoubleQuotedAgentType = regexp.MustCompile(`agentType\s*:\s*"([^"]+)"`)
	workflowAgentCall             = regexp.MustCompile(`\bagent\s*\(`)
	workflowAgentTypeRHS          = regexp.MustCompile(`agentType\s*:\s*(\S)`)
)

func inspectWorkflowScript(script string) WorkflowInspection {
	types := map[string]struct{}{}
	for _, matches := range [][][]string{workflowSingleQuotedAgentType.FindAllStringSubmatch(script, -1), workflowDoubleQuotedAgentType.FindAllStringSubmatch(script, -1)} {
		for _, match := range matches {
			if match[1] != "" {
				types[match[1]] = struct{}{}
			}
		}
	}

	ordered := make([]string, 0, len(types))
	for agentType := range types {
		ordered = append(ordered, agentType)
	}
	sort.Strings(ordered)

	for _, match := range workflowAgentTypeRHS.FindAllStringSubmatch(script, -1) {
		if match[1] != "'" && match[1] != `"` {
			return WorkflowInspection{
				AgentTypes:         ordered,
				StaticallyComplete: false,
				Reason:             "Workflow script declares a computed or omitted agentType; static inspection cannot bound the interior — sample-ref0109",
			}
		}
	}

	callCount := len(workflowAgentCall.FindAllStringIndex(script, -1))
	if callCount > len(ordered) || (callCount == 0 && len(ordered) > 0) {
		return WorkflowInspection{
			AgentTypes:         ordered,
			StaticallyComplete: false,
			Reason:             "Workflow script declares a computed or omitted agentType; static inspection cannot bound the interior — sample-ref0109",
		}
	}

	return WorkflowInspection{AgentTypes: ordered, StaticallyComplete: true}
}

// MintWorkflowOptions configures the Workflow-boundary PreToolUse mint.
type MintWorkflowOptions struct {
	Payload WorkflowPreToolUsePayload
	Policy  *fence.Request

	RegistryRoot        string
	BlobRoot            string
	EnvelopeRoot        string
	LogDir              string
	WorkflowPendingRoot string
	AgentsDir           string
	HomeAgentsDir       string
	RunID               string
	Stderr              io.Writer
}

type WorkflowMintResult struct {
	Allowed      bool
	EngagementID string
	DenyReason   string
	ErrorCode    string
}

// MintOnWorkflowPreToolUse mints exactly one bounded harness engagement for
// the outer Workflow call. It never rewrites the user's JavaScript: script
// rewriting is a larger intervention than Agent's prompt instrumentation and
// would make a malformed rewrite break the workflow outright.
func MintOnWorkflowPreToolUse(opts MintWorkflowOptions) (*WorkflowMintResult, error) {
	if opts.Payload.ToolName != "Workflow" {
		return nil, fmt.Errorf("harness: workflow PreToolUse payload has tool_name %q, want Workflow", opts.Payload.ToolName)
	}
	if opts.Payload.ToolUseID == "" {
		return nil, fmt.Errorf("harness: Workflow PreToolUse payload has no tool_use_id")
	}
	if opts.Payload.ToolInput.Script == "" {
		return nil, fmt.Errorf("harness: Workflow PreToolUse payload has no tool_input.script")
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
	if opts.WorkflowPendingRoot == "" {
		opts.WorkflowPendingRoot = stateroot.Path("harness-workflow-boundaries")
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	if opts.AgentsDir == "" && opts.Payload.Cwd != "" {
		opts.AgentsDir = filepath.Join(opts.Payload.Cwd, DefaultAgentsDir)
	}

	inspection := inspectWorkflowScript(opts.Payload.ToolInput.Script)
	ceil := workflowCeiling(inspection, opts.AgentsDir, opts.HomeAgentsDir)
	if !inspection.StaticallyComplete {
		fmt.Fprintf(opts.Stderr, "peer: warning: workflow agent types could not all be read: %s\n", inspection.Reason)
	}
	fmt.Fprintln(opts.Stderr, "peer: warning: limits are not enforced inside a workflow run")

	engagementID, err := idgen.NewEngagementID()
	if err != nil {
		return nil, fmt.Errorf("harness: mint workflow engagement id: %w", err)
	}
	name := fmt.Sprintf("harness-workflow-%s", engagementID[len(engagementID)-6:])
	briefRef, err := blob.Write(opts.BlobRoot, []byte(opts.Payload.ToolInput.Script))
	if err != nil {
		return nil, fmt.Errorf("harness: write workflow brief blob: %w", err)
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.Payload.SessionID, opts.RunID)
	if err != nil {
		return nil, fmt.Errorf("harness: open workflow event writer: %w", err)
	}

	granted := ceilingProfile(ceil)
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
		Fence:                   granted,
		FenceBasis:              fence.BasisApplied,
	}

	if opts.Policy != nil {
		if v := policyViolation(ceil, *opts.Policy); v != nil {
			if err := registry.Create(opts.RegistryRoot, row); err != nil {
				return nil, fmt.Errorf("harness: create workflow registry row: %w", err)
			}
			return refuseWorkflowOnPolicy(opts, row, events, v)
		}
	}

	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		return nil, fmt.Errorf("harness: create workflow registry row: %w", err)
	}
	if _, err := events.Append(engagementID, pevent.EngagementStarted, "peer-harness", "workflow-boundary", map[string]interface{}{
		"verb":                            "harness",
		"seat":                            string(SeatID),
		"driver_tier":                     string(driver.TierSession),
		"fence":                           granted,
		"brief_sha256":                    briefRef.SHA256,
		"launch_path":                     string(LaunchWorkflowBoundary),
		"workflow_description":            opts.Payload.ToolInput.Description,
		"agent_types":                     inspection.AgentTypes,
		"agent_types_statically_complete": inspection.StaticallyComplete,
		"session_id":                      opts.Payload.SessionID,
		"tool_use_id":                     opts.Payload.ToolUseID,
	}); err != nil {
		return nil, fmt.Errorf("harness: emit workflow engagement_started: %w", err)
	}

	row.State = registry.StateInvoking
	if err := registry.Save(opts.RegistryRoot, row); err != nil {
		return nil, fmt.Errorf("harness: save workflow invoking state: %w", err)
	}
	if err := enqueueWorkflowPending(opts.WorkflowPendingRoot, WorkflowPendingEntry{
		EngagementID:   engagementID,
		SessionID:      opts.Payload.SessionID,
		ToolUseID:      opts.Payload.ToolUseID,
		TranscriptPath: opts.Payload.TranscriptPath,
		MintedAt:       time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		return nil, fmt.Errorf("harness: enqueue workflow boundary: %w", err)
	}

	return &WorkflowMintResult{Allowed: true, EngagementID: engagementID}, nil
}

func ceilingProfile(ceil fence.Ceiling) fence.Profile {
	profile := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		profile[slat] = ceil[slat]
	}
	return profile
}

func workflowCeiling(inspection WorkflowInspection, agentsDir, homeAgentsDir string) fence.Ceiling {
	if !inspection.StaticallyComplete {
		return workflowHonorCeiling(inspection.Reason)
	}
	if len(inspection.AgentTypes) == 0 {
		return workflowHonorCeiling("Workflow script declares no agent() calls; no interior agent profile can be derived")
	}

	var joined fence.Ceiling
	for _, agentType := range inspection.AgentTypes {
		def, attempts, err := ResolveAgentDefinition(agentType, ResolveOptions{
			ProjectAgentsDir: agentsDir,
			HomeAgentsDir:    homeAgentsDir,
		})
		candidate := fence.Ceiling{}
		if err != nil {
			candidate = honorCeiling(fmt.Sprintf("could not resolve literal Workflow agentType %q — attempted: %s; treated as unrestricted", agentType, strings.Join(attempts, "; ")))
		} else {
			candidate = DeriveCeiling(def)
		}
		if joined == nil {
			joined = candidate
			continue
		}
		for _, slat := range fence.AllSlats {
			if slatRank(slat, candidate[slat].Mode) > slatRank(slat, joined[slat].Mode) {
				joined[slat] = candidate[slat]
			}
		}
	}
	return forceWorkflowHonor(joined)
}

func workflowHonorCeiling(reason string) fence.Ceiling {
	return forceWorkflowHonor(honorCeiling(reason))
}

func forceWorkflowHonor(ceil fence.Ceiling) fence.Ceiling {
	for _, slat := range fence.AllSlats {
		profile := ceil[slat]
		detail := ""
		if profile.Detail != nil {
			detail = *profile.Detail + " — "
		}
		profile.Enforcement = fence.Honor
		profile.HonorReason = fence.ReasonUnbuilt
		profile.Detail = fence.Detail(detail + "Workflow boundary: refusal before launch is enforced at PreToolUse; confinement after launch is not enforced")
		ceil[slat] = profile
	}
	return ceil
}

func refuseWorkflowOnPolicy(opts MintWorkflowOptions, row *registry.Row, events *pevent.Writer, v *fence.Violation) (*WorkflowMintResult, error) {
	msg := fmt.Sprintf("harness: Workflow boundary's derived fence exceeds policy on limit %q (derived %q > policy %q)", v.Slat, v.Requested, v.CeilingMode)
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
		return nil, fmt.Errorf("harness: store workflow refusal envelope: %w", err)
	}
	row.State = registry.StateError
	row.FenceBasis = fence.BasisRefusedCeiling
	if err := registry.Save(opts.RegistryRoot, row); err != nil {
		return nil, fmt.Errorf("harness: save workflow error state: %w", err)
	}
	if _, err := events.Append(row.EngagementID, pevent.EngagementFailed, "peer-harness", "workflow-boundary", map[string]interface{}{
		"turn":         0,
		"status":       string(envelope.StatusRefused),
		"launch_path":  string(LaunchWorkflowBoundary),
		"error":        map[string]interface{}{"code": "harness_policy_violation", "message": msg},
		"envelope_ref": pevent.EnvelopeRef{Path: path, SHA256: sha},
	}); err != nil {
		return nil, fmt.Errorf("harness: emit workflow engagement_failed: %w", err)
	}
	return &WorkflowMintResult{Allowed: false, EngagementID: row.EngagementID, DenyReason: msg, ErrorCode: "harness_policy_violation"}, nil
}

func workflowPendingPath(root, sessionID, toolUseID string) string {
	digest := sha256.Sum256([]byte(toolUseID))
	return filepath.Join(root, sessionID, hex.EncodeToString(digest[:])+".json")
}

func enqueueWorkflowPending(root string, entry WorkflowPendingEntry) error {
	if root == "" {
		root = stateroot.Path("harness-workflow-boundaries")
	}
	if entry.EngagementID == "" || entry.SessionID == "" || entry.ToolUseID == "" {
		return fmt.Errorf("workflow boundary entry requires engagement_id, session_id, and tool_use_id")
	}
	path := workflowPendingPath(root, entry.SessionID, entry.ToolUseID)
	if err := stateroot.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", filepath.Dir(path), err)
	}
	data, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	data = append(data, '\n')
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("workflow boundary already exists for session=%s tool_use_id=%s", entry.SessionID, entry.ToolUseID)
		}
		return fmt.Errorf("create %s: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	return nil
}

func loadWorkflowPending(root, sessionID, toolUseID string) (*WorkflowPendingEntry, error) {
	return loadWorkflowPendingWithReadFile(root, sessionID, toolUseID, fsutil.ReadFile)
}

func loadWorkflowPendingWithReadFile(root, sessionID, toolUseID string, readFile func(string) ([]byte, error)) (*WorkflowPendingEntry, error) {
	if root == "" {
		root = stateroot.Path("harness-workflow-boundaries")
	}
	path := workflowPendingPath(root, sessionID, toolUseID)
	data, err := readFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var entry WorkflowPendingEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return nil, fmt.Errorf("unmarshal %s: %w", path, err)
	}
	if entry.SessionID != sessionID || entry.ToolUseID != toolUseID {
		return nil, fmt.Errorf("workflow boundary %s does not match requested session/tool_use_id", path)
	}
	return &entry, nil
}

func saveWorkflowPending(root string, entry WorkflowPendingEntry) error {
	if root == "" {
		root = stateroot.Path("harness-workflow-boundaries")
	}
	path := workflowPendingPath(root, entry.SessionID, entry.ToolUseID)
	data, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp.")
	if err != nil {
		return fmt.Errorf("create temp beside %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmpName, err)
	}
	if err := fsutil.RenameReplace(tmpName, path); err != nil {
		return fmt.Errorf("rename %s -> %s: %w", tmpName, path, err)
	}
	return nil
}

type WorkflowEnrichmentOptions struct {
	Payload             WorkflowPostToolUsePayload
	RegistryRoot        string
	LogDir              string
	WorkflowPendingRoot string
	RunID               string
	Stderr              io.Writer
}

type WorkflowEnrichmentResult struct {
	Matched      bool
	EngagementID string
}

// EnrichWorkflowPostToolUse records launch metadata for the boundary minted
// by the matching PreToolUse. PostToolUse is never allowed to mint, retire,
// capture, or otherwise terminate an engagement: every measured record is an
// async launch acknowledgement, not workflow completion.
func EnrichWorkflowPostToolUse(opts WorkflowEnrichmentOptions) (*WorkflowEnrichmentResult, error) {
	if opts.Payload.ToolName != "Workflow" {
		return nil, fmt.Errorf("harness: workflow PostToolUse payload has tool_name %q, want Workflow", opts.Payload.ToolName)
	}
	if opts.Payload.ToolUseID == "" {
		return nil, fmt.Errorf("harness: Workflow PostToolUse payload has no tool_use_id")
	}
	if opts.RegistryRoot == "" {
		opts.RegistryRoot = stateroot.Path("registry")
	}
	if opts.LogDir == "" {
		opts.LogDir = pevent.DefaultLogDir
	}
	if opts.WorkflowPendingRoot == "" {
		opts.WorkflowPendingRoot = stateroot.Path("harness-workflow-boundaries")
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}

	entry, err := loadWorkflowPending(opts.WorkflowPendingRoot, opts.Payload.SessionID, opts.Payload.ToolUseID)
	if err != nil {
		return nil, fmt.Errorf("harness: load workflow boundary: %w", err)
	}
	if entry == nil {
		fmt.Fprintf(opts.Stderr, "peer: warning: harness workflow posttooluse found no minted boundary for session=%s tool_use_id=%s; no-op, never minting from PostToolUse\n", opts.Payload.SessionID, opts.Payload.ToolUseID)
		return &WorkflowEnrichmentResult{Matched: false}, nil
	}
	if opts.Payload.ToolResponse.RunID == "" || opts.Payload.ToolResponse.TaskID == "" || opts.Payload.ToolResponse.TranscriptDir == "" || opts.Payload.ToolResponse.WorkflowName == "" {
		return nil, fmt.Errorf("harness: Workflow PostToolUse tool_response lacks required launch metadata (runId, taskId, transcriptDir, or workflowName)")
	}
	if _, err := registry.Load(opts.RegistryRoot, entry.EngagementID); err != nil {
		return nil, fmt.Errorf("harness: load minted workflow row %s: %w", entry.EngagementID, err)
	}
	entry.TranscriptPath = firstNonEmpty(opts.Payload.TranscriptPath, entry.TranscriptPath)
	entry.RunID = opts.Payload.ToolResponse.RunID
	entry.TaskID = opts.Payload.ToolResponse.TaskID
	entry.TranscriptDir = opts.Payload.ToolResponse.TranscriptDir
	entry.WorkflowName = opts.Payload.ToolResponse.WorkflowName
	if err := saveWorkflowPending(opts.WorkflowPendingRoot, *entry); err != nil {
		return nil, fmt.Errorf("harness: save enriched workflow boundary: %w", err)
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.Payload.SessionID, opts.RunID)
	if err != nil {
		return nil, fmt.Errorf("harness: open workflow enrichment event writer: %w", err)
	}
	if _, err := events.Append(entry.EngagementID, pevent.WorkflowLaunchEnriched, "peer-harness", "workflow-boundary", map[string]interface{}{
		"launch_path":    string(LaunchWorkflowBoundary),
		"tool_use_id":    opts.Payload.ToolUseID,
		"run_id":         opts.Payload.ToolResponse.RunID,
		"task_id":        opts.Payload.ToolResponse.TaskID,
		"transcript_dir": opts.Payload.ToolResponse.TranscriptDir,
		"workflow_name":  opts.Payload.ToolResponse.WorkflowName,
	}); err != nil {
		return nil, fmt.Errorf("harness: emit workflow launch enrichment: %w", err)
	}
	return &WorkflowEnrichmentResult{Matched: true, EngagementID: entry.EngagementID}, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// WorkflowNotificationPayload is the small UserPromptSubmit shape used by
// the Workflow terminus. Prompt is harness-authored runtime metadata, not a
// model-generated reporting channel.
type WorkflowNotificationPayload struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Prompt         string `json:"prompt"`
}

// WorkflowSpend is the measured usage vocabulary delivered in a Workflow
// task-notification. Pointers preserve the distinction between an absent
// counter and a real zero (notably fast-failure subagent_tokens=0).
type WorkflowSpend struct {
	SubagentTokens *int64
	DurationMS     *int64
	AgentCount     *int64
	AgentsDone     *int64
	AgentsError    *int64
}

// WorkflowTerminusResult describes an idempotent terminal attempt. An
// already-terminal or in-progress result is deliberately a successful no-op:
// UserPromptSubmit task notifications are at-least-once delivered.
type WorkflowTerminusResult struct {
	Matched         bool
	EngagementID    string
	Captured        bool
	AlreadyTerminal bool
	InProgress      bool
}

// WorkflowNotificationOptions keeps the no-op fast path testable. ReadFile
// is consulted only after prompt filtering and regex extraction; callers
// normally leave it nil for fsutil.ReadFile.
type WorkflowNotificationOptions struct {
	Payload             WorkflowNotificationPayload
	RegistryRoot        string
	BlobRoot            string
	EnvelopeRoot        string
	LogDir              string
	WorkflowPendingRoot string
	RunID               string
	Stderr              io.Writer
	ReadFile            func(string) ([]byte, error)
}

var (
	workflowNotificationToolUseID = regexp.MustCompile(`(?s)<tool-use-id>([^<]+)</tool-use-id>`)
	workflowNotificationTaskID    = regexp.MustCompile(`(?s)<task-id>([^<]+)</task-id>`)
	workflowNotificationStatus    = regexp.MustCompile(`(?s)<status>(completed|failed)</status>`)
	workflowRunIDFromPath         = regexp.MustCompile(`\bwf_[a-z0-9-]+\b`)
)

// HandleWorkflowNotification implements the Workflow UserPromptSubmit
// terminus. It must be fail-open: unlike an earlier fail-closed mint design, this is
// post-admission bookkeeping and a missed capture is reaper-recoverable.
func HandleWorkflowNotification(opts WorkflowNotificationOptions) (*WorkflowTerminusResult, error) {
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	if opts.ReadFile == nil {
		opts.ReadFile = fsutil.ReadFile
	}

	// FAIL OPEN: this hot path runs for every UserPromptSubmit, so a prompt
	// without harness task metadata must exit before any filesystem access.
	if !strings.Contains(opts.Payload.Prompt, "<task-notification>") {
		return &WorkflowTerminusResult{}, nil
	}

	toolUseID, err := requiredWorkflowNotificationField(workflowNotificationToolUseID, opts.Payload.Prompt, "tool-use-id")
	if err != nil {
		return nil, err
	}
	taskID, err := requiredWorkflowNotificationField(workflowNotificationTaskID, opts.Payload.Prompt, "task-id")
	if err != nil {
		return nil, err
	}
	status, err := requiredWorkflowNotificationField(workflowNotificationStatus, opts.Payload.Prompt, "status")
	if err != nil {
		return nil, err
	}

	entry, err := loadWorkflowPendingWithReadFile(opts.WorkflowPendingRoot, opts.Payload.SessionID, toolUseID, opts.ReadFile)
	if err != nil {
		return nil, fmt.Errorf("harness: load workflow boundary notification correlation: %w", err)
	}
	if entry == nil {
		fmt.Fprintf(opts.Stderr, "peer: warning: harness workflow-notification found no Workflow boundary for session=%s tool_use_id=%s; no-op (Agent and Bash task notifications share this hook)\n", opts.Payload.SessionID, toolUseID)
		return &WorkflowTerminusResult{}, nil
	}
	if entry.TaskID != "" && entry.TaskID != taskID {
		return nil, fmt.Errorf("harness: workflow notification task_id %q does not byte-match enriched boundary task_id %q", taskID, entry.TaskID)
	}

	final := workflowFinalizeOptions{
		Entry:               *entry,
		RegistryRoot:        opts.RegistryRoot,
		BlobRoot:            opts.BlobRoot,
		EnvelopeRoot:        opts.EnvelopeRoot,
		LogDir:              opts.LogDir,
		WorkflowPendingRoot: opts.WorkflowPendingRoot,
		RunID:               opts.RunID,
		Mechanism:           "hook",
		TranscriptPath:      firstNonEmpty(opts.Payload.TranscriptPath, entry.TranscriptPath),
	}
	if status == "completed" {
		spend, err := workflowSpendFromNotification(opts.Payload.Prompt)
		if err != nil {
			return nil, err
		}
		final.Captured = true
		final.Artifact = []byte(opts.Payload.Prompt)
		final.Spend = spend
	} else {
		final.ReasonCode = "workflow_notification_failed"
		final.Reason = opts.Payload.Prompt
	}
	result, err := finalizeWorkflowBoundary(final)
	if err != nil {
		return nil, err
	}
	if result.AlreadyTerminal {
		fmt.Fprintf(opts.Stderr, "peer: harness workflow-notification boundary %s is already terminal; at-least-once delivery no-op\n", result.EngagementID)
	}
	if result.InProgress {
		fmt.Fprintf(opts.Stderr, "peer: harness workflow-notification boundary %s is already being finalized; at-least-once delivery no-op\n", result.EngagementID)
	}
	return result, nil
}

func requiredWorkflowNotificationField(pattern *regexp.Regexp, prompt, name string) (string, error) {
	matches := pattern.FindStringSubmatch(prompt)
	if len(matches) != 2 || matches[1] == "" {
		return "", fmt.Errorf("harness: workflow task-notification lacks valid <%s>", name)
	}
	return matches[1], nil
}

func workflowSpendFromNotification(prompt string) (WorkflowSpend, error) {
	values := map[string]**int64{
		"subagent_tokens": new(*int64),
		"duration_ms":     new(*int64),
		"agent_count":     new(*int64),
		"agents_done":     new(*int64),
		"agents_error":    new(*int64),
	}
	for name, destination := range values {
		match := regexp.MustCompile(`(?s)<` + regexp.QuoteMeta(name) + `>([^<]+)</` + regexp.QuoteMeta(name) + `>`).FindStringSubmatch(prompt)
		if len(match) != 2 {
			return WorkflowSpend{}, fmt.Errorf("harness: workflow task-notification lacks <%s>", name)
		}
		value, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil {
			return WorkflowSpend{}, fmt.Errorf("harness: workflow task-notification <%s>=%q is not an integer: %w", name, match[1], err)
		}
		*destination = &value
	}
	return WorkflowSpend{
		SubagentTokens: *values["subagent_tokens"],
		DurationMS:     *values["duration_ms"],
		AgentCount:     *values["agent_count"],
		AgentsDone:     *values["agents_done"],
		AgentsError:    *values["agents_error"],
	}, nil
}

type workflowFinalizeOptions struct {
	Entry               WorkflowPendingEntry
	RegistryRoot        string
	BlobRoot            string
	EnvelopeRoot        string
	LogDir              string
	WorkflowPendingRoot string
	RunID               string
	Mechanism           string
	Captured            bool
	Artifact            []byte
	Spend               WorkflowSpend
	ReasonCode          string
	Reason              string
	TranscriptPath      string
	ReapEvidence        string
}

// WorkflowReapOptions is the reaper-facing terminal bridge. The reaper owns
// evidence selection; this package owns the shared idempotent state change so
// a hook and a sweep can never both terminate the same boundary.
type WorkflowReapOptions struct {
	Entry               WorkflowPendingEntry
	RegistryRoot        string
	BlobRoot            string
	EnvelopeRoot        string
	LogDir              string
	WorkflowPendingRoot string
	RunID               string
	Captured            bool
	Artifact            []byte
	Spend               WorkflowSpend
	ReasonCode          string
	Reason              string
	TranscriptPath      string
	ReapEvidence        string
}

// FinalizeReapedWorkflowBoundary applies a reaper-selected terminal verdict.
func FinalizeReapedWorkflowBoundary(opts WorkflowReapOptions) (*WorkflowTerminusResult, error) {
	return finalizeWorkflowBoundary(workflowFinalizeOptions{
		Entry:               opts.Entry,
		RegistryRoot:        opts.RegistryRoot,
		BlobRoot:            opts.BlobRoot,
		EnvelopeRoot:        opts.EnvelopeRoot,
		LogDir:              opts.LogDir,
		WorkflowPendingRoot: opts.WorkflowPendingRoot,
		RunID:               opts.RunID,
		Mechanism:           "reaped",
		Captured:            opts.Captured,
		Artifact:            opts.Artifact,
		Spend:               opts.Spend,
		ReasonCode:          opts.ReasonCode,
		Reason:              opts.Reason,
		TranscriptPath:      opts.TranscriptPath,
		ReapEvidence:        opts.ReapEvidence,
	})
}

func finalizeWorkflowBoundary(opts workflowFinalizeOptions) (*WorkflowTerminusResult, error) {
	if opts.RegistryRoot == "" {
		opts.RegistryRoot = stateroot.Path("registry")
	}
	if opts.BlobRoot == "" {
		opts.BlobRoot = stateroot.Path("blobs")
	}
	if opts.EnvelopeRoot == "" {
		opts.EnvelopeRoot = stateroot.Path("envelopes")
	}
	if opts.WorkflowPendingRoot == "" {
		opts.WorkflowPendingRoot = stateroot.Path("harness-workflow-boundaries")
	}
	row, err := registry.Load(opts.RegistryRoot, opts.Entry.EngagementID)
	if err != nil {
		return nil, fmt.Errorf("harness: load workflow boundary row %s: %w", opts.Entry.EngagementID, err)
	}
	if row.State.Terminal() {
		return &WorkflowTerminusResult{Matched: true, EngagementID: opts.Entry.EngagementID, AlreadyTerminal: true}, nil
	}

	claimed, err := claimWorkflowTerminus(opts.WorkflowPendingRoot, opts.Entry)
	if err != nil {
		return nil, err
	}
	if !claimed {
		row, err := registry.Load(opts.RegistryRoot, opts.Entry.EngagementID)
		if err != nil {
			return nil, fmt.Errorf("harness: reload workflow boundary row %s after terminus claim: %w", opts.Entry.EngagementID, err)
		}
		if row.State.Terminal() {
			return &WorkflowTerminusResult{Matched: true, EngagementID: opts.Entry.EngagementID, AlreadyTerminal: true}, nil
		}
		return &WorkflowTerminusResult{Matched: true, EngagementID: opts.Entry.EngagementID, InProgress: true}, nil
	}
	completed := false
	defer func() {
		if !completed {
			_ = os.Remove(workflowTerminusClaimPath(opts.WorkflowPendingRoot, opts.Entry))
		}
	}()

	interiors, err := loadWorkflowInteriorSightings(opts.WorkflowPendingRoot, opts.Entry)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	var env *envelope.Envelope
	if opts.Captured {
		artifact, err := blob.Write(opts.BlobRoot, opts.Artifact)
		if err != nil {
			return nil, fmt.Errorf("harness: store workflow terminal artifact: %w", err)
		}
		env = &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			EngagementID:    opts.Entry.EngagementID,
			Turn:            1,
			Seat:            row.Seat,
			DriverTier:      row.DriverTier,
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("unknown"),
			Usage:           workflowEnvelopeUsage(opts.Spend),
			Fence:           row.Fence,
			FenceBasis:      row.FenceBasis,
			Response:        &envelope.Response{SHA256: artifact.SHA256, Store: blob.StoreName, BlobPath: artifact.Path, Bytes: artifact.Bytes},
			StartedAt:       now,
			EndedAt:         now,
		}
	} else {
		if opts.ReasonCode == "" {
			opts.ReasonCode = "workflow_terminal_failed"
		}
		env = &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			EngagementID:    opts.Entry.EngagementID,
			Turn:            1,
			Seat:            row.Seat,
			DriverTier:      row.DriverTier,
			Status:          envelope.StatusError,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("unknown"),
			Usage:           envelope.UnreportedUsage(),
			Fence:           row.Fence,
			FenceBasis:      row.FenceBasis,
			Error:           &envelope.Error{Code: opts.ReasonCode, Message: opts.Reason},
			StartedAt:       now,
			EndedAt:         now,
		}
	}
	path, sha, err := envelope.Store(opts.EnvelopeRoot, env)
	if err != nil {
		return nil, fmt.Errorf("harness: store workflow terminal envelope: %w", err)
	}
	if _, err := registry.Update(opts.RegistryRoot, opts.Entry.EngagementID, func(r *registry.Row) error {
		if opts.Captured {
			r.State = registry.StateIdle
		} else {
			r.State = registry.StateError
		}
		r.Turns = env.Turn
		r.LastTurnAt = &now
		return nil
	}); err != nil {
		return nil, fmt.Errorf("harness: save workflow terminal row: %w", err)
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.Entry.SessionID, opts.RunID)
	if err != nil {
		return nil, fmt.Errorf("harness: open workflow terminal event writer: %w", err)
	}
	ref := pevent.EnvelopeRef{Path: path, SHA256: sha}
	if opts.Captured {
		if _, err := events.Append(opts.Entry.EngagementID, pevent.EngagementCaptured, "peer-harness", "workflow-boundary", map[string]interface{}{
			"turn":         env.Turn,
			"status":       string(env.Status),
			"envelope_ref": ref,
			"launch_path":  string(LaunchWorkflowBoundary),
		}); err != nil {
			return nil, fmt.Errorf("harness: emit workflow engagement_captured: %w", err)
		}
	} else if _, err := events.Append(opts.Entry.EngagementID, pevent.EngagementFailed, "peer-harness", "workflow-boundary", map[string]interface{}{
		"turn":         env.Turn,
		"status":       string(env.Status),
		"envelope_ref": ref,
		"launch_path":  string(LaunchWorkflowBoundary),
		"error":        map[string]interface{}{"code": opts.ReasonCode, "message": opts.Reason},
	}); err != nil {
		return nil, fmt.Errorf("harness: emit workflow engagement_failed: %w", err)
	}
	if _, err := events.Append(opts.Entry.EngagementID, pevent.WorkflowTerminated, "peer-harness", "workflow-boundary", workflowTerminusEventData(opts, ref, interiors)); err != nil {
		return nil, fmt.Errorf("harness: emit workflow terminus provenance: %w", err)
	}
	completed = true
	return &WorkflowTerminusResult{Matched: true, EngagementID: opts.Entry.EngagementID, Captured: opts.Captured}, nil
}

func workflowEnvelopeUsage(spend WorkflowSpend) envelope.Usage {
	if spend.SubagentTokens == nil {
		return envelope.UnreportedUsage()
	}
	return envelope.Usage{Availability: envelope.UsageReported, Output: spend.SubagentTokens}
}

func workflowTerminusEventData(opts workflowFinalizeOptions, ref pevent.EnvelopeRef, interiors []WorkflowInteriorSighting) map[string]interface{} {
	data := map[string]interface{}{
		"launch_path":        string(LaunchWorkflowBoundary),
		"mechanism":          opts.Mechanism,
		"status":             map[bool]string{true: "captured", false: "failed"}[opts.Captured],
		"tool_use_id":        opts.Entry.ToolUseID,
		"task_id":            opts.Entry.TaskID,
		"run_id":             opts.Entry.RunID,
		"transcript_path":    opts.TranscriptPath,
		"envelope_ref":       ref,
		"interior_sightings": interiors,
	}
	if opts.Captured {
		data["spend"] = map[string]*int64{
			"subagent_tokens": opts.Spend.SubagentTokens,
			"duration_ms":     opts.Spend.DurationMS,
			"agent_count":     opts.Spend.AgentCount,
			"agents_done":     opts.Spend.AgentsDone,
			"agents_error":    opts.Spend.AgentsError,
		}
	} else {
		data["reason_code"] = opts.ReasonCode
		data["reason"] = opts.Reason
	}
	if opts.ReapEvidence != "" {
		data["reap_evidence"] = opts.ReapEvidence
	}
	return data
}

func workflowTerminusClaimPath(root string, entry WorkflowPendingEntry) string {
	return workflowPendingPath(root, entry.SessionID, entry.ToolUseID) + ".terminal"
}

func claimWorkflowTerminus(root string, entry WorkflowPendingEntry) (bool, error) {
	if root == "" {
		root = stateroot.Path("harness-workflow-boundaries")
	}
	path := workflowTerminusClaimPath(root, entry)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, fmt.Errorf("harness: claim workflow terminus %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return false, fmt.Errorf("harness: close workflow terminus claim %s: %w", path, err)
	}
	return true, nil
}

func workflowInteriorRoot(root string, entry WorkflowPendingEntry) string {
	return workflowPendingPath(root, entry.SessionID, entry.ToolUseID) + ".interiors"
}

// WorkflowInteriorResult says whether the exact wf_ run_id join found a
// boundary. It never consumes the Agent-path pending queue.
type WorkflowInteriorResult struct {
	Matched      bool
	EngagementID string
	Duplicate    bool
}

// RecordWorkflowInteriorSighting attributes a Workflow-internal SubagentStop
// to the one boundary whose banked run_id byte-equals the wf_ path token.
func RecordWorkflowInteriorSighting(root string, payload SubagentStopPayload) (*WorkflowInteriorResult, error) {
	if root == "" {
		root = stateroot.Path("harness-workflow-boundaries")
	}
	tokens := workflowRunIDFromPath.FindAllString(payload.AgentTranscriptPath, -1)
	if len(tokens) != 1 {
		return &WorkflowInteriorResult{}, fmt.Errorf("harness: workflow interior path must contain exactly one wf_ run_id token, got %v", tokens)
	}
	entries, err := listWorkflowPending(root)
	if err != nil {
		return nil, err
	}
	var matched *WorkflowPendingEntry
	for i := range entries {
		entry := &entries[i]
		if entry.SessionID == payload.SessionID && entry.RunID == tokens[0] {
			if matched != nil {
				return nil, fmt.Errorf("harness: duplicate Workflow boundary run_id %q in session %s", tokens[0], payload.SessionID)
			}
			matched = entry
		}
	}
	if matched == nil {
		return &WorkflowInteriorResult{}, nil
	}
	if err := stateroot.MkdirAll(workflowInteriorRoot(root, *matched), 0o755); err != nil {
		return nil, fmt.Errorf("harness: mkdir workflow interior sightings: %w", err)
	}
	sighting := WorkflowInteriorSighting{AgentID: payload.AgentID, AgentType: payload.AgentType, AgentTranscriptPath: payload.AgentTranscriptPath}
	data, err := json.Marshal(sighting)
	if err != nil {
		return nil, fmt.Errorf("harness: marshal workflow interior sighting: %w", err)
	}
	digest := sha256.Sum256([]byte(payload.AgentID + "\x00" + payload.AgentTranscriptPath))
	path := filepath.Join(workflowInteriorRoot(root, *matched), hex.EncodeToString(digest[:])+".json")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return &WorkflowInteriorResult{Matched: true, EngagementID: matched.EngagementID, Duplicate: true}, nil
		}
		return nil, fmt.Errorf("harness: create workflow interior sighting: %w", err)
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("harness: write workflow interior sighting: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("harness: close workflow interior sighting: %w", err)
	}
	return &WorkflowInteriorResult{Matched: true, EngagementID: matched.EngagementID}, nil
}

func listWorkflowPending(root string) ([]WorkflowPendingEntry, error) {
	entries := []WorkflowPendingEntry{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".json" || strings.Contains(path, ".interiors") {
			return nil
		}
		data, err := fsutil.ReadFile(path)
		if err != nil {
			return err
		}
		var entry WorkflowPendingEntry
		if err := json.Unmarshal(data, &entry); err != nil {
			return fmt.Errorf("unmarshal %s: %w", path, err)
		}
		entries = append(entries, entry)
		return nil
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return entries, nil
		}
		return nil, fmt.Errorf("harness: list workflow boundaries: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].MintedAt < entries[j].MintedAt
	})
	return entries, nil
}

// ListWorkflowPending exposes the reaper's non-destructive boundary inventory.
func ListWorkflowPending(root string) ([]WorkflowPendingEntry, error) {
	if root == "" {
		root = stateroot.Path("harness-workflow-boundaries")
	}
	return listWorkflowPending(root)
}

func loadWorkflowInteriorSightings(root string, entry WorkflowPendingEntry) ([]WorkflowInteriorSighting, error) {
	dir := workflowInteriorRoot(root, entry)
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("harness: read workflow interior sightings %s: %w", dir, err)
	}
	var sightings []WorkflowInteriorSighting
	for _, file := range files {
		if file.IsDir() || filepath.Ext(file.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil {
			return nil, err
		}
		var sighting WorkflowInteriorSighting
		if err := json.Unmarshal(data, &sighting); err != nil {
			return nil, fmt.Errorf("harness: unmarshal workflow interior sighting %s: %w", file.Name(), err)
		}
		sightings = append(sightings, sighting)
	}
	return sightings, nil
}
