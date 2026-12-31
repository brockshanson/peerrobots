// Package status implements the read-only `peer status` assembler. Query
// never calls registry.Save, never appends an event, and never writes a
// lease — "inspecting never perturbs" is the package's invariant,
// mirroring internal/peer/ledger's query/format split. cmd/peer/status_cmd.go
// holds only argument parsing and exit codes.
package status

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

const recentCallLimit = 5

const warningLimit = 5

const DefaultFirstOutputDeadline = 5 * time.Minute

var observeChangedPathsGit = changedPathsAgainstBaseContext

const AttentionNoSeatOutput = "no_seat_output"

// ResolveFirstOutputDeadline reads PEER_FIRST_OUTPUT_DEADLINE as a Go
// duration. Zero disables the observation; invalid or negative values fall
// back to the five-minute default so a typo cannot silently disable it.
func ResolveFirstOutputDeadline(getenv func(string) string) time.Duration {
	if getenv == nil {
		return DefaultFirstOutputDeadline
	}
	raw := getenv("PEER_FIRST_OUTPUT_DEADLINE")
	if raw == "" {
		return DefaultFirstOutputDeadline
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return DefaultFirstOutputDeadline
	}
	return d
}

const (
	repeatedToolTargetWindow  = 5
	repeatedToolTargetMinimum = 3
)

// ToolCall is one observed tool invocation, reduced to admitted fields.
// Every string here has come through an admit* function in boundary.go:
// Name is sanitized (charset + 64-byte cap), the timestamps are re-emitted
// canonical UTC, and Outcome is a numeric exit class this package chooses.
// Nothing provider-authored crosses verbatim — in particular there is no
// field for tool_input, output, or the output preview, and adding one
// would reopen the exact prompt-injection surface this boundary closes.
type ToolCall struct {
	Name        string
	StartedAt   string
	CompletedAt string

	// DurationSeconds preserves the legacy whole-second field; milliseconds
	// carry sub-second resolution. DurationKnown is false whenever
	// either end of the pair was missing or unparseable. A synthesized zero
	// would read as "instant" — the same fabrication codex's telemetry
	// mapper already refuses when it omits latency on a pre-less post
	// (codex/telemetry.go:136-141).
	DurationSeconds      int
	DurationMilliseconds int64
	CommandBinary        string
	ArgumentCount        *int
	DurationKnown        bool

	// TargetPath is a tool-reported path, canonicalized and proven to
	// resolve inside the engagement's own worktree (admitTargetPath).
	// Empty when no path was reported, or it could not be proven in-tree
	// — the raw candidate is never the fallback value here.
	TargetPath string

	// Outcome is a verified numeric exit class, or unobserved.
	Outcome string
}

type observedCall struct {
	ToolCall
	rawTargetPath    string
	hasRawTargetPath bool
}

// RunningUsage is the admitted projection of Event.Metrics' token and credit
// fields across an engagement's log: the LATEST reading per turn (codex's
// rollout and Claude stream polls are cumulative-per-turn snapshots — "latest
// wins", never summed within a turn), summed ACROSS turns, plus any
// non-turn-grouped reading (gemini's own per-step deltas) added directly.
// Copilot checkpoints are session-cumulative across --resume, so only their
// latest reading is retained across turns. Unreported counters remain absent;
// checkpoints select the greatest (turn, timestamp). Reused as the JSON wire
// type, matching the HireAdmission precedent.
type RunningUsage struct {
	TokensIn         int64  `json:"tokens_in"`
	TokensOut        int64  `json:"tokens_out"`
	ThinkingTokens   int64  `json:"thinking_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens *int64 `json:"cache_write_tokens,omitempty"`
	NanoAIU          *int64 `json:"nano_aiu,omitempty"`
	PremiumRequests  *int64 `json:"premium_requests,omitempty"`
	// Source/AsOf describe the MOST RECENT contributing reading, not the
	// sum above — absent when every contribution came from a seat with
	// no source concept (gemini's per-step Metrics have none).
	Source string      `json:"source,omitempty"`
	AsOf   string      `json:"as_of,omitempty"`
	Quota  *UsageQuota `json:"quota,omitempty"`

	tokensInSet        bool
	tokensOutSet       bool
	thinkingTokensSet  bool
	cacheReadTokensSet bool
}

// UsageQuota is codex's own rate_limits.primary, carried alongside a rollout-sourced reading.
type UsageQuota struct {
	UsedPercent   *float64 `json:"used_percent,omitempty"`
	WindowMinutes *int64   `json:"window_minutes,omitempty"`
	ResetsAt      *int64   `json:"resets_at,omitempty"`
}

type usageAccumulator struct {
	seen           bool
	perTurn        map[int]usageTurnReading
	other          RunningUsage
	checkpoint     *RunningUsage
	checkpointTurn int
	checkpointAsOf string
	lastSource     string
	lastAsOf       string
	lastQuota      *UsageQuota
}

type usageTurnReading struct {
	usage  RunningUsage
	asOf   string
	source string
}

func (u *usageAccumulator) absorbTurn(turn int, m usageMetrics, source, asOf string, quota *UsageQuota) {
	r := runningUsageFor(m)
	if source == "checkpoint" {
		if !u.checkpointIsNewer(turn, asOf) {
			return
		}
		u.checkpoint = &r
		u.checkpointTurn = turn
		u.checkpointAsOf = asOf
		u.seen = true
		u.lastSource = source
		u.lastAsOf = asOf
		if quota != nil {
			u.lastQuota = quota
		}
		return
	}
	if u.perTurn == nil {
		u.perTurn = map[int]usageTurnReading{}
	}
	if u.perTurnIsNewer(turn, source, asOf) {
		u.perTurn[turn] = usageTurnReading{usage: r, asOf: asOf, source: source}
	}
	u.seen = true
	u.recordMetadata(source, asOf, quota)
}

func (u *usageAccumulator) perTurnIsNewer(turn int, source, asOf string) bool {
	prior, ok := u.perTurn[turn]
	if !ok {
		return true
	}
	switch compareTimestamps(asOf, prior.asOf) {
	case 1:
		return true
	case -1:
		return false
	}
	return source == "turn_completed" && prior.source != "turn_completed"
}

func (u *usageAccumulator) checkpointIsNewer(turn int, asOf string) bool {
	if u.checkpoint == nil {
		return true
	}
	if turn != u.checkpointTurn {
		return turn > u.checkpointTurn
	}
	return compareTimestamps(asOf, u.checkpointAsOf) > 0
}

func (u *usageAccumulator) recordMetadata(source, asOf string, quota *UsageQuota) {
	if u.lastAsOf != "" && compareTimestamps(asOf, u.lastAsOf) < 0 {
		return
	}
	u.lastSource = source
	u.lastAsOf = asOf
	if quota != nil {
		u.lastQuota = quota
	}
}

func runningUsageFor(m usageMetrics) RunningUsage {
	var r RunningUsage
	if m.TokensIn != nil {
		r.TokensIn = *m.TokensIn
		r.tokensInSet = true
	}
	if m.TokensOut != nil {
		r.TokensOut = *m.TokensOut
		r.tokensOutSet = true
	}
	if m.ThinkingTokens != nil {
		r.ThinkingTokens = *m.ThinkingTokens
		r.thinkingTokensSet = true
	}
	if m.CacheReadTokens != nil {
		r.CacheReadTokens = *m.CacheReadTokens
		r.cacheReadTokensSet = true
	}
	if m.CacheWriteTokens != nil {
		r.CacheWriteTokens = int64ptr(*m.CacheWriteTokens)
	}
	if m.NanoAIU != nil {
		r.NanoAIU = int64ptr(*m.NanoAIU)
	}
	if m.PremiumRequests != nil {
		r.PremiumRequests = int64ptr(*m.PremiumRequests)
	}
	return r
}

func (u *usageAccumulator) absorbOther(m usageMetrics) {
	if m.TokensIn == nil && m.TokensOut == nil && m.ThinkingTokens == nil && m.CacheReadTokens == nil && m.CacheWriteTokens == nil && m.NanoAIU == nil && m.PremiumRequests == nil {
		return
	}
	u.seen = true
	if m.TokensIn != nil {
		u.other.TokensIn += *m.TokensIn
		u.other.tokensInSet = true
	}
	if m.TokensOut != nil {
		u.other.TokensOut += *m.TokensOut
		u.other.tokensOutSet = true
	}
	if m.ThinkingTokens != nil {
		u.other.ThinkingTokens += *m.ThinkingTokens
		u.other.thinkingTokensSet = true
	}
	if m.CacheReadTokens != nil {
		u.other.CacheReadTokens += *m.CacheReadTokens
		u.other.cacheReadTokensSet = true
	}
	if m.CacheWriteTokens != nil {
		addCounter(&u.other.CacheWriteTokens, *m.CacheWriteTokens)
	}
	if m.NanoAIU != nil {
		addCounter(&u.other.NanoAIU, *m.NanoAIU)
	}
	if m.PremiumRequests != nil {
		addCounter(&u.other.PremiumRequests, *m.PremiumRequests)
	}
}

func (u *usageAccumulator) total() RunningUsage {
	out := cloneRunningUsage(u.other)
	for _, v := range u.perTurn {
		addRunningUsage(&out, v.usage)
	}
	if u.checkpoint != nil {
		addRunningUsage(&out, *u.checkpoint)
	}
	out.Source = u.lastSource
	out.AsOf = u.lastAsOf
	out.Quota = u.lastQuota
	return out
}

func int64ptr(value int64) *int64 { return &value }

func cloneRunningUsage(src RunningUsage) RunningUsage {
	out := src
	if src.CacheWriteTokens != nil {
		out.CacheWriteTokens = int64ptr(*src.CacheWriteTokens)
	}
	if src.NanoAIU != nil {
		out.NanoAIU = int64ptr(*src.NanoAIU)
	}
	if src.PremiumRequests != nil {
		out.PremiumRequests = int64ptr(*src.PremiumRequests)
	}
	return out
}

func addCounter(dst **int64, value int64) {
	if *dst == nil {
		*dst = int64ptr(0)
	}
	**dst += value
}

func addRunningUsage(dst *RunningUsage, src RunningUsage) {
	dst.TokensIn += src.TokensIn
	dst.TokensOut += src.TokensOut
	dst.ThinkingTokens += src.ThinkingTokens
	dst.CacheReadTokens += src.CacheReadTokens
	dst.tokensInSet = dst.tokensInSet || src.tokensInSet
	dst.tokensOutSet = dst.tokensOutSet || src.tokensOutSet
	dst.thinkingTokensSet = dst.thinkingTokensSet || src.thinkingTokensSet
	dst.cacheReadTokensSet = dst.cacheReadTokensSet || src.cacheReadTokensSet
	if src.CacheWriteTokens != nil {
		addCounter(&dst.CacheWriteTokens, *src.CacheWriteTokens)
	}
	if src.NanoAIU != nil {
		addCounter(&dst.NanoAIU, *src.NanoAIU)
	}
	if src.PremiumRequests != nil {
		addCounter(&dst.PremiumRequests, *src.PremiumRequests)
	}
}

// Warning is one telemetry-silence observation, reduced to its enum plus
// a timestamp. The event's prose `message` field does not cross: it is a
// formatted string, and a formatted string is the shape a prompt
// injection takes.
type Warning struct {
	EventType   string
	Observation string
	At          string
}

// ToolTargetObservation is an observation derived by this reducer. Evidence
// is deliberately generated here instead of retaining a tool name or target
// path from the event log: a status reader needs the recurrence count, not a
// provider-authored path in its context.
type ToolTargetObservation struct {
	Evidence string
}

// Snapshot is one engagement's assembled status, in SBAR order: situation
// (what this engagement is), background (what has been observed),
// assessment (what that adds up to), recommendation (what, if anything,
// the observations support doing).
//
// ONE projection, not a Row plus a digest — a second projection over the
// same events is a second boundary to keep honest. Snapshot holds only
// flat scalars and slices of admitted structs: no *registry.Row, no
// *supervisor.Lease. Embedding a pointer to a struct that grows a field
// elsewhere is how an unreviewed field reaches agent context without
// anyone editing this package.
//
// The snapshot is DERIVED, NEVER STORED. Nothing here is written back to
// disk; a written snapshot fails cmd/peer/status_cmd_test.go's
// TestStatusIsReadOnly, which is the intended enforcement.
type Snapshot struct {
	// LastActivityAt is the timestamp of the most recent tool event,
	// agent_message_observed, or growing turn/step token usage reading.
	// Lease renewals alone do not advance it.
	LastActivityAt     string
	EffectAvailability string
	EffectObservedAt   string
	LastEffectAt       string
	EffectAdded        int
	EffectDeleted      int
	EffectKnown        bool
	// EffectBasis is "head" or "base" — see effectObservation's doc comment
	// (effect.go). Empty whenever !EffectKnown.
	EffectBasis string

	// ChangedPaths is the known changed-file set for a hire worktree, compared
	// with the immutable BaseCommit recorded at mint. Nil means status could
	// not make a bounded, read-only Git observation; a non-nil empty slice is
	// the distinct observation that the worktree has no changed paths.
	ChangedPaths  []ChangedPath
	HireAdmission *HireAdmission

	pathObservationNotApplicable bool

	// --- Situation: the registry row, copied field by field. ---
	EngagementID string
	DelegationID string
	Name         string
	Verb         string
	Seat         string
	DriverTier   string
	State        registry.State
	Turns        int
	CreatedAt    string
	RetireReason string
	FinishedAt   time.Time

	// Admission is copied from the immutable ask-plan grant as a narrow,
	// output-specific projection. Nil means this was a singleton ask (or a
	// historical row without ask-plan admission), so JSON omits the key rather
	// than claiming an empty admission object.
	Admission *Admission

	// Harvested / HarvestedAt carry the acknowledgement: whether a human
	// has said "I am done with this row", and when. Both are copied from
	// registry.Row.HarvestedAt in one place, in
	// the same Present/value shape as LeasePresent/Lease* and
	// ElapsedKnown/ElapsedSeconds, so no consumer has to decide whether an
	// empty timestamp means "not acknowledged" or "acknowledged, time
	// unknown".
	//
	// This is a REGISTRY fact, not a log-derived one: it comes off the row
	// via registry.Load, never out of an event's data object, so it needs
	// no admit* function. It is nevertheless pinned in boundary_test's
	// Snapshot inventory, because the inventory's job is to make every
	// field's arrival a decision somebody made here.
	Harvested   bool
	HarvestedAt string

	// LeaseState is always populated — supervisor.Evaluate never errors,
	// it derives unknown-liveness from an absent lease (ladder rung 3).
	LeaseState supervisor.LeaseState

	// LeasePresent is false when no sidecar exists (pre-lease window,
	// tier-2 row, or a terminal row whose lease was released). The Lease*
	// fields below are zero in that case.
	LeasePresent      bool
	LeasePID          int
	LeaseHost         string
	LeaseRenewedAt    string
	LeaseExpiresAt    string
	LeaseRenewalCount int

	// --- Third clock: the provider CHILD process, as opposed to LeasePID
	// above, which is peer's own (schemas/lease.v1.json's `pid` field
	// description). Populated straight off the lease (like LeasePID)
	// whenever the lease carries a recorded provider pid — regardless of
	// host, so ProviderPid and ProviderChildSeenAt answer "what did peer
	// last record", the same kind of fact LeaseRenewedAt answers.
	//
	// ProviderChildKnown / ProviderChildPresent are the QUERY-TIME probe
	// (distinct from the renewal-time stamp ProviderChildSeenAt already
	// carries): Known is false whenever the probe could not be trusted —
	// no provider pid recorded, or lease.Host != the reading host
	// (comparability is host identity, a cross-host pid cannot be probed
	// at all) — and Present is only meaningful when Known is true. This
	// is evidence only: nothing here computes a verdict — see
	// deriveAssessment/deriveRecommendation, which get no new clause from
	// this field.
	ProviderPid          *int
	ProviderStartedAt    string
	ProviderChildSeenAt  string
	ProviderChildKnown   bool
	ProviderChildPresent bool
	FirstOutputAt        string

	// AttentionReason is a closed, peer-authored reason for a condition a
	// watcher should surface. AttentionElapsedSeconds is derived from the
	// stable provider start time and is meaningful only when the reason is
	// present.
	AttentionReason         string
	AttentionElapsedSeconds int

	// LastEventType / LastEventAt are the most recent event.v2.json line
	// this engagement_id appears in, of ANY type — a type-agnostic last
	// event query. Empty when no event was found. They cross the
	// trusted-reducer boundary in boundary.go: an
	// event_type outside the known discriminator set, or a timestamp that
	// is not RFC3339, is replaced by the Unadmitted constant and counted
	// into Report.EventFieldsRejected. Never assign to these from a raw
	// event line.
	LastEventType string
	LastEventAt   string

	// DecodedEventCount is how many log lines named this engagement and
	// parsed. It is a count of what the reducer SAW, not a claim about what
	// the run did.
	DecodedEventCount int

	// ElapsedSeconds is wall time from CreatedAt to Options.Now for active
	// rows, or frozen at the engagement's terminal/last-event timestamp for
	// terminal rows (unknown if no valid end >= CreatedAt exists).
	ElapsedSeconds int
	ElapsedKnown   bool

	// SecondsSinceLastEvent is the decode-silence clock — the same quantity
	// telemetry_silent reports from inside the driver, recomputed here from
	// the log so it is available to a status read taken after the driver
	// exited.
	SecondsSinceLastEvent      int
	SecondsSinceLastEventKnown bool

	// ActiveTool is the most recently started tool call with no matching
	// tool_use_post. ActiveToolPresent distinguishes "no call in flight"
	// from a zero-valued call.
	ActiveTool        ToolCall
	ActiveToolPresent bool

	// RecentCalls is the last recentCallLimit calls, oldest first. For
	// active rows it contains completed calls; for terminal rows it merges
	// completed and unfinished calls ordered by start time (StartedAt,
	// falling back to CompletedAt), keeping the newest recentCallLimit.
	RecentCalls []ToolCall

	// RunningUsage is the cumulative sum of every admitted event's
	// top-level Metrics token and credit counters for this engagement —
	// codex's turn_usage_observed and gemini's existing per-step
	// tool_use_post/agent_message_observed Metrics alike, so one
	// reducer covers both seats with no provider-specific branch here.
	// Nil until at least one admitted event carried a usable counter: the
	// seat's own running testimony, never backfilled, never a final
	// bill — see envelope.Usage's "reported" label for the same
	// disclosure at the end-of-run altitude.
	RunningUsage *RunningUsage

	// Warnings is the last warningLimit silence observations.
	Warnings []Warning

	// RepeatedToolTargets holds the current exact-match recurrence observation.
	// It is deliberately separate from Warnings: this is a local reduction over
	// decoded tool calls, not a telemetry event emitted by a driver.
	RepeatedToolTargets []ToolTargetObservation

	// Cursor is an opaque delta token: the log line ordinal of the last
	// line this engagement appeared on. Feeding it back as
	// Options.SinceCursor makes the next read report NewSinceCursor — how
	// many of this engagement's events are new — so a polling agent can
	// tell "nothing has changed" from "I looked again" without diffing
	// prose. The event log is append-only, so a line ordinal is stable;
	// it is deliberately opaque (a decimal string, not a documented int)
	// so its representation stays this package's business.
	Cursor         string
	NewSinceCursor int
	CursorApplied  bool

	// Assessment is a sentence assembled from the observations above, or
	// empty when the observations support none. It never contains
	// provider-authored text: every clause is written here and filled from
	// admitted enums and integers.
	Assessment string

	// Recommendation is ABSENT (empty) unless a specific observation
	// supports one — see deriveRecommendation. This absence is the whole
	// point of the field: a hardcoded default recommendation would pass
	// every test that checks the field exists, and a default
	// recommendation is precisely the "verdict where only an observation
	// exists" defect this field exists to avoid.
	Recommendation string

	// Disposition is which pile this row belongs in — the one
	// classification `peer status` and `peer-tui` share, so the two
	// interfaces cannot drift into separate vocabularies for the same
	// question. See disposition.go for the precedence and for why it is a
	// projection rather than a verdict. Always populated; there is no
	// zero/unknown value, because a row we know little about is exactly
	// what DispositionStale is for.
	Disposition Disposition

	// Lifecycle carries what the engagement/lease/workflow event types say
	// about this row — the cockpit's actual signal, folded here rather
	// than left unhandled.
	Lifecycle Lifecycle

	// HireParent is non-nil only when this row's FenceBasis is
	// fence.BasisNoInvocation — a detached `--voices N>1` hire's PARENT
	// row. See hire_parent.go.
	HireParent *HireParent

	// Timing is the current turn's observed provider times, when it started.
	Timing *registry.TurnTiming

	// Panel is non-nil only on an ask panel's parent row.
	Panel *Panel

	// FailureReason distinguishes a whole run failing from one voice failing.
	FailureReason string

	// Judge is non-nil only for a finished `peer judge` run.
	Judge *JudgeState

	// Outcome is non-nil only for a terminal, successful hire voice row
	// (verb hire, state idle) with a workdir — see hire_outcome.go.
	Outcome *Outcome
}

// Lifecycle is the Family A engagement/lease/workflow projection.
//
// Every timestamp here has crossed boundary.go the same way LastEventAt
// does: an unparseable one is Unadmitted, never a zero time silently
// rendered as an epoch. Counts are of what the reducer SAW in the log, not
// claims about what the run did — a rotated-away prefix means a low count,
// not a short run.
type Lifecycle struct {
	// StartedAt / CapturedAt are the first engagement_started and the last
	// engagement_captured observed for this engagement. Started is FIRST
	// because a resumed engagement legitimately starts more than once and
	// the original start is the interesting one; Captured is LAST because
	// the most recent capture is the current result.
	StartedAt  string
	CapturedAt string

	// FailedAt is the last engagement_failed observed, and FailurePresent
	// distinguishes "no failure seen" from a zero-valued timestamp. A
	// failure event does NOT by itself make the row terminal — the
	// registry owns state — but it does carry the row into the attention
	// pile via deriveDisposition.
	FailedAt       string
	FailurePresent bool

	// LeaseRenewals counts lease_renewed events. It is the cheapest
	// available evidence that a renewal goroutine was alive and doing its
	// job, which is exactly what the suspect/abandoned rungs cannot tell
	// you after the fact.
	LeaseRenewals int

	// LastLeaseStateAt is the timestamp of the most recent
	// lease_state_changed. The state itself is deliberately NOT copied
	// here: supervisor.Evaluate is the authority on current lease state
	// (Snapshot.LeaseState), and a second, log-derived copy that could
	// disagree with it is the drift this bead closes, not a convenience.
	LastLeaseStateAt string

	// WorkflowTerminatedAt is the last workflow_terminated observed, with
	// WorkflowTerminated distinguishing absence from a zero value.
	WorkflowTerminatedAt string
	WorkflowTerminated   bool

	// WorkflowEnrichedAt is the last workflow_launch_enriched observed —
	// the Workflow runtime's deterministic launch record.
	WorkflowEnrichedAt string
}

// Report is what Query returns.
type Report struct {
	Wait      *resultjson.WaitOutcome
	Snapshots []Snapshot
	// PathOverlaps names paths touched by at least two active or captured hire
	// rows in this response. It is derived from Snapshot.ChangedPaths after all
	// rows have been reduced, rather than during a row's Git observation, so a
	// row cannot silently decide its own comparison set.
	PathOverlaps []PathOverlap
	// PathOverlapsIncomplete is true when at least one active/captured hire
	// could not yield a bounded changed-path observation. The wire exposes its
	// inverse, path_overlaps_complete, so [] is never mistaken for a complete
	// negative result.
	PathOverlapsIncomplete bool
	// TotalRows and NextCursor are set only by Page (a bounded --limit read).
	TotalRows  *int
	NextCursor string
	// EventParseErrors counts unparseable lines and stream failures while
	// scanning the event log (salvage principle 3: never a silent drop). Zero when the
	// event log is absent, empty, or fully parseable.
	EventParseErrors int
	// EventLogMissing is true when no event log could be found at all —
	// distinct from "found but empty/unparseable", so a caller can tell
	// "no recency data available" from "no events yet". The snapshot still
	// populates from the registry and lease: a missing log degrades the
	// digest, it never fails the read (salvage principle 5 — a cheap read
	// still works when the log is gone).
	EventLogMissing bool
	// EventFieldsRejected counts event fields that failed admission at the
	// trusted-reducer boundary (boundary.go) and were replaced by the
	// Unadmitted constant, or sanitized. This is what makes the boundary
	// observable rather than merely asserted: a boundary nothing observes
	// is a default with a bypass.
	EventFieldsRejected int

	// HiddenIdle and HiddenRetired count rows the default listing withheld
	// by its documented filter. The human view stays quiet about them;
	// the JSON object reports them, because a model reading "rows: []"
	// after a finished ask cannot otherwise tell an empty pile from a
	// filtered one.
	HiddenIdle    int
	HiddenRetired int
	// StateFresh is true when a listing read found no engagements at all,
	// so event_log_missing means "nothing has run yet", not a fault.
	StateFresh bool

	// HarvestedHidden counts rows this read suppressed BECAUSE THEY WERE
	// ACKNOWLEDGED and for no other reason — an errored row somebody
	// acked. Idle and retired rows are not counted: they were already
	// hidden by the documented default before the ack existed, and
	// reporting them would put a number on every read that never changes.
	//
	// It exists so the suppression is observable rather than silent. The
	// pile emptying is this feature's entire payoff, but "the pile is
	// empty because there is nothing in it" and "the pile is empty because
	// I acked eleven rows I did not read" are different facts, and a
	// too-broad `peer ack --all` is only recoverable (`peer ack --undo`)
	// by somebody who can tell that it happened. Zero on every read of a
	// registry nobody has acked. Always populated, including on an
	// Unchanged response.
	HarvestedHidden int

	// StatusVersion is this response's projection revision — an opaque
	// equality token over the material content of every snapshot
	// (version.go). It is populated on EVERY report, including the
	// unchanged one, so a caller always leaves with a token to poll on
	// next.
	StatusVersion string

	// Freshness rides on every response, changed or not: an unchanged
	// response with no rows must still answer "how stale is this and
	// when should I look again" without a second call.
	Freshness Freshness

	// Unchanged is true only when Options.IfVersion was supplied and
	// matched StatusVersion. Snapshots is then empty BY SUPPRESSION, not
	// because nothing was found — the distinction matters, which is why
	// this is a field and not something a caller infers from an empty
	// slice.
	Unchanged bool
}

// Options configures one Query call.
type Options struct {
	// Optional read-only I/O adapters let a stricter transport preserve this
	// canonical reducer while containing filesystem reads to configured roots.
	LoadRow      func(root, id string) (*registry.Row, error)
	LoadLease    func(dir, id string) (*supervisor.Lease, error)
	LoadEnvelope func(root, id string) (*envelope.Envelope, error)
	// ChangedPaths reads the paths changed in one hire worktree against its
	// immutable base commit. Nil uses the bounded, read-only Git observer.
	// An observation error degrades only that row's ChangedPaths to unknown;
	// status still reports registry and event-log state.
	ChangedPaths func(workdir, baseCommit string) ([]string, error)
	// SkipChangedPaths avoids Git observation for render modes that never show
	// paths (the reconcile/session-hook control lines). It leaves no claim that
	// their suppressed report contains a complete overlap comparison.
	SkipChangedPaths bool

	RegistryRoot string
	LeaseDir     string
	LogDir       string

	// EnvelopeRoot is where has_output reads a voice's envelope existence
	// from. Default ".peerrobots/envelopes", the same literal
	// engage.HireOptions/AskOptions default — see hireParentEnvelopeRoot
	// in hire_parent.go.
	EnvelopeRoot string
	// BlobRoot is where a judge's saved answer is read for its verdict.
	// Default ".peerrobots/blobs".
	BlobRoot string

	// EngagementID, when set, restricts the report to exactly that
	// engagement. ErrNotFound is returned if no row exists for it.
	EngagementID string

	// IncludeTerminal includes idle/error/retired rows. Default false:
	// the no-flag view is "what's non-terminal right now", matching
	// `peer status`'s (no id, no --all) shape.
	IncludeTerminal bool

	// FinishedSince keeps idle, unacknowledged rows whose last turn ended at or
	// after it in the default view. Zero hides every idle row.
	FinishedSince time.Time

	// SinceCursor is a Cursor value from an earlier Snapshot. When set and
	// parseable, each snapshot reports NewSinceCursor and sets
	// CursorApplied. An unparseable cursor is ignored rather than an error:
	// status is a cheap read, and a caller holding a stale token should get
	// a full snapshot, not a failure.
	SinceCursor string

	// IfVersion is a StatusVersion from an earlier Report. When it matches
	// this read's StatusVersion, the report comes back with Unchanged set
	// and Snapshots suppressed — the near-free "nothing material changed"
	// answer. A stale, unrecognised, or garbage token simply does not
	// match, so it degrades to the full snapshot; it is never an error.
	// That degradation IS the feature: a missed notification, a
	// restarted session, or an expired token must all be recoverable
	// with one `peer status` call.
	//
	// Note that the read is not cheaper for having supplied it. The scan
	// is O(the whole event log) either way; what --if-version saves is
	// the caller's CONTEXT, which is the scarce resource here, not this
	// process's IO.
	IfVersion string

	// FirstOutputDeadline overrides the environment/default resolution. A
	// pointer is required because zero is the documented disabled value.
	FirstOutputDeadline *time.Duration

	// Now / Probe / Host override Evaluate's inputs — same injection seam
	// as internal/peer/supervisor, so status_test.go can drive the ladder
	// deterministically. Defaults: time.Now, supervisor.DefaultPidProbe,
	// os.Hostname().
	Now   func() time.Time
	Probe supervisor.PidProbe
	Host  string
}

// ErrNotFound is returned when Options.EngagementID names a row that does
// not exist.
type ErrNotFound struct{ EngagementID string }

func (e *ErrNotFound) Error() string {
	return "status: no engagement " + e.EngagementID
}

func (opts *Options) setReadDefaults() {
	if opts.RegistryRoot == "" {
		opts.RegistryRoot = stateroot.Path("registry")
	}
	if opts.LeaseDir == "" {
		opts.LeaseDir = opts.RegistryRoot
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Probe == nil {
		opts.Probe = supervisor.DefaultPidProbe
	}
	if opts.Host == "" {
		h, err := os.Hostname()
		if err != nil {
			h = "unknown"
		}
		opts.Host = h
	}
}

// Query assembles a Report. It is READ-ONLY: it calls registry.Load and
// os.ReadFile only, never registry.Save, never event.Writer.Append, never
// a lease write. cmd/peer/status_cmd_test.go's TestStatusIsReadOnly (A4)
// snapshots the filesystem before and after a Query and asserts byte
// identity — this function's contract is load-bearing for that test.
func Query(opts Options) (*Report, error) {
	opts.setReadDefaults()
	logPath := filepath.Join(opts.LogDir, pevent.StreamFile)
	if opts.LogDir == "" {
		logPath = pevent.ResolveStreamPath("")
		opts.LogDir = pevent.DefaultLogDir
	}

	var ids []string
	comparisonIncomplete := false
	if opts.EngagementID != "" {
		ids = []string{opts.EngagementID}
		if !opts.SkipChangedPaths {
			allIDs, err := listEngagementIDs(opts.RegistryRoot)
			if err != nil {
				comparisonIncomplete = true
			} else {
				ids = allIDs
				found := false
				for _, id := range ids {
					if id == opts.EngagementID {
						found = true
						break
					}
				}
				if !found {
					ids = append(ids, opts.EngagementID)
				}
			}
		}
	} else {
		var err error
		ids, err = listEngagementIDs(opts.RegistryRoot)
		if err != nil {
			return nil, err
		}
	}
	displayIDs := ids
	if opts.EngagementID != "" {
		displayIDs = []string{opts.EngagementID}
	}

	since := -1
	if opts.SinceCursor != "" {
		if n, err := strconv.Atoi(opts.SinceCursor); err == nil && n >= 0 {
			since = n
		}
	}

	digests, scan, err := digestByEngagement(logPath, ids, since)
	if err != nil {
		return nil, err
	}

	report := &Report{
		EventParseErrors:    scan.parseErrors,
		EventLogMissing:     scan.logMissing,
		EventFieldsRejected: scan.fieldsRejected,
		StateFresh:          opts.EngagementID == "" && len(displayIDs) == 0,
	}
	comparisonRecords := make([]pathComparisonRecord, 0, len(ids))
	for _, id := range ids {
		row, err := opts.readRow(opts.RegistryRoot, id)
		if err != nil {
			comparisonIncomplete = true
			continue
		}
		comparisonRecords = append(comparisonRecords, pathComparisonRecord{
			row:      row,
			snapshot: overlapSnapshotForRow(row, digests[id], opts),
		})
	}
	observeComparisonPaths(comparisonRecords, opts)
	comparisonSnapshots := make([]Snapshot, 0, len(comparisonRecords))
	comparisonByID := make(map[string]Snapshot, len(comparisonRecords))
	for _, record := range comparisonRecords {
		comparisonSnapshots = append(comparisonSnapshots, record.snapshot)
		comparisonByID[record.snapshot.EngagementID] = record.snapshot
	}
	now := opts.Now()
	firstOutputDeadline := ResolveFirstOutputDeadline(os.Getenv)
	if opts.FirstOutputDeadline != nil {
		firstOutputDeadline = *opts.FirstOutputDeadline
	}
	for _, id := range displayIDs {
		row, err := opts.readRow(opts.RegistryRoot, id)
		if err != nil {
			if opts.EngagementID != "" {
				return nil, readFailure(id, err)
			}
			continue
		}
		judged := judgeStateOf(row, opts)
		judgeOpen := judged != nil && judged.Open
		if !judgeOpen && !opts.IncludeTerminal && isHiddenFromDefault(row) && !freshlyFinished(row, opts) && opts.EngagementID == "" {
			switch {
			case !isHistory(row.State):
				report.HarvestedHidden++
			case row.State == registry.StateRetired:
				report.HiddenRetired++
			default:
				report.HiddenIdle++
			}
			continue
		}

		lease, err := opts.readLease(row.State, id)
		if err != nil {
			return nil, err
		}
		state := opts.leaseState(row, lease, now)

		history, historyErr := hireAdmissionForRow(row, opts)
		if historyErr != nil {
			return nil, historyErr
		}
		snap := Snapshot{
			EngagementID:  row.EngagementID,
			DelegationID:  row.DelegationID,
			Name:          row.Name,
			Verb:          row.Verb,
			Seat:          row.Seat,
			DriverTier:    row.DriverTier,
			State:         row.State,
			Turns:         row.Turns,
			CreatedAt:     row.CreatedAt,
			LeaseState:    state,
			Timing:        row.LatestTiming(),
			Admission:     admissionOf(row),
			HireAdmission: history,
			Judge:         judged,
		}
		if row.State.Terminal() {
			snap.FinishedAt = finishedAt(row, opts)
		}
		if row.RetireReason != nil {
			snap.RetireReason = *row.RetireReason
		}
		if row.HarvestedAt != nil && *row.HarvestedAt != "" {
			snap.Harvested = true
			snap.HarvestedAt = *row.HarvestedAt
		}
		if lease != nil {
			snap.LeasePresent = true
			snap.LeasePID = lease.Pid
			snap.LeaseHost = lease.Host
			snap.LeaseRenewedAt = lease.RenewedAt
			snap.LeaseExpiresAt = lease.LeaseExpiresAt
			snap.LeaseRenewalCount = lease.RenewalCount
			snap.ProviderStartedAt = lease.ProviderStartedAt
			snap.FirstOutputAt = lease.FirstOutputAt

			if lease.ProviderPid != nil {
				pid := *lease.ProviderPid
				snap.ProviderPid = &pid
				snap.ProviderChildSeenAt = lease.ProviderChildSeenAt
				if lease.Host == opts.Host {
					snap.ProviderChildKnown = true
					snap.ProviderChildPresent = opts.Probe(pid)
				}
			}
		}
		d := digests[id]
		if t, err := time.Parse(time.RFC3339, row.CreatedAt); err == nil {
			if end, ok := elapsedEnd(row.State, d, now); ok && !end.Before(t) {
				snap.ElapsedSeconds = int(end.Sub(t).Seconds())
				snap.ElapsedKnown = true
			}
		}
		if d != nil {
			d.apply(&snap, now, since, row.Workdir)
		}
		deriveFirstOutputAttention(&snap, now, firstOutputDeadline)
		if row.Fence[fence.SlatFS].Mode == "readonly" {
			snap.EffectAvailability = ""
			snap.EffectObservedAt = ""
			snap.LastEffectAt = ""
			snap.EffectKnown = false
			snap.EffectAdded = 0
			snap.EffectDeleted = 0
			snap.EffectBasis = ""
		}
		snap.Assessment = deriveAssessment(&snap, report.EventLogMissing)
		snap.Recommendation = deriveRecommendation(&snap)
		if row.ParentKind == "ask" {
			snap.Panel = buildPanel(row, opts, now)
		} else {
			snap.HireParent = buildHireParent(row, opts, now)
		}
		snap.FailureReason = deriveRunFailure(&snap)
		snap.Disposition = deriveDisposition(&snap, report.EventLogMissing)
		snap.Outcome = buildHireOutcome(row, opts)
		if comparison, ok := comparisonByID[id]; ok {
			snap.ChangedPaths = comparison.ChangedPaths
			snap.pathObservationNotApplicable = comparison.pathObservationNotApplicable
		}
		report.Snapshots = append(report.Snapshots, snap)
	}

	sort.Slice(report.Snapshots, func(i, j int) bool {
		return report.Snapshots[i].EngagementID < report.Snapshots[j].EngagementID
	})

	if opts.EngagementID != "" && len(report.Snapshots) == 0 {
		return nil, &ErrNotFound{EngagementID: opts.EngagementID}
	}

	report.StatusVersion = reportVersion(report.Snapshots)
	report.Freshness = freshnessOf(report.Snapshots, now)
	overlapSnapshots := report.Snapshots
	if opts.EngagementID != "" && !opts.SkipChangedPaths {
		overlapSnapshots = comparisonSnapshots
	} else if opts.EngagementID == "" {
		overlapSnapshots = comparisonSnapshots
	}
	report.PathOverlapsIncomplete = comparisonIncomplete || !pathOverlapsCompleteOf(overlapSnapshots)
	report.PathOverlaps = pathOverlapsForSnapshots(pathOverlapsOf(overlapSnapshots), report.Snapshots)
	if opts.IfVersion != "" && opts.IfVersion == report.StatusVersion {
		report.Unchanged = true
		report.Snapshots = nil
		report.PathOverlaps = nil
		report.PathOverlapsIncomplete = true
	}

	return report, nil
}

func observeChangedPaths(snapshot *Snapshot, row *registry.Row, opts Options) {
	observeChangedPathsContext(context.Background(), snapshot, row, opts)
}

func observeChangedPathsContext(ctx context.Context, snapshot *Snapshot, row *registry.Row, opts Options) {
	if row.RefuseForeign() != nil {
		return
	}
	if row.Fence[fence.SlatFS].Mode == "readonly" {
		snapshot.pathObservationNotApplicable = true
		return
	}
	if opts.SkipChangedPaths || !snapshotRequiresPathObservation(snapshot) || row.Workdir == nil || *row.Workdir == "" || row.BaseCommit == "" {
		return
	}
	if opts.ChangedPaths == nil && (opts.LoadRow != nil || opts.LoadEnvelope != nil) {
		return
	}
	changedPaths := opts.ChangedPaths
	if changedPaths != nil {
		if paths, pathErr := changedPaths(*row.Workdir, row.BaseCommit); pathErr == nil {
			if paths == nil {
				paths = []string{}
			}
			snapshot.ChangedPaths = changedPathSnapshots(paths)
		}
		return
	}
	repoRoot := ""
	if admission, ok := registry.MCPAdmissionOf(row); ok {
		repoRoot = admission.Execution.RepositoryRoot
	}
	if paths, pathErr := observeChangedPathsGit(ctx, repoRoot, *row.Workdir, row.BaseCommit); pathErr == nil {
		if paths == nil {
			paths = []string{}
		}
		snapshot.ChangedPaths = changedPathSnapshots(paths)
	}
}

type pathComparisonRecord struct {
	row      *registry.Row
	snapshot Snapshot
}

func observeComparisonPaths(records []pathComparisonRecord, opts Options) {
	if opts.ChangedPaths != nil || opts.LoadRow != nil || opts.LoadEnvelope != nil {
		for i := range records {
			observeChangedPaths(&records[i].snapshot, records[i].row, opts)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), changedPathTimeout)
	defer cancel()
	var group sync.WaitGroup
	for i := range records {
		group.Add(1)
		go func(record *pathComparisonRecord) {
			defer group.Done()
			observeChangedPathsContext(ctx, &record.snapshot, record.row, opts)
		}(&records[i])
	}
	group.Wait()
}

func overlapSnapshotForRow(row *registry.Row, digest *engagementDigest, opts Options) Snapshot {
	snapshot := Snapshot{
		EngagementID: row.EngagementID,
		Verb:         row.Verb,
		State:        row.State,
		Outcome:      buildHireOutcome(row, opts),
	}
	if row.HarvestedAt != nil && *row.HarvestedAt != "" {
		snapshot.Harvested = true
		snapshot.HarvestedAt = *row.HarvestedAt
	}
	if digest != nil {
		snapshot.Lifecycle = digest.lifecycle
	}
	return snapshot
}

func deriveFirstOutputAttention(s *Snapshot, now time.Time, deadline time.Duration) {
	if deadline <= 0 || s.State != registry.StateInvoking || s.ProviderStartedAt == "" || s.FirstOutputAt != "" {
		return
	}
	started, err := time.Parse(time.RFC3339Nano, s.ProviderStartedAt)
	if err != nil || now.Before(started) {
		return
	}
	elapsed := now.Sub(started)
	if elapsed < deadline {
		return
	}
	s.AttentionReason = AttentionNoSeatOutput
	s.AttentionElapsedSeconds = int(elapsed.Seconds())
}

func deriveAssessment(s *Snapshot, logMissing bool) string {
	switch {
	case s.LeaseState == supervisor.StateAbandoned:
		return "the lease names a pid that is not alive on this host"
	case s.LeaseState == supervisor.StateSuspect:
		return "the lease has expired without being renewed"
	case s.State.Terminal():
		return "this engagement is terminal (" + string(s.State) + ")"
	case s.AttentionReason == AttentionNoSeatOutput:
		return "the agent has produced no stdout/stream event for " + strconv.Itoa(s.AttentionElapsedSeconds) + "s since provider start"
	case logMissing:
		return "no event log is readable, so only registry and lease state were observed"
	case len(s.Warnings) > 0:
		w := s.Warnings[len(s.Warnings)-1]
		return "the driver reported decode silence (" + w.Observation + ")"
	case s.ActiveToolPresent:
		if s.ActiveTool.DurationKnown {
			return "tool " + s.ActiveTool.Name + " has been in flight for " +
				strconv.Itoa(s.ActiveTool.DurationSeconds) + "s"
		}
		return "tool " + s.ActiveTool.Name + " is in flight"
	case s.DecodedEventCount == 0:
		return "no events for this engagement appear in the log"
	}
	return ""
}

func deriveRecommendation(s *Snapshot) string {
	switch s.LeaseState {
	case supervisor.StateAbandoned, supervisor.StateSuspect:
		return "read `peer events " + s.EngagementID + "` before assuming the run is lost; status is a best-effort snapshot, never authoritative"
	}
	if s.DecodedEventCount == 0 && !s.State.Terminal() && s.LeaseState != supervisor.StateMinting {
		return "read `peer events " + s.EngagementID + "`: the registry has this engagement but the log does not"
	}
	return ""
}

func elapsedEnd(state registry.State, d *engagementDigest, now time.Time) (time.Time, bool) {
	if !state.Terminal() {
		return now, true
	}
	if d == nil {
		return time.Time{}, false
	}
	var best time.Time
	var haveBest bool
	for _, raw := range []string{d.lifecycle.CapturedAt, d.lifecycle.FailedAt, d.lifecycle.WorkflowTerminatedAt} {
		if raw == "" || raw == Unadmitted {
			continue
		}
		if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			if !haveBest || ts.After(best) {
				best = ts
				haveBest = true
			}
		}
	}
	if haveBest {
		if best.After(now) {
			return now, true
		}
		return best, true
	}
	if d.haveLastParsed {
		if d.lastParsedAt.After(now) {
			return now, true
		}
		return d.lastParsedAt, true
	}
	return time.Time{}, false
}

func isHistory(s registry.State) bool {
	return s == registry.StateIdle || s == registry.StateRetired
}

func isHiddenFromDefault(row *registry.Row) bool {
	if isHistory(row.State) {
		return true
	}
	return row.HarvestedAt != nil && *row.HarvestedAt != ""
}

func freshlyFinished(row *registry.Row, opts Options) bool {
	if opts.FinishedSince.IsZero() || row.State != registry.StateIdle || (row.HarvestedAt != nil && *row.HarvestedAt != "") {
		return false
	}
	ended := finishedAt(row, opts)
	return !ended.IsZero() && !ended.Before(opts.FinishedSince)
}

func finishedAt(row *registry.Row, opts Options) time.Time {
	var last time.Time
	latest := func(stamps ...string) {
		for _, stamp := range stamps {
			if t, err := time.Parse(time.RFC3339Nano, stamp); err == nil && t.After(last) {
				last = t
			}
		}
	}
	if row.LastTurnAt != nil {
		latest(*row.LastTurnAt)
	}
	if timing := row.LatestTiming(); timing != nil {
		latest(timing.StartedAt, timing.EndedAt)
	}
	if row.RetiredAt != nil && (last.IsZero() || row.RetireReason != nil && *row.RetireReason == "cancelled") {
		latest(*row.RetiredAt)
	}
	for _, id := range row.VoiceEngagementIDs {
		if child, err := opts.readRow(opts.RegistryRoot, id); err == nil && len(child.VoiceEngagementIDs) == 0 && child.State.Terminal() {
			if t := finishedAt(child, opts); t.After(last) {
				last = t
			}
		}
	}
	return last
}

func listEngagementIDs(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !registry.IsRowFileName(name) {
			continue
		}
		ids = append(ids, strings.TrimSuffix(name, ".json"))
	}
	sort.Strings(ids)
	return ids, nil
}

type eventRecency struct {
	admitted       admittedEvent
	timestamp      string
	writerID       string
	sequenceNumber int
}

type scanStats struct {
	parseErrors    int
	fieldsRejected int
	logMissing     bool
}

type engagementDigest struct {
	last     eventRecency
	haveLast bool

	lastParsedAt   time.Time
	haveLastParsed bool

	decoded int

	pending      map[string]observedCall
	pendingOrder []string

	completed []observedCall
	warnings  []Warning

	toolTargets         []toolTarget
	repeatedToolTargets []ToolTargetObservation

	usage usageAccumulator

	lifecycle Lifecycle

	lastActivity string
	effect       effectObservation
	lastOrdinal  int
	newSince     int
}

type toolEventData struct {
	ToolInfo struct {
		ToolName string `json:"tool_name"`
		Stage    string `json:"stage"`
	} `json:"tool_info"`
	Input struct {
		ToolUseID string          `json:"tool_use_id"`
		ToolInput json.RawMessage `json:"tool_input"`
	} `json:"input"`
	Observation    string          `json:"observation"`
	ExitCode       json.RawMessage `json:"exit_code"`
	CommandSummary json.RawMessage `json:"command_summary"`
}

type toolTarget struct {
	name       string
	targetHash [sha256.Size]byte
	noTarget   bool
}

func targetPathOf(raw json.RawMessage) (string, bool) {
	var input struct {
		FilePath   string `json:"file_path"`
		Parameters struct {
			TargetFile string `json:"TargetFile"`
		} `json:"parameters"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &input) != nil {
		return "", false
	}
	if input.FilePath != "" {
		return input.FilePath, true
	}
	if input.Parameters.TargetFile != "" {
		return input.Parameters.TargetFile, true
	}
	return "", false
}

func (d *engagementDigest) observeToolTarget(name string, raw json.RawMessage) {
	if name == "" || name == Unadmitted {
		return
	}
	targetPath, ok := targetPathOf(raw)
	target := toolTarget{name: name}
	if ok {
		target.targetHash = sha256.Sum256([]byte(targetPath))
	} else {
		target.noTarget = true
	}
	d.toolTargets = append(d.toolTargets, target)
	if len(d.toolTargets) > repeatedToolTargetWindow {
		d.toolTargets = d.toolTargets[len(d.toolTargets)-repeatedToolTargetWindow:]
	}

	counts := make(map[toolTarget]int, len(d.toolTargets))
	maximum := 0
	for _, target := range d.toolTargets {
		if target.noTarget {
			continue
		}
		counts[target]++
		if counts[target] > maximum {
			maximum = counts[target]
		}
	}
	if maximum < repeatedToolTargetMinimum {
		d.repeatedToolTargets = nil
		return
	}
	d.repeatedToolTargets = []ToolTargetObservation{{
		Evidence: fmt.Sprintf("RepeatedIdenticalToolTarget count=%d window=%d", maximum, repeatedToolTargetWindow),
	}}
}

func digestByEngagement(path string, ids []string, since int) (map[string]*engagementDigest, scanStats, error) {
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}

	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]*engagementDigest{}, scanStats{logMissing: true}, nil
		}
		return nil, scanStats{}, err
	}
	defer f.Close()

	result := make(map[string]*engagementDigest)
	var stats scanStats
	ordinal := 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), pevent.ReaderMaxLineBytes)
	for scanner.Scan() {
		line := scanner.Bytes()
		ordinal++
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var ev struct {
			EngagementID   string          `json:"engagement_id"`
			EventType      string          `json:"event_type"`
			Timestamp      string          `json:"timestamp"`
			WriterID       string          `json:"writer_id"`
			SequenceNumber int             `json:"sequence_number"`
			Data           json.RawMessage `json:"data"`
			Metrics        json.RawMessage `json:"metrics"`
		}
		if err := json.Unmarshal(line, &ev); err != nil {
			stats.parseErrors++
			continue
		}
		if ev.EngagementID == "" || !wanted[ev.EngagementID] {
			continue
		}

		d := result[ev.EngagementID]
		if d == nil {
			d = &engagementDigest{pending: map[string]observedCall{}}
			result[ev.EngagementID] = d
		}
		d.decoded++
		d.lastOrdinal = ordinal
		if since >= 0 && ordinal > since {
			d.newSince++
		}

		admitted, rejected := admit(ev.EventType, ev.Timestamp)
		stats.fieldsRejected += rejected
		if admitted.eventType != "" && admitted.eventType != Unadmitted &&
			admitted.timestamp != "" && admitted.timestamp != Unadmitted {
			if ts, err := time.Parse(time.RFC3339Nano, admitted.timestamp); err == nil {
				if !d.haveLastParsed || ts.After(d.lastParsedAt) {
					d.lastParsedAt = ts
					d.haveLastParsed = true
				}
			}
		}

		newer := !d.haveLast
		if d.haveLast {
			prev := d.last
			comparison := compareTimestamps(ev.Timestamp, prev.timestamp)
			switch {
			case comparison > 0:
				newer = true
			case comparison == 0:
				if ev.WriterID != "" && ev.WriterID == prev.writerID {
					newer = ev.SequenceNumber > prev.sequenceNumber
				} else {
					newer = true // append order: this line is later, it wins
				}
			}
		}
		if newer {
			d.haveLast = true
			d.last = eventRecency{
				admitted:       admitted,
				timestamp:      ev.Timestamp,
				writerID:       ev.WriterID,
				sequenceNumber: ev.SequenceNumber,
			}
		}

		stats.fieldsRejected += d.absorbEffect(admitted, ev.Data)
		stats.fieldsRejected += d.absorb(admitted, ev.Data)
		if admitted.eventType != "" && admitted.eventType != Unadmitted {
			um, umRejected := admitUsageMetrics(ev.Metrics)
			stats.fieldsRejected += umRejected
			before := d.usage.total()
			if admitted.eventType == string(pevent.TurnUsageObserved) {
				rejected := d.absorbTurnUsage(admitted.timestamp, ev.Data, um)
				stats.fieldsRejected += rejected
			} else {
				d.usage.absorbOther(um)
			}
			if isActivityMetricEvent(admitted.eventType) && usageIncreased(before, d.usage.total()) {
				d.recordActivity(admitted.timestamp)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		stats.parseErrors++
		return result, stats, nil
	}
	return result, stats, nil
}

func (d *engagementDigest) recordActivity(ts string) {
	if ts == "" || ts == Unadmitted {
		return
	}
	if d.lastActivity == "" || compareTimestamps(ts, d.lastActivity) > 0 {
		d.lastActivity = ts
	}
}

func isActivityMetricEvent(eventType string) bool {
	switch eventType {
	case string(pevent.TurnUsageObserved),
		string(pevent.ToolUsePre),
		string(pevent.ToolUsePost),
		string(pevent.AgentMessageObserved):
		return true
	default:
		return false
	}
}

func usageIncreased(before, after RunningUsage) bool {
	return after.TokensIn > before.TokensIn ||
		after.TokensOut > before.TokensOut ||
		after.ThinkingTokens > before.ThinkingTokens ||
		after.CacheReadTokens > before.CacheReadTokens ||
		counterIncreased(before.CacheWriteTokens, after.CacheWriteTokens) ||
		counterIncreased(before.NanoAIU, after.NanoAIU) ||
		counterIncreased(before.PremiumRequests, after.PremiumRequests)
}

func counterIncreased(before, after *int64) bool {
	if after == nil {
		return false
	}
	if before == nil {
		return *after > 0
	}
	return *after > *before
}

func (d *engagementDigest) absorb(admitted admittedEvent, raw json.RawMessage) int {
	switch admitted.eventType {
	case string(pevent.ToolUsePre), string(pevent.ToolUsePost),
		string(pevent.TelemetrySilent), string(pevent.StallWarning):

	case string(pevent.AgentMessageObserved):
		d.recordActivity(admitted.timestamp)
		return 0

	case string(pevent.EngagementStarted), string(pevent.EngagementCaptured),
		string(pevent.EngagementFailed), string(pevent.LeaseRenewed),
		string(pevent.LeaseStateChanged), string(pevent.WorkflowTerminated),
		string(pevent.WorkflowLaunchEnriched):
		d.absorbLifecycle(admitted.eventType, admitted.timestamp)
		return 0

	default:
		return 0
	}

	var data toolEventData
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &data); err != nil {
			return 0
		}
	}

	rejected := 0
	switch admitted.eventType {
	case string(pevent.TelemetrySilent), string(pevent.StallWarning):
		observation, ok := admitObservation(data.Observation)
		if !ok {
			rejected++
		}
		d.warnings = append(d.warnings, Warning{
			EventType:   admitted.eventType,
			Observation: observation,
			At:          admitted.timestamp,
		})
		if len(d.warnings) > warningLimit {
			d.warnings = d.warnings[len(d.warnings)-warningLimit:]
		}

	case string(pevent.ToolUsePre):
		name, ok := admitToolName(data.ToolInfo.ToolName)
		if ok && name != "" {
			d.recordActivity(admitted.timestamp)
		}
		key := data.Input.ToolUseID
		_, alreadyPending := d.pending[key]
		if !ok {
			rejected++
		} else if !alreadyPending && key != "" {
			d.observeToolTarget(name, data.Input.ToolInput)
		}
		if !alreadyPending {
			d.pendingOrder = append(d.pendingOrder, key)
		}
		rawPath, hasRawPath := targetPathOf(data.Input.ToolInput)
		d.pending[key] = observedCall{
			ToolCall: ToolCall{
				Name:      name,
				StartedAt: admitted.timestamp,
				Outcome:   OutcomeUnobserved,
			},
			rawTargetPath:    rawPath,
			hasRawTargetPath: hasRawPath,
		}

		binary, argc, valid := admitCommand(data.CommandSummary)
		if !valid {
			rejected++
		}
		call := d.pending[key]
		call.CommandBinary, call.ArgumentCount = binary, argc
		d.pending[key] = call

	case string(pevent.ToolUsePost):
		name, ok := admitToolName(data.ToolInfo.ToolName)
		if ok && name != "" {
			d.recordActivity(admitted.timestamp)
		}
		if !ok {
			rejected++
		}
		key := data.Input.ToolUseID
		call, hadPre := d.pending[key]
		if hadPre {
			delete(d.pending, key)
			for i, k := range d.pendingOrder {
				if k == key {
					d.pendingOrder = append(d.pendingOrder[:i], d.pendingOrder[i+1:]...)
					break
				}
			}
		} else {
			call = observedCall{ToolCall: ToolCall{Name: name}}
			if ok && key != "" {
				d.observeToolTarget(name, data.Input.ToolInput)
			}
		}
		if !call.hasRawTargetPath {
			if p, has := targetPathOf(data.Input.ToolInput); has {
				call.rawTargetPath, call.hasRawTargetPath = p, true
			}
		}
		call.Name = name
		call.CompletedAt = admitted.timestamp
		outcome, valid := admitOutcome(data.ExitCode)
		if !valid {
			rejected++
		}
		call.Outcome = outcome
		binary, argc, valid := admitCommand(data.CommandSummary)
		if !valid {
			rejected++
		}
		if binary != "" {
			call.CommandBinary, call.ArgumentCount = binary, argc
		}
		if secs, ok := durationSeconds(call.StartedAt, call.CompletedAt); ok {
			call.DurationSeconds = secs
			call.DurationKnown = true
			call.DurationMilliseconds, _ = durationMilliseconds(call.StartedAt, call.CompletedAt)
		}
		d.completed = append(d.completed, call)
		sort.SliceStable(d.completed, func(i, j int) bool {
			return compareTimestamps(callOrderTime(d.completed[i].ToolCall), callOrderTime(d.completed[j].ToolCall)) < 0
		})
		if len(d.completed) > recentCallLimit {
			d.completed = d.completed[len(d.completed)-recentCallLimit:]
		}
	}
	return rejected
}

func (d *engagementDigest) absorbTurnUsage(ts string, raw json.RawMessage, m usageMetrics) int {
	var data usageEventData
	if len(raw) > 0 {
		if json.Unmarshal(raw, &data) != nil {
			d.usage.absorbOther(m)
			return 1
		}
	}
	rejected := 0
	turn, ok := admitUsageTurn(data.Turn)
	if !ok {
		d.usage.absorbOther(m)
		return 1
	}
	source, ok := admitUsageSource(data.Source)
	if !ok {
		rejected++
	}
	var quotaPtr *UsageQuota
	if len(data.Quota) > 0 {
		quota, qRejected := admitUsageQuota(data.Quota)
		rejected += qRejected
		quotaPtr = &quota
	}
	d.usage.absorbTurn(turn, m, source, ts, quotaPtr)
	return rejected
}

func (d *engagementDigest) absorbLifecycle(eventType, ts string) {
	switch eventType {
	case string(pevent.EngagementStarted):
		if d.lifecycle.StartedAt == "" {
			d.lifecycle.StartedAt = ts
		}

	case string(pevent.EngagementCaptured):
		d.lifecycle.CapturedAt = ts

	case string(pevent.EngagementFailed):
		d.lifecycle.FailedAt = ts
		d.lifecycle.FailurePresent = true

	case string(pevent.LeaseRenewed):
		d.lifecycle.LeaseRenewals++

	case string(pevent.LeaseStateChanged):
		d.lifecycle.LastLeaseStateAt = ts

	case string(pevent.WorkflowTerminated):
		d.lifecycle.WorkflowTerminatedAt = ts
		d.lifecycle.WorkflowTerminated = true

	case string(pevent.WorkflowLaunchEnriched):
		d.lifecycle.WorkflowEnrichedAt = ts
	}
}

func durationSeconds(start, end string) (int, bool) {
	if start == "" || end == "" || start == Unadmitted || end == Unadmitted {
		return 0, false
	}
	s, err := time.Parse(time.RFC3339Nano, start)
	if err != nil {
		return 0, false
	}
	e, err := time.Parse(time.RFC3339Nano, end)
	if err != nil {
		return 0, false
	}
	if e.Before(s) {
		return 0, false
	}
	return int(e.Sub(s).Seconds()), true
}

func (d *engagementDigest) apply(snap *Snapshot, now time.Time, since int, workdir *string) {
	if d.haveLast {
		snap.LastEventType = d.last.admitted.eventType
		snap.LastEventAt = d.last.admitted.timestamp
		if t, err := time.Parse(time.RFC3339Nano, snap.LastEventAt); err == nil {
			snap.SecondsSinceLastEvent = int(now.Sub(t).Seconds())
			snap.SecondsSinceLastEventKnown = true
		}
	}
	snap.LastActivityAt = d.lastActivity
	snap.EffectAvailability = d.effect.Availability
	snap.EffectObservedAt = d.effect.ObservedAt
	snap.LastEffectAt = d.effect.LastEffectAt
	if d.effect.Added != nil && d.effect.Deleted != nil {
		snap.EffectKnown = true
		snap.EffectAdded = *d.effect.Added
		snap.EffectDeleted = *d.effect.Deleted
		snap.EffectBasis = d.effect.Basis
	}
	snap.DecodedEventCount = d.decoded
	if d.usage.seen {
		sum := d.usage.total()
		snap.RunningUsage = &sum
	}
	snap.RecentCalls = make([]ToolCall, 0, len(d.completed))
	for _, oc := range d.completed {
		snap.RecentCalls = append(snap.RecentCalls, resolveToolCall(oc, workdir))
	}
	snap.Warnings = append([]Warning(nil), d.warnings...)
	snap.RepeatedToolTargets = append([]ToolTargetObservation(nil), d.repeatedToolTargets...)
	snap.Lifecycle = d.lifecycle

	if !snap.State.Terminal() {
		if n := len(d.pendingOrder); n > 0 {
			call := d.pending[d.pendingOrder[n-1]]
			if secs, ok := durationSince(call.StartedAt, now); ok {
				call.DurationSeconds = secs
				call.DurationKnown = true
				call.DurationMilliseconds, _ = durationMilliseconds(call.StartedAt, now.UTC().Format(time.RFC3339Nano))
			}
			snap.ActiveTool = resolveToolCall(call, workdir)
			snap.ActiveToolPresent = true
		}
	} else {
		for _, key := range d.pendingOrder {
			call := d.pending[key]
			snap.RecentCalls = append(snap.RecentCalls, resolveToolCall(call, workdir))
		}
		sort.SliceStable(snap.RecentCalls, func(i, j int) bool {
			return compareTimestamps(callOrderTime(snap.RecentCalls[i]), callOrderTime(snap.RecentCalls[j])) < 0
		})
		if len(snap.RecentCalls) > recentCallLimit {
			snap.RecentCalls = snap.RecentCalls[len(snap.RecentCalls)-recentCallLimit:]
		}
	}

	snap.Cursor = strconv.Itoa(d.lastOrdinal)
	if since >= 0 {
		snap.CursorApplied = true
		snap.NewSinceCursor = d.newSince
	}
}

func resolveToolCall(oc observedCall, workdir *string) ToolCall {
	tc := oc.ToolCall
	if oc.hasRawTargetPath {
		if p, ok := admitTargetPath(oc.rawTargetPath, workdir); ok {
			tc.TargetPath = p
		}
	}
	return tc
}

func durationSince(start string, now time.Time) (int, bool) {
	if start == "" || start == Unadmitted {
		return 0, false
	}
	s, err := time.Parse(time.RFC3339Nano, start)
	if err != nil {
		return 0, false
	}
	if now.Before(s) {
		return 0, false
	}
	return int(now.Sub(s).Seconds()), true
}

func durationMilliseconds(start, end string) (int64, bool) {
	s, e1 := time.Parse(time.RFC3339Nano, start)
	e, e2 := time.Parse(time.RFC3339Nano, end)
	if e1 != nil || e2 != nil || e.Before(s) {
		return 0, false
	}
	return e.Sub(s).Milliseconds(), true
}

func callOrderTime(c ToolCall) string {
	if c.StartedAt != "" && c.StartedAt != Unadmitted {
		return c.StartedAt
	}
	if c.CompletedAt != "" && c.CompletedAt != Unadmitted {
		return c.CompletedAt
	}
	return ""
}

func compareTimestamps(a, b string) int {
	ta, ea := time.Parse(time.RFC3339Nano, a)
	tb, eb := time.Parse(time.RFC3339Nano, b)
	if ea != nil || eb != nil {
		return strings.Compare(a, b)
	}
	return ta.Compare(tb)
}

func (o Options) readRow(root, id string) (*registry.Row, error) {
	if o.LoadRow != nil {
		return o.LoadRow(root, id)
	}
	return registry.LoadForReading(root, id)
}

func (o Options) readLease(state registry.State, id string) (*supervisor.Lease, error) {
	finishedWithoutLease := state.Terminal() && !supervisor.HasLease(o.LeaseDir, id)
	if finishedWithoutLease {
		return nil, nil
	}
	if o.LoadLease != nil {
		return o.LoadLease(o.LeaseDir, id)
	}
	return supervisor.LoadLease(o.LeaseDir, id)
}

func (o Options) readEnvelope(root, id string) (*envelope.Envelope, error) {
	if o.LoadEnvelope != nil {
		return o.LoadEnvelope(root, id)
	}
	return envelope.LoadLatest(root, id)
}

const refusedBeforeStartTurn = 0

func (o Options) failureCode(root, id string) string {
	env, err := o.readEnvelope(root, id)
	if err != nil && o.LoadEnvelope == nil {
		env, err = envelope.ReadTurn(root, id, refusedBeforeStartTurn)
	}
	if err != nil || env == nil || env.Error == nil {
		return ""
	}
	return env.Error.Code
}
