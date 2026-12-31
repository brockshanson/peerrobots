package status

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

const versionPrefix = "v1:"

const versionDigestBytes = 8

// StatusVersion computes one snapshot's projection revision.
//
// WHAT IS MATERIAL is enumerated here by hand, field by field, and that is
// deliberate: a reflective walk over Snapshot would silently absorb the
// next field anyone adds, including the next clock-derived one, and the
// single way this feature dies is by quietly re-admitting a freshness
// quantity. Adding a field to Snapshot does NOT add it to the version;
// somebody has to come here and decide.
//
// EXCLUDED, and why:
//
//   - ElapsedSeconds, SecondsSinceLastEvent, and ActiveTool's duration are
//     time.Since(...)-derived. They change on every read by construction.
//     If any of them were digested, the version would differ every time
//     and --if-version would be permanently useless while passing every
//     test that only checks "the version changed when I changed something" —
//     a vacuity trap that looks like coverage but proves nothing.
//   - CursorApplied and NewSinceCursor describe the REQUEST (what the
//     caller asked to be told), not the engagement. Two callers polling
//     with different cursors must agree on the version of what they are
//     both looking at.
//   - Assessment and Recommendation are derived from the material fields
//     below — and Assessment interpolates the active tool's in-flight
//     duration, so it is clock-derived through that path.
//
// INCLUDED and worth stating: LeaseState. It is clock-SENSITIVE but not
// clock-DERIVED — supervisor.Evaluate turns a stored expiry and a pid
// probe into a step function, and its transitions (live -> suspect ->
// abandoned) are precisely the ones a polling agent must not be told
// "unchanged" through. The exclusion rule above targets continuously
// varying freshness quantities, not state classifications; a version that
// hid a lease going abandoned would be worse than no version.
// Include stale and stuck transitions, never age or a reason containing age.
func (s *Snapshot) StatusVersion() string {
	var b strings.Builder

	writeField(&b, "engagement_id", s.EngagementID)
	writeField(&b, "name", s.Name)
	writeField(&b, "verb", s.Verb)
	writeField(&b, "seat", s.Seat)
	writeField(&b, "driver_tier", s.DriverTier)
	writeField(&b, "state", string(s.State))
	writeField(&b, "turns", strconv.Itoa(s.Turns))
	writeField(&b, "created_at", s.CreatedAt)

	writeField(&b, "harvested", strconv.FormatBool(s.Harvested))
	writeField(&b, "harvested_at", s.HarvestedAt)

	writeField(&b, "disposition", string(s.Disposition))
	if s.Judge != nil {
		writeField(&b, "judge_verdict", s.Judge.Verdict)
		writeField(&b, "judge_open", strconv.FormatBool(s.Judge.Open))
	}

	writeField(&b, "lease_state", string(s.LeaseState))
	writeField(&b, "lease_present", strconv.FormatBool(s.LeasePresent))
	writeField(&b, "lease_pid", strconv.Itoa(s.LeasePID))
	writeField(&b, "lease_host", s.LeaseHost)
	writeField(&b, "lease_renewed_at", s.LeaseRenewedAt)
	writeField(&b, "lease_expires_at", s.LeaseExpiresAt)
	writeField(&b, "lease_renewal_count", strconv.Itoa(s.LeaseRenewalCount))

	writeField(&b, "provider_pid_present", strconv.FormatBool(s.ProviderPid != nil))
	if s.ProviderPid != nil {
		writeField(&b, "provider_pid", strconv.Itoa(*s.ProviderPid))
	}
	writeField(&b, "provider_child_seen_at", s.ProviderChildSeenAt)
	writeField(&b, "provider_started_at", s.ProviderStartedAt)
	writeField(&b, "first_output_at", s.FirstOutputAt)
	writeField(&b, "attention_reason", s.AttentionReason)

	writeField(&b, "last_event_type", s.LastEventType)
	writeField(&b, "last_event_at", s.LastEventAt)
	writeField(&b, "decoded_event_count", strconv.Itoa(s.DecodedEventCount))
	writeField(&b, "cursor", s.Cursor)
	writeField(&b, "active_tool_present", strconv.FormatBool(s.ActiveToolPresent))
	if s.ActiveToolPresent {
		writeField(&b, "active_tool_name", s.ActiveTool.Name)
		writeCommandVersion(&b, s.ActiveTool)
		writeField(&b, "active_tool_started_at", s.ActiveTool.StartedAt)
	}

	writeField(&b, "recent_calls", strconv.Itoa(len(s.RecentCalls)))
	for _, c := range s.RecentCalls {
		writeField(&b, "call_name", c.Name)
		writeCommandVersion(&b, c)
		writeField(&b, "call_started_at", c.StartedAt)
		writeField(&b, "call_completed_at", c.CompletedAt)
		writeField(&b, "call_duration_known", strconv.FormatBool(c.DurationKnown))
		if c.DurationKnown {
			writeField(&b, "call_duration_seconds", strconv.Itoa(c.DurationSeconds))
			writeField(&b, "call_duration_milliseconds", strconv.FormatInt(c.DurationMilliseconds, 10))
		}
		writeField(&b, "call_outcome", c.Outcome)
	}

	writeField(&b, "warnings", strconv.Itoa(len(s.Warnings)))
	for _, w := range s.Warnings {
		writeField(&b, "warning_event_type", w.EventType)
		writeField(&b, "warning_observation", w.Observation)
		writeField(&b, "warning_at", w.At)
	}

	writeField(&b, "repeated_tool_targets", strconv.Itoa(len(s.RepeatedToolTargets)))
	for _, observation := range s.RepeatedToolTargets {
		writeField(&b, "repeated_tool_target_evidence", observation.Evidence)
	}

	writeField(&b, "lifecycle_started_at", s.Lifecycle.StartedAt)
	writeField(&b, "lifecycle_captured_at", s.Lifecycle.CapturedAt)
	writeField(&b, "lifecycle_failed_at", s.Lifecycle.FailedAt)
	writeField(&b, "lifecycle_failure_present", strconv.FormatBool(s.Lifecycle.FailurePresent))
	writeField(&b, "lifecycle_lease_renewals", strconv.Itoa(s.Lifecycle.LeaseRenewals))
	writeField(&b, "lifecycle_last_lease_state_at", s.Lifecycle.LastLeaseStateAt)
	writeField(&b, "lifecycle_workflow_terminated", strconv.FormatBool(s.Lifecycle.WorkflowTerminated))
	writeField(&b, "lifecycle_workflow_terminated_at", s.Lifecycle.WorkflowTerminatedAt)
	writeField(&b, "lifecycle_workflow_enriched_at", s.Lifecycle.WorkflowEnrichedAt)

	writePanelVersion(&b, s.Panel)
	writeTimingVersion(&b, s.Timing)
	if s.FailureReason != "" {
		writeField(&b, "failure_reason", s.FailureReason)
	}
	writeField(&b, "hire_parent_present", strconv.FormatBool(s.HireParent != nil))
	if hp := s.HireParent; hp != nil {
		writeField(&b, "hire_parent_voices", strconv.Itoa(hp.Voices))
		writeField(&b, "hire_parent_gate_claimed_by", hp.GateClaimedBy)
		writeField(&b, "hire_parent_gate_claimed_at", hp.GateClaimedAt)
		writeField(&b, "hire_parent_winner", hp.WinnerEngagementID)
		writeField(&b, "hire_parent_gate_source", hp.GateSource)
		writeField(&b, "hire_parent_stuck", strconv.FormatBool(hp.Stuck))
		writeField(&b, "hire_parent_stuck_voice_id", hp.StuckVoiceID)
		writeField(&b, "hire_parent_voice_engagement_ids", strconv.Itoa(len(hp.VoiceEngagementIDs)))
		for _, id := range hp.VoiceEngagementIDs {
			writeField(&b, "hire_parent_voice_engagement_id", id.EngagementID)
		}
		writeField(&b, "hire_parent_voice_detail_count", strconv.Itoa(len(hp.VoiceDetail)))
		for _, vd := range hp.VoiceDetail {
			writeField(&b, "hire_parent_voice_id", vd.EngagementID)
			writeField(&b, "hire_parent_voice_seat", vd.Seat)
			writeTimingVersion(&b, vd.Timing)
			writeField(&b, "hire_parent_voice_state", string(vd.State))
			writeField(&b, "hire_parent_voice_terminal", strconv.FormatBool(vd.Terminal))
			writeField(&b, "hire_parent_voice_branch", vd.Branch)
			writeField(&b, "hire_parent_voice_lease_state_known", strconv.FormatBool(vd.LeaseStateKnown))
			writeField(&b, "hire_parent_voice_lease_state", vd.LeaseState)
			writeField(&b, "hire_parent_voice_pid_known", strconv.FormatBool(vd.PIDKnown))
			if vd.PIDKnown {
				writeField(&b, "hire_parent_voice_pid", strconv.Itoa(vd.PID))
			}
			writeField(&b, "hire_parent_voice_has_output", strconv.FormatBool(vd.HasOutput))
			writeField(&b, "hire_parent_voice_failure_reason", vd.FailureReason)
		}
	}

	if s.HireAdmission != nil {
		admissionVersionFields(s.HireAdmission, func(key, value string) { writeField(&b, key, value) })
		return "v2:" + strings.TrimPrefix(digest(b.String()), versionPrefix)
	}
	return digest(b.String())
}

// writeField length-prefixes every value so that no pair of adjacent
// fields can be re-parsed as a different pair. Without it, name="ab" +
// verb="c" and name="a" + verb="bc" would digest identically, and a
// version that collides on a real change reports "unchanged" for a change
// — the one failure this scheme must not have.
func writeField(b *strings.Builder, key, value string) {
	b.WriteString(key)
	b.WriteByte(':')
	b.WriteString(strconv.Itoa(len(value)))
	b.WriteByte(':')
	b.WriteString(value)
	b.WriteByte('\n')
}

func digest(material string) string {
	sum := sha256.Sum256([]byte(material))
	return versionPrefix + hex.EncodeToString(sum[:versionDigestBytes])
}

func reportVersion(snaps []Snapshot) string {
	var b strings.Builder
	writeField(&b, "snapshots", strconv.Itoa(len(snaps)))
	for i := range snaps {
		writeField(&b, "snapshot", snaps[i].StatusVersion())
	}
	for _, s := range snaps {
		if s.HireAdmission != nil {
			return "v2:" + strings.TrimPrefix(digest(b.String()), versionPrefix)
		}
	}
	return digest(b.String())
}

// Freshness is the capsule that rides on EVERY response, including the
// unchanged one: a caller that gets `unchanged: true` and no rows must
// still be able to answer "how stale is this, and when should I look
// again" without a second call.
type Freshness struct {
	LastActivityAt     string
	LastEffectAt       string
	EffectAdded        int
	EffectDeleted      int
	EffectKnown        bool
	EffectAvailability string
	// EffectBasis is "head" or "base" when every contributing engagement
	// agrees, "mixed" when a listing mixes hire/nudge lanes (base) with
	// plain asks (head), and empty whenever !EffectKnown.
	EffectBasis string
	// CheckedAt is when this read happened (Options.Now, canonical UTC).
	CheckedAt string

	// LeaseExpiresAt is the SOONEST lease expiry across the reported
	// engagements — the next moment at which liveness could change on its
	// own. Empty when no reported engagement holds a lease.
	LeaseExpiresAt string

	// LatestObservationAt is the most recent decoded event timestamp
	// across the reported engagements. Empty when nothing was observed.
	LatestObservationAt string

	// NextCheckAfterSeconds is the PRODUCER's poll cadence, deliberately
	// the producer's call rather than the agent's guess: the agent cannot
	// see how fast this run is emitting, and an agent guessing polls
	// either too often (burning its own context) or too rarely (finding
	// out late).
	NextCheckAfterSeconds int
}

const (
	activePollSeconds   = 5
	idlePollSeconds     = 15
	terminalPollSeconds = 60

	recentActivityWindow = 30
)

func freshnessOf(snaps []Snapshot, now time.Time) Freshness {
	f := Freshness{
		CheckedAt:             now.UTC().Format(time.RFC3339),
		NextCheckAfterSeconds: nextCheckAfterSeconds(snaps),
	}
	for i := range snaps {
		s := &snaps[i]
		if s.LastActivityAt != "" && (f.LastActivityAt == "" || compareTimestamps(s.LastActivityAt, f.LastActivityAt) > 0) {
			f.LastActivityAt = s.LastActivityAt
		}
		if s.LastEffectAt != "" && (f.LastEffectAt == "" || compareTimestamps(s.LastEffectAt, f.LastEffectAt) > 0) {
			f.LastEffectAt = s.LastEffectAt
		}
		if s.EffectAvailability != "" && s.EffectAvailability != "suppressed" {
			if f.EffectAvailability == "" {
				f.EffectAvailability = "available"
			}
			if !s.EffectKnown {
				f.EffectAvailability = "unavailable"
			}
			if s.EffectAdded > int(^uint(0)>>1)-f.EffectAdded || s.EffectDeleted > int(^uint(0)>>1)-f.EffectDeleted {
				f.EffectAvailability = "unavailable"
			} else {
				f.EffectAdded += s.EffectAdded
				f.EffectDeleted += s.EffectDeleted
				if s.EffectBasis != "" {
					switch {
					case f.EffectBasis == "":
						f.EffectBasis = s.EffectBasis
					case f.EffectBasis != s.EffectBasis:
						f.EffectBasis = "mixed"
					}
				}
			}
		}
		if s.LeasePresent && s.LeaseExpiresAt != "" && s.LeaseExpiresAt != Unadmitted {
			if f.LeaseExpiresAt == "" || compareTimestamps(s.LeaseExpiresAt, f.LeaseExpiresAt) < 0 {
				f.LeaseExpiresAt = s.LeaseExpiresAt
			}
		}
		if s.LastEventAt != "" && s.LastEventAt != Unadmitted {
			if f.LatestObservationAt == "" || compareTimestamps(s.LastEventAt, f.LatestObservationAt) > 0 {
				f.LatestObservationAt = s.LastEventAt
			}
		}
	}
	f.EffectKnown = f.EffectAvailability == "available"
	if !f.EffectKnown {
		f.EffectAdded = 0
		f.EffectDeleted = 0
		f.EffectBasis = ""
	}
	return f
}

func nextCheckAfterSeconds(snaps []Snapshot) int {
	if len(snaps) == 0 {
		return terminalPollSeconds
	}
	cadence := terminalPollSeconds
	for i := range snaps {
		s := &snaps[i]
		switch {
		case s.SecondsSinceLastEventKnown && s.SecondsSinceLastEvent <= recentActivityWindow:
			return activePollSeconds
		case s.State.Terminal():
		case s.LeaseState == supervisor.StateAbandoned:
		default:
			if cadence > idlePollSeconds {
				cadence = idlePollSeconds
			}
		}
	}
	return cadence
}

// VersionOf is the status_version that `peer status <id> --if-version` will
// compare against for one engagement.
//
// It exists because there are two digests and only one of them is a usable
// token. Snapshot.StatusVersion is the digest of ONE row's material fields;
// Report.StatusVersion — what --if-version is checked against — is the digest
// over the whole reported set. For a single-engagement report those differ,
// so handing a caller a bare Snapshot.StatusVersion would hand them a token
// that never matches. Control lines advertise a version precisely so the
// advised `peer status --if-version <token>` read can come back
// "unchanged", so they must advertise THIS one.
func VersionOf(s Snapshot) string {
	return reportVersion([]Snapshot{s})
}

func writeCommandVersion(b *strings.Builder, c ToolCall) {
	writeField(b, "command_binary", c.CommandBinary)
	writeField(b, "argument_count_known", strconv.FormatBool(c.ArgumentCount != nil))
	if c.ArgumentCount != nil {
		writeField(b, "argument_count", strconv.Itoa(*c.ArgumentCount))
	}
}
