package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"io"
	"os"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

// SeatID is "harness" — distinct from the tier-1 ask/hire seat's "claude"
// id (internal/peer/driver/claude), which must never collide with it.
// Some historical rows and envelopes from this tier-2 driver were
// captured under an older "claude" id; internal/peer/ledger.Aggregate and
// every row.Seat-to-launcher resolver must keep those apart from a
// genuine tier-1 ask-claude record by DriverTier/Verb, not by seat id
// alone.
const SeatID driver.SeatID = "harness"

// LaunchPath discriminates the two native launch paths this package has
// measured. It is not a schema enum — it only
// selects which Ceiling this driver reports, and it is recorded on the
// engagement_started event's data payload (not the registry row) as a
// plain string for observability.
type LaunchPath string

const (
	// LaunchAgentTool is a direct `Agent` tool call. PreToolUse fires and
	// can deny it before the subagent exists (Probe A) — the fence this
	// driver reports for this path is DERIVED from the target agent
	// definition's tools: allowlist (DeriveCeiling).
	LaunchAgentTool LaunchPath = "agent_tool"
	// LaunchWorkflowInternal is an agent() call inside a Workflow script.
	// No PreToolUse fires for it (Probe B) — every slat is honor,
	// regardless of the interior agent's own toolset, because nothing
	// enforces it pre-launch.
	LaunchWorkflowInternal LaunchPath = "workflow_internal"
	// LaunchWorkflowBoundary is the outer Workflow tool call. Its fence is a
	// static, least-restrictive join over literal agentType declarations in the
	// script; every slat remains honor because nothing confines the agents once
	// the Workflow has launched.
	LaunchWorkflowBoundary LaunchPath = "workflow_boundary"
)

// HarvestRoot is where a harness engagement's assigned step-3 output path
// lives (the harvest rule: the artifact is the output path, not
// last_assistant_message).
const HarvestRoot = ".peerrobots/harness-harvest"

// HarvestFilePath is the deterministic step-3 output path for engagementID.
// Both the PreToolUse mint (which instructs the subagent to write here) and
// the SubagentStop capture (which reads from here) compute the same path
// from the engagement id alone, so no extra state has to travel between them.
func HarvestFilePath(root, engagementID string) string {
	if root == "" {
		root = stateroot.Path("harness-harvest")
	}
	return root + "/" + engagementID + ".result"
}

// Config configures one harness Driver instance. Unlike the tier-1 drivers
// (constructed once per process against ambient env vars), a harness Driver
// is constructed fresh per launch: its Ceiling depends on which agent type
// is launching and by which path, both of which are per-launch facts
// carried on the PreToolUse/SubagentStop payload.
type Config struct {
	AgentType string
	Path      LaunchPath
	// AgentsDir is rung 1 of the resolution ladder. Callers minting from
	// a PreToolUse payload must pass an ABSOLUTE path derived from that
	// payload's cwd — see MintOnPreToolUse. Empty means DefaultAgentsDir,
	// which is relative to this process's cwd and therefore only correct
	// when hook cwd == session cwd.
	AgentsDir string
	// HomeAgentsDir is rung 2. Empty means $HOME/.claude/agents;
	// DisableHomeAgentsDir skips the rung.
	HomeAgentsDir string
	BlobRoot      string
	HarvestRoot   string
}

// Driver implements driver.Driver and driver.Adopter for the tier-2
// harness seat.
type Driver struct {
	cfg Config
}

// New constructs a harness Driver for one launch.
func New(cfg Config) *Driver {
	if cfg.AgentsDir == "" {
		cfg.AgentsDir = DefaultAgentsDir
	}
	if cfg.BlobRoot == "" {
		cfg.BlobRoot = stateroot.Path("blobs")
	}
	if cfg.HarvestRoot == "" {
		cfg.HarvestRoot = stateroot.Path("harness-harvest")
	}
	return &Driver{cfg: cfg}
}

func (d *Driver) Seat() driver.SeatID { return SeatID }
func (d *Driver) Tier() driver.Tier   { return driver.TierSession }

// Ceiling reports what this launch's driver can actually enforce, before
// Fence() compares it against a request. Exported so mint/harvest callers
// (and tests) don't have to re-resolve the agent definition themselves.
func (d *Driver) Ceiling() (fence.Ceiling, error) {
	ceil, _, err := d.CeilingWithProvenance()
	return ceil, err
}

// Provenance records how (and whether) this launch's agent definition was
// resolved. Callers that write to stderr or to an event payload need this;
// Ceiling() alone folds it into the Detail strings and discards the rest.
type Provenance struct {
	Resolved   bool
	Source     DefinitionSource
	SourcePath string
	// PersonaHash belongs to the resolved file snapshot, not its role label.
	PersonaHash string
	// Attempts is every lookup tried, in ladder order, resolved or not.
	// The unresolvable case is required to name these.
	Attempts []string
}

// CeilingWithProvenance is Ceiling plus the resolution record. The ladder
// is project .claude/agents -> $HOME/.claude/agents -> the built-in table
// -> honorCeiling naming all three attempts. Without this ladder, every
// type without a repo-local .md would silently take the honorCeiling
// branch, which is nearly every type actually launched.
func (d *Driver) CeilingWithProvenance() (fence.Ceiling, Provenance, error) {
	if d.cfg.Path == LaunchWorkflowInternal {
		return honorCeiling("Workflow-internal launch — no PreToolUse fires for agents inside a Workflow (sample-ref0109 Probe B); nothing here is structurally enforceable"),
			Provenance{Attempts: []string{"workflow-internal launch — agent definition not consulted, nothing is enforceable regardless"}}, nil
	}
	def, attempts, err := ResolveAgentDefinition(d.cfg.AgentType, ResolveOptions{
		ProjectAgentsDir: d.cfg.AgentsDir,
		HomeAgentsDir:    d.cfg.HomeAgentsDir,
	})
	if err != nil {
		return honorCeiling(fmt.Sprintf("could not resolve agent definition for subagent_type %q on any rung — attempted: %s; treated as unrestricted",
				d.cfg.AgentType, strings.Join(attempts, "; "))),
			Provenance{Attempts: attempts}, nil
	}
	return DeriveCeiling(def), Provenance{Resolved: true, Source: def.Source, SourcePath: def.SourcePath, PersonaHash: def.PersonaHash, Attempts: attempts}, nil
}

// Fence implements driver.Driver: never an aspirational profile, always
// derived from Ceiling().
func (d *Driver) Fence(req fence.Request) (fence.Profile, error) {
	ceil, err := d.Ceiling()
	if err != nil {
		return nil, err
	}
	return fence.Grant(req, ceil)
}

// Capture implements driver.Driver for the tier-2 seat. raw is the
// SubagentStop hook payload JSON — NOT provider stdout; tier 2 has no
// process boundary to capture stdout from.
//
// HARVEST RULE: the artifact is the step-3 OUTPUT PATH this driver
// assigned at mint time
// (HarvestFilePath), never last_assistant_message — that field is the
// message channel again, merely relayed through a different hook. A
// missing or empty harvest file is a LOUD terminal failure, never
// papered over by falling back to last_assistant_message as though it
// were the artifact.
func (d *Driver) Capture(ctx context.Context, raw io.Reader, e *driver.Engagement) (*envelope.Envelope, error) {
	var payload SubagentStopPayload
	if err := json.NewDecoder(raw).Decode(&payload); err != nil {
		return nil, fmt.Errorf("harness: decode SubagentStop payload: %w", err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	env := &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    e.EngagementID,
		Turn:            e.Turn,
		Seat:            string(SeatID),
		DriverTier:      string(driver.TierSession),
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel("unknown"),
		Usage:           envelope.UnreportedUsage(),
		StartedAt:       now,
		EndedAt:         now,
	}

	harvestPath := HarvestFilePath(d.cfg.HarvestRoot, e.EngagementID)
	data, readErr := os.ReadFile(harvestPath)

	if readErr == nil && len(data) > 0 {
		ref, werr := blob.Write(d.cfg.BlobRoot, data)
		if werr != nil {
			env.Status = envelope.StatusError
			env.Error = &envelope.Error{Code: "capture_failed", Message: fmt.Sprintf("harvest file read but blob write failed: %v", werr)}
			return env, nil
		}
		env.Status = envelope.StatusSuccess
		env.Response = &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
		return env, nil
	}

	corroboration := "empty"
	if payload.LastAssistantMessage != "" {
		corroboration = fmt.Sprintf("non-empty, %d bytes — corroboration only, not treated as the artifact (contracts §6.3)", len(payload.LastAssistantMessage))
	}
	env.Status = envelope.StatusError
	env.Error = &envelope.Error{
		Code: "harvest_output_missing",
		Message: fmt.Sprintf("no result found at assigned harvest path %s (read error: %v); last_assistant_message was %s",
			harvestPath, readErr, corroboration),
	}
	return env, nil
}

// Adopt implements driver.Adopter. It is intentionally a thin confirmation
// step, NOT the enforcement point: Probe A proved PreToolUse can deny a
// launch BEFORE the native call happens, so the real launch protocol —
// mint, derive, fence, refuse-or-allow — runs in MintOnPreToolUse, before
// any HarnessHandle exists. Adopt exists only to satisfy the type-level
// Adopter contract driver.go declares; this driver does not rely on it as
// the sole mechanism.
func (d *Driver) Adopt(ctx context.Context, e *driver.Engagement, h driver.HarnessHandle) error {
	if h.SessionID == "" {
		return fmt.Errorf("harness: adopt: empty session id for engagement %s", e.EngagementID)
	}
	return nil
}
