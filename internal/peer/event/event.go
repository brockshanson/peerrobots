// Package event is the single codec owner for the unified v2 event stream
// (schemas/event.v2.json): the one Event struct, the writer that marshals
// it (engagement_* lifecycle events and, via the driver telemetry mappers,
// the per-provider observation vocabulary), and DecodeEventStrict, the
// unknown-field-rejecting reader every consumer shares. The file tailer
// lives in the watch subpackage so this package stays dependency-free.
package event

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/standin"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"

	"github.com/peerrobots/peerrobots/internal/peer/failpoint"
	"github.com/peerrobots/peerrobots/internal/peer/reporoot"
)

// SchemaVersion is the event.v2.json version this package emits.
//
// 2.1.0: additive-optional top-level writer_id field, plus three additive
// allOf branches (stall_warning, lease_renewed, lease_state_changed) and
// the workflow_terminated branch this package was missing.
// lib/claude-event-forwarder.sh:42 legitimately stays pinned at 2.0.0 — it
// emits no new branch, so the divergence is not drift.
//
// 2.2.0: one additive allOf branch, telemetry_silent, replacing
// stall_warning. Additive because the stall_warning branch is retained as
// deprecated-but-valid — a reader of an archived log must keep validating
// lines nothing emits any more.
//
// 2.3.0: one additive-optional field, artifacts, on the existing
// engagement_retired branch (plus its retired_artifact $def). Additive
// because the field is optional and no reader is required to understand
// it — a 2.2.0 consumer that ignores it sees exactly the
// engagement_retired it saw before. The branch itself predates 2.0.0 with
// no emitter and no const; this version is the first to emit it.
//
// 2.4.0: one additive-optional field, message_blob_sha256, on the existing
// engagement_captured branch. Present only when ask/hire's
// assigned-artifact contract repoints envelope.response at the artifact,
// naming the driver's own message-channel blob as corroboration.
//
// 2.5.0: one additive-optional field, artifact_contract, on the same
// engagement_captured branch — the per-seat rollout gate's own required
// disclosure that the contract applied, or was explicitly withheld because
// the granted fence did not show fs as Enforced for this turn. Recorded on
// every ask/hire capture, applied or not.
//
// 2.6.0: one additive allOf branch, agent_message_observed, replacing
// agent_response as what the Go provider mappers (codex, gemini) emit per
// completed/DONE message. Additive because agent_response is retained as
// deprecated-but-valid — an archived log full of agent_response lines must
// keep validating. The new branch carries sequence/bytes/sha256 — never
// the message text itself (prose stays in the content-addressed blob,
// retrieved deliberately through `peer result`). Riding the same MINOR
// bump: the schema's top-level metrics slot gets its first writer —
// Event.Metrics below — closing the gap left at the event altitude
// (per-turn usage was already closed at the envelope).
//
// 2.7.0: one additive allOf branch, engagement_parent_finished, for a
// parent engagement's own terminal event. Neither existing candidate
// (engagement_captured_data / engagement_failed_data) fits: both require
// envelope_ref, and a parent structurally never invokes a provider and
// never has an envelope. One type covers both outcomes a parent can reach
// terminally (a normal finish success, outcome:"idle", and a `peer hire
// kill`, outcome:"error"), distinguished by the outcome field, the same
// shape engagement_captured_data's status enum already uses. Voices never
// emit this type — a killed or spawn-failed voice always uses the
// ordinary engagement_failed, because a voice's events describe a
// provider turn even when that turn never happened.
//
// 2.8.0 adds same-event closed-set evidence and producer effect observations.
//
// 2.9.0 adds one additive-optional top-level field, delegation_id, mirroring
// 2.1.0's writer_id precedent: optional, and a 2.8.0 reader that ignores it
// sees exactly the event it saw before. dlg_ is additive to eng_ as the
// primary handle a caller resolves by; this field lets a reader tailing
// only events.jsonl join on it without a registry lookup. Stamped once per
// Writer at the point its delegation id is known (SetWriterDelegationID)
// rather than threaded through every Append* call site.
//
// 2.10.0 adds optional hire-start build and ledger provenance. A development
// hire can now prove that it left the shared ledger untouched without making
// its local engagement look like a release-ledger engagement.
//
// 2.11.0 adds one additive allOf branch, turn_usage_observed, for codex's
// `turn.completed` stream event: codex's --json stream reports usage per
// TURN, not cumulative, and until now the mapper
// (codex/telemetry.go) skipped the line entirely, so a long-running hire
// showed no token activity until the final receipt. The per-turn counters
// ride the schema's existing top-level `metrics` slot (tokens_in,
// tokens_out, thinking_tokens, cache_read_tokens — the same fields
// gemini's mapper already populates on tool_use_post/
// agent_message_observed); status.go sums Metrics across every admitted
// event for an engagement into a running total, so this one small,
// provider-agnostic reducer covers both seats without new per-provider
// logic there.
//
// 2.12.0 adds two additive-optional fields on turn_usage_observed_data:
// source (rollout|turn_completed) and quota — the owner review that
// followed 2.11.0 found a hire voice is one `codex exec` call, and
// turn.completed fires exactly once, at exit, so 2.11.0's wiring never
// actually showed usage MID-run. The real mid-run source is codex's own
// session rollout file, polled on a timer (codex/rollout_usage_poll.go)
// and labelled source "rollout"; turn.completed stays as the end-of-turn
// source. quota carries codex's own rate_limits.primary alongside.
//
// 2.13.0 adds checkpoint and stream to turn_usage_observed_data.source.
// checkpoint is Copilot's stream-reported session-cumulative credit testimony:
// a resumed session's latest checkpoint replaces its earlier one in status;
// nano_aiu and premium_requests stay in the existing top-level Metrics slot.
// stream is Claude's cumulative stream-json snapshot; its final result frame
// remains a full turn_completed snapshot, so every turn_completed source has
// the same latest-wins meaning across seats.
const SchemaVersion = "2.13.0"

const DefaultLogDir = ".peerrobots/events"

// LegacyLogDir is read only when the canonical stream has no records.
const LegacyLogDir = ".agents/events"

// FallbackLogDir remains an alias for readers compiled against earlier source.
const FallbackLogDir = ".peerrobots/events"

// StreamFile is the JSONL file every producer on this fleet appends to.
const StreamFile = "events.jsonl"

// MaxLineBytes bounds one marshalled JSONL line. Oversized data is
// TRUNCATED WITH A MARKER, never dropped — see (*Writer).AppendWithParent.
const MaxLineBytes = 512 * 1024

// ReaderMaxLineBytes is every Scanner-backed reader's ceiling for this
// stream, derived from the writer's maximum rather than a copied
// reader-local policy. It is 4x MaxLineBytes (2 MiB today) on purpose:
// that is the capacity the readers already had, and lines written before
// the writer cap existed can exceed MaxLineBytes, so shrinking the readers
// to the writer's cap would silently truncate older streams.
const ReaderMaxLineBytes = 4 * MaxLineBytes

// EventType is the closed engagement_* family this package emits. Other
// v1/v2 event types are out of scope for this producer.
type EventType string

const (
	EngagementStarted  EventType = "engagement_started"
	EngagementCaptured EventType = "engagement_captured"
	EngagementFailed   EventType = "engagement_failed"
	// EngagementRetired records a retirement that preserved artifacts —
	// for example, a competing-hire loser the reaper archives. Its data
	// carries the bundle/tar paths and their sha256 digests, because the
	// registry row records only retire_reason/retired_at — without this
	// event a post-hoc harvest composing engagement-receipt.v1.json can
	// see the winner's response blob and nothing else, and the receipt
	// schema's bundle/tar artifact kinds are unreachable by construction.
	EngagementRetired EventType = "engagement_retired"
	// WorkflowLaunchEnriched records the Workflow runtime's deterministic
	// launch metadata after its matching PreToolUse boundary mint. It is not a
	// lifecycle terminus: Workflow PostToolUse returns async_launched before
	// the workflow spends its interior-agent budget.
	WorkflowLaunchEnriched EventType = "workflow_launch_enriched"
	// WorkflowTerminated gives workflow termination its own const and
	// schema branch rather than a raw EventType cast with no schema
	// branch and no const. The engagement read model now depends on this
	// type, so a raw cast at the one remaining emit site would be a
	// footgun once that dependency exists.
	WorkflowTerminated EventType = "workflow_terminated"
	// StallWarning is driver-stall telemetry (docs/streaming-
	// architecture.md:246-268).
	//
	// DEPRECATED: superseded by TelemetrySilent. Nothing in this tree
	// emits it any more, but the const, its schema branch and its
	// fixture all stay — archived logs full of stall_warning lines must
	// keep validating and keep decoding. Do not delete.
	StallWarning EventType = "stall_warning"
	// TelemetrySilent replaces StallWarning. The old name and payload
	// made three claims the emitter cannot support: that there was "no
	// output" (the truth is no output this decoder could read — a
	// schema change or one malformed line produces the same silence as a
	// hang), that the silence was a stall (a long tool call is
	// indistinguishable from a hung process from outside the pipe), and,
	// by shipping a ready-to-paste kill_command in the required set,
	// that the right response was to kill the process. This type carries
	// the observation and the two clocks that bound it — time since the
	// last decoded event and time since the last raw line on stdout —
	// and no verdict and no instruction. See provstream.checkStall.
	TelemetrySilent EventType = "telemetry_silent"
	// LeaseRenewed is lease-renewal-goroutine telemetry, emitted through
	// the same *Writer the launch transaction already constructed — no
	// new writer, no new sequence space.
	LeaseRenewed EventType = "lease_renewed"
	// LeaseStateChanged is lease-liveness-evaluation telemetry.
	LeaseStateChanged EventType = "lease_state_changed"
	// ToolUsePre and ToolUsePost are the driver-telemetry tool-call
	// boundary events. The schema's allOf branches (event.v2.json:176
	// tool_use_pre, :186 tool_use_post) already validate these shapes,
	// so using these consts instead of a raw EventType cast costs
	// nothing and gains that validation. No wire value changes.
	ToolUsePre EventType = "tool_use_pre"
	// See ToolUsePre.
	ToolUsePost EventType = "tool_use_post"
	// AgentResponse is the driver-telemetry agent-message event. Schema
	// branch at event.v2.json:166.
	//
	// DEPRECATED: superseded by AgentMessageObserved: this branch's
	// payload puts full provider prose into the durable control plane.
	// Nothing in this tree emits it any more, but the const, its schema
	// branch and its fixture all stay — archived logs (this repo's own
	// events.jsonl, plus older stream lines) must keep validating and
	// keep decoding. Do not delete.
	AgentResponse EventType = "agent_response"
	// AgentMessageObserved replaces AgentResponse. Prose leaves the
	// control plane: this type carries sequence (1-based message index
	// within the turn), bytes (byte length of the message text) and
	// sha256 (digest of that same text), plus an optional content_type —
	// never the text itself. The digest is corroboration, not a
	// retrieval key (mid-run digests can dangle by design, since blobs
	// are written at completion only); the message survives only in the
	// content-addressed blob, retrieved deliberately through `peer
	// result`. Timestamp rides the event's own required top-level
	// `timestamp` field — the payload deliberately omits a second one.
	// Schema branch at event.v2.json (2.6.0),
	// $defs/agent_message_observed_data, unevaluatedProperties:false so
	// prose cannot be quietly re-added.
	AgentMessageObserved EventType = "agent_message_observed"
	// EngagementParentFinished is a PARENT-only terminal event (schema
	// 2.7.0): a detached N-voice hire's parent row reaching idle (a
	// decided election) or error (a `peer hire kill`). Never emitted by
	// a voice — see SchemaVersion's 2.7.0 paragraph for why a voice's
	// own terminal write always stays on the existing
	// EngagementFailed/EngagementCaptured types instead.
	EngagementParentFinished EventType = "engagement_parent_finished"
	// TurnUsageObserved is a driver-telemetry per-turn usage snapshot. data
	// carries only `turn` (the 1-based turn counter) plus optional source and
	// quota — the usage counters themselves ride the event's own top-level
	// `metrics` field, never duplicated into data. See SchemaVersion's 2.11.0
	// through 2.13.0 paragraphs.
	TurnUsageObserved EventType = "turn_usage_observed"
)

// Event mirrors schemas/event.v2.json's full required set — not a subset —
// because a partial producer leaves every reader but the two Go consumers
// that compile-check against shared structs with only what's on disk.
type Event struct {
	SchemaVersion string `json:"schema_version"`
	EngagementID  string `json:"engagement_id,omitempty"`
	// DelegationID is the dlg_ handle of the delegation this engagement
	// belongs to (schema 2.9.0) — set once per Writer via
	// SetWriterDelegationID, not threaded through every Append* call.
	// Omitted, not empty-stringed, for a writer that never had one set
	// (every event type this package emits for engagements minted before
	// 2.9.0, plus archived logs).
	DelegationID string `json:"delegation_id,omitempty"`
	// ParentEngagementID is carried on engagement_started only, when the
	// registry row has one. Optional and omitted, not null, when there
	// is no parent — most engagements are roots. No producer in this
	// repo sets it yet (the harness mint always writes a root, per the
	// documented degradation for the unverified agent_id join — see
	// internal/peer/driver/harness/mint.go); the field exists so a
	// future producer that does resolve a parent has somewhere
	// schema-conformant to put it without a MAJOR bump
	// (event.v2.json's unevaluatedProperties:false makes a later
	// addition cost one).
	//
	// String, not *string: on the wire a nil pointer and "" are
	// indistinguishable under omitempty, and the schema forbids both
	// null (event.v2.json:39) and "" by pattern (:38), so the pointer
	// bought no expressible state. Every consumer already compared it
	// as a string. AppendWithParent's parameter stays *string — a
	// signature is not the struct — and appendEvent derefs.
	ParentEngagementID string `json:"parent_engagement_id,omitempty"`
	EventID            string `json:"event_id"`
	Timestamp          string `json:"timestamp"`
	SessionID          string `json:"session_id"`
	RunID              string `json:"run_id"`
	// WriterID identifies the appending Writer instance. Minted once per
	// NewWriter, always set by this package's Writer. (WriterID,
	// SequenceNumber) is the uniqueness key for this stream —
	// sequence_number alone is per-writer, not global.
	WriterID  string `json:"writer_id,omitempty"`
	EventType string `json:"event_type"`
	// TraceID is a schema property (event.v2.json:73) this package has
	// never stamped; carried for the read path.
	TraceID        string `json:"trace_id,omitempty"`
	SequenceNumber int    `json:"sequence_number"`
	// OriginalSequenceNumber is not a schema field — lib/merge-events.py
	// stamps it onto every event it renumbers (lib/merge-events.py:132,364)
	// so the pre-merge ordering survives the merge. Declared here (not in
	// schemas/event.v2.json) purely so a DisallowUnknownFields decode of
	// the real, merged .agents/events/events.jsonl stream does not reject
	// every merged event.
	OriginalSequenceNumber int    `json:"original_sequence_number,omitempty"`
	ProjectDir             string `json:"project_dir"`
	AgentID                string `json:"agent_id"`
	RoleID                 string `json:"role_id"`
	PersonaHash            string `json:"persona_hash"`
	HarnessSHA             string `json:"harness_sha"`
	HarnessGateGreen       bool   `json:"harness_gate_green"`
	// Source is not a schema property. Zero lines in the corpus carry it
	// today; kept as a deliberate compat read path for a format a
	// deleted writer once produced — see cmd/peer-tui/
	// strict_decode_test.go. Do not drop without checking that test.
	Source string `json:"source,omitempty"`
	// ParentIDs is a schema property (event.v2.json:103) this package
	// has never stamped; carried for the read path. The schema admits
	// two id shapes here, not one — usually a parent event_id (DAG
	// construction across parallel tool calls), but a hire-lineage
	// entry instead carries the prior parent's ENGAGEMENT id, so a
	// reader tailing only events.jsonl sees the same lineage
	// registry.Row.RedispatchOf already gives a registry reader. Tell
	// them apart by shape: an event_id is an unprefixed UUID (36 chars,
	// hyphenated hex — see newUUID below); an engagement_id always has
	// the literal "eng_" prefix followed by a 26-character lowercase
	// Crockford base32 ULID (internal/peer/idgen). The two formats never
	// collide.
	ParentIDs []string `json:"parent_ids,omitempty"`
	// Model is a schema property (event.v2.json:109-120) this package
	// has never stamped; carried for the read path.
	// DisallowUnknownFields applies recursively into ModelInfo.
	Model *ModelInfo `json:"model,omitempty"`
	// Metrics is the schema's top-level `metrics` slot
	// (event.v2.json:122), declared since early 2.x with a decoder-side
	// reader (this package's own DecodeEventStrict) and a TUI reader
	// (cmd/peer-tui/main.go) but no writer until 2.6.0 — the slot
	// shipped the whole time before anything wrote to it. Per-step
	// provider metrics only; per-turn usage stays at the envelope
	// (envelope.go's Availability enum). Never backfill an absent key
	// with 0, never strip a reported 0 — absent and zero are different
	// facts.
	Metrics map[string]interface{} `json:"metrics,omitempty"`
	Data    map[string]interface{} `json:"data"`
}

// ModelInfo contains model provider and name (event.v2.json $defs, carried
// on Event.Model).
type ModelInfo struct {
	Provider string `json:"provider,omitempty"`
	Name     string `json:"name,omitempty"`
	Version  string `json:"version,omitempty"`
}

// DecodeEventStrict decodes a single JSONL line into an Event, rejecting any
// field the Event struct does not recognize. json.Unmarshal silently drops
// unknown fields, so without this a v2-only event — engagement_id,
// parent_engagement_id, engagement_* payloads — would decode "successfully"
// while quietly missing the data that makes it a v2 event.
func DecodeEventStrict(line []byte) (Event, error) {
	var ev Event
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	err := dec.Decode(&ev)
	return ev, err
}

// EnvelopeRef mirrors event.v2.json $defs/envelope_ref.
type EnvelopeRef struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Writer appends events to <logDir>/events.jsonl, resolving logDir to an
// absolute path up front: a relative PEERROBOTS_LOG_DIR would otherwise
// resolve against whatever the calling process's cwd happens to be at
// append time, which can land hook-emitted events in an unexpected, nested
// directory tree. When logDir defaults (PEERROBOTS_LOG_DIR unset), that
// absolute path is anchored to the repository root rather than the ambient
// cwd — an explicit logDir still resolves against cwd, per NewWriter's doc
// comment. It also owns the monotonic sequence_number and a harness_sha
// resolved once at construction, matching claude-event-forwarder's
// contract (schemas/event.v2.json's harness_sha/harness_gate_green
// semantics).
type Writer struct {
	now             func() time.Time
	mu              sync.Mutex
	effectMu        sync.Mutex
	effectObservers map[string]*effectRegistration
	path            string
	seq             int
	writerID        string
	sessionID       string
	runID           string
	projectDir      string
	harnessSHA      string
	gateGreen       bool
	delegationID    string
}

// SetWriterDelegationID stamps every event this Writer appends from here on
// with the given dlg_ handle. A Writer instance is always scoped to one
// delegation's worth of engagements (one ask, one hire's parent plus its
// voices, one redispatch), so one call site per mint/resume path — not one
// per Append* call — is sufficient. Safe to call again with the same id.
func (w *Writer) SetWriterDelegationID(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.delegationID = id
}

// NewWriter prepares the one canonical event stream. Explicit log directories
// retain their caller-cwd interpretation; default state follows stateroot.
// Failure is explicit rather than silently splitting writes into another root.
func NewWriter(logDir, sessionID, runID string) (*Writer, error) {
	if logDir == "" || logDir == DefaultLogDir {
		logDir = stateroot.Path("events")
	}
	abs, err := filepath.Abs(logDir)
	if err != nil {
		return nil, fmt.Errorf("event: resolve log dir %q: %w", logDir, err)
	}
	if err := stateroot.MkdirAll(abs, 0o700); err != nil {
		return nil, fmt.Errorf("event: mkdir %s: %w", abs, err)
	}

	projectDir, err := os.Getwd()
	if err != nil {
		projectDir = abs
	}
	w := &Writer{
		path:       filepath.Join(abs, StreamFile),
		writerID:   newWriterID(),
		sessionID:  sessionID,
		runID:      runID,
		projectDir: projectDir,
		harnessSHA: resolveHarnessSHA(projectDir),
	}
	w.gateGreen = resolveGateGreen(projectDir, w.harnessSHA)
	return w, nil
}

func newWriterID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("w-%d-%x", os.Getpid(), b[:])
}

func resolveHarnessSHA(dir string) string {
	cmd := standin.Git(context.Background(), "-C", dir, "rev-parse", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

func resolveGateGreen(dir, harnessSHA string) bool {
	data, err := os.ReadFile(filepath.Join(dir, ".agents", "harness-gate.json"))
	if err != nil {
		return false
	}
	var gate struct {
		Green bool   `json:"green"`
		SHA   string `json:"sha"`
	}
	if err := json.Unmarshal(data, &gate); err != nil {
		return false
	}
	return gate.Green && gate.SHA == harnessSHA
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Append writes one engagement_* event. Callers building the data payload
// are responsible for matching the event_type's $defs shape
// (engagement_started_data / engagement_captured_data / engagement_failed_data).
func (w *Writer) Append(engagementID string, eventType EventType, agentID, roleID string, data map[string]interface{}) (*Event, error) {
	return w.appendEvent(engagementID, nil, nil, eventType, agentID, roleID, data, nil, "")
}

// AppendWithPersona preserves a caller's content fingerprint; an empty value
// keeps the label fallback used by events without a composed persona.
func (w *Writer) AppendWithPersona(engagementID string, eventType EventType, agentID, roleID, personaHash string, data map[string]interface{}) (*Event, error) {
	return w.appendEvent(engagementID, nil, nil, eventType, agentID, roleID, data, nil, personaHash)
}

// AppendWithParent is Append, plus a parentEngagementID carried on the
// event when non-nil (set on engagement_started only, and only when the
// row genuinely has one; nil for a root, which is the common case).
func (w *Writer) AppendWithParent(engagementID string, parentEngagementID *string, eventType EventType, agentID, roleID string, data map[string]interface{}) (*Event, error) {
	return w.appendEvent(engagementID, parentEngagementID, nil, eventType, agentID, roleID, data, nil, "")
}

// AppendWithParentIDs is Append plus a stamp on the schema's existing
// top-level `parent_ids` field: this package has carried ParentIDs on the
// read path since before this method existed (the field, the schema
// branch, and the decoder all pre-date it), but no writer in the tree had
// ever populated it. The redispatch engine is the first producer: it
// stamps the immediately-prior parent's engagement id here so a reader
// tailing only events.jsonl (no registry access) sees the same lineage
// registry.Row.RedispatchOf already gives a registry reader. parentIDs may
// be nil/empty — the common case for every event type this is not called
// for.
func (w *Writer) AppendWithParentIDs(engagementID string, parentIDs []string, eventType EventType, agentID, roleID string, data map[string]interface{}) (*Event, error) {
	return w.appendEvent(engagementID, nil, parentIDs, eventType, agentID, roleID, data, nil, "")
}

// AppendWithMetrics is Append plus the schema's top-level `metrics` slot.
// The one seam that reaches it is provstream.Emitter, whose sole live
// implementor is engage/ask.go's writerEmitter. metrics may be nil — the
// common case for event types that carry no per-step provider metrics.
func (w *Writer) AppendWithMetrics(engagementID string, eventType EventType, agentID, roleID string, data, metrics map[string]interface{}) (*Event, error) {
	return w.appendEvent(engagementID, nil, nil, eventType, agentID, roleID, data, metrics, "")
}

func (w *Writer) appendEvent(engagementID string, parentEngagementID *string, parentIDs []string, eventType EventType, agentID, roleID string, data, metrics map[string]interface{}, personaHash string) (*Event, error) {
	data = w.effectData(engagementID, eventType, data)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seq++
	var parentEngagementIDStr string
	if parentEngagementID != nil {
		parentEngagementIDStr = *parentEngagementID
	}
	if personaHash == "" {
		personaHash = labelPersonaHash(agentID, roleID)
	}
	clock := w.now
	if clock == nil {
		clock = time.Now
	}
	ev := &Event{
		SchemaVersion:      SchemaVersion,
		EngagementID:       engagementID,
		DelegationID:       w.delegationID,
		ParentEngagementID: parentEngagementIDStr,
		ParentIDs:          parentIDs,
		EventID:            newUUID(),
		Timestamp:          clock().UTC().Format(time.RFC3339Nano),
		SessionID:          w.sessionID,
		RunID:              w.runID,
		WriterID:           w.writerID,
		EventType:          string(eventType),
		SequenceNumber:     w.seq,
		ProjectDir:         w.projectDir,
		AgentID:            agentID,
		RoleID:             roleID,
		PersonaHash:        personaHash,
		HarnessSHA:         w.harnessSHA,
		HarnessGateGreen:   w.gateGreen,
		Metrics:            metrics,
		Data:               evidenceData(string(eventType), data),
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return nil, fmt.Errorf("event: marshal: %w", err)
	}
	if len(line) > MaxLineBytes {
		originalBytes := 0
		if dataBytes, derr := json.Marshal(ev.Data); derr == nil {
			originalBytes = len(dataBytes)
		}
		hadEffect := ev.Data["effect_observation"] != nil
		ev.Data = map[string]interface{}{
			"truncated":                 true,
			"original_bytes":            originalBytes,
			"truncated_from":            string(eventType),
			"closed_set_miss_counts":    missCounts(ev.Data),
			"closed_set_miss_keys_lost": true,
			"closed_set_invalid":        ev.Data["closed_set_invalid"],
		}
		if hadEffect {
			ev.Data["effect_observation"] = map[string]interface{}{"availability": "unavailable", "observed_at": ev.Timestamp}
		}
		line, err = json.Marshal(ev)
		if err != nil {
			return nil, fmt.Errorf("event: marshal truncated: %w", err)
		}
	}
	line = append(line, '\n')
	if err := stateroot.RefuseLinks(w.path); err != nil {
		return nil, fmt.Errorf("event: %w", err)
	}
	f, err := os.OpenFile(w.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("event: open %s: %w", w.path, err)
	}
	defer f.Close()
	if err := stateroot.Tighten(w.path); err != nil {
		return nil, fmt.Errorf("event: restrict %s: %w", w.path, err)
	}
	// Single-Write invariant: never split this into f.Write(json) +
	// f.Write("\n"), and never introduce a bufio.Writer here. A single
	// os.File.Write of an O_APPEND-opened regular file is atomic with
	// respect to other appenders on darwin/APFS up to at least 1 MiB
	// (measured, 8 concurrent processes, zero torn lines — see
	// MaxLineBytes doc). NOT measured: other filesystems/platforms, or a
	// ceiling above 1 MiB. writeLine below still guards the one torn-line
	// path that IS reachable here: a short write on error.
	failpoint.Hit(failpoint.EventsAppendBeforeWrite)
	if err := writeLine(f, line); err != nil {
		return nil, fmt.Errorf("event: append %s: %w", w.path, err)
	}
	failpoint.Hit(failpoint.EventsAppendAfterWrite)
	return ev, nil
}

// writeLine appends line to f, terminating the reachable torn-line path:
// os.File.Write can return after a short write on error (the ENOSPC path
// is the one substantiated from Go's fd_unix.go write loop), leaving a
// newline-less partial record that the next append glues onto.
// Best-effort append a lone '\n' so a bad append is framed as one bad
// line, not a silent prefix. Factored to take an io.Writer so it can be
// exercised directly against a short-writing fake without a real
// filesystem fault (see writer_concurrency_test.go).
func writeLine(f io.Writer, line []byte) error {
	n, err := f.Write(line)
	if err != nil {
		if n > 0 && n < len(line) {
			_, _ = f.Write([]byte("\n"))
		}
		return err
	}
	return nil
}

// labelPersonaHash produces the label-hash form event.v2.json's persona_hash
// description permits for events with no single composed persona: "an
// opaque stable identifier, not a content fingerprint" for
// schema_version >= 1.3.0 callers with nothing to compose against.
func labelPersonaHash(agentID, roleID string) string {
	h := fnv64a(agentID + ":" + roleID)
	return fmt.Sprintf("p_%016x", h)
}

// fnv64a is a tiny, dependency-free stable hash — this is a label, not a
// security boundary, so FNV is more than sufficient and keeps this package
// import-light.
func fnv64a(s string) uint64 {
	var h uint64 = 0xcbf29ce484222325
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 0x100000001b3
	}
	return h
}

// ResolveStreamPath prefers a nonempty canonical stream and otherwise reads
// existing legacy history without moving or appending to it. Explicit log dirs
// bypass migration lookup and preserve the caller's chosen location.
func ResolveStreamPath(logDir string) string {
	if logDir != "" && logDir != DefaultLogDir {
		return filepath.Join(logDir, StreamFile)
	}
	def := filepath.Join(stateroot.Path("events"), StreamFile)
	if info, err := os.Stat(def); err == nil && info.Size() > 0 {
		return def
	}
	legacy := filepath.Join(reporoot.Resolve(), LegacyLogDir, StreamFile)
	if info, err := os.Stat(legacy); err == nil && info.Size() > 0 {
		return legacy
	}
	return def
}
