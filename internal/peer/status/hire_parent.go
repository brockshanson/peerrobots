// hire_parent.go implements the read-only extension that gives `peer
// status <parent-id>` awareness of a detached hire's voices. Without it,
// `peer status`/`peer wait`/the TUI have ZERO code referencing
// Voices/VoiceEngagementIDs/GateClaimedBy/WinnerEngagementID/GateSource —
// an operator staring at a stuck parent saw a bare `invoking` row with no
// clue voices even exist. This is pure observation: no registry write, no
// signal, no gate claim, no new verb, no schema change. KILL/HARVEST/
// RE-DISPATCH and `failure_reason`'s real population belong to that
// action surface, not this one.
package status

import (
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

// HireParent is populated on a Snapshot only when the row's FenceBasis is
// fence.BasisNoInvocation — present only when fence_basis == no_invocation,
// the identity test reaper/parent.go:133 already uses — i.e. only for a
// detached `--voices N>1` hire's PARENT row. nil on every other Snapshot,
// including a parent's own voice rows.
type HireParent struct {
	// Voices / VoiceEngagementIDs / GateClaimedBy / GateClaimedAt /
	// WinnerEngagementID / GateSource are copied straight off the parent
	// Row (registry.go:112-125) — no new writer for read-only observation.
	// The *ClaimedBy/*ClaimedAt/Winner/Source strings are "" when the
	// corresponding registry pointer is nil (unclaimed / not yet decided).
	Voices int
	// VoiceEngagementIDs is a slice of VoiceEngagementID, not a bare
	// []string: boundary_test.go's rejectLooseTypes structural guard
	// forbids a raw slice of strings crossing this package's pinned
	// projection types — an unbounded list of unvalidated strings is
	// exactly the hole this guards — the same discipline already
	// established for RecentCalls/Warnings ([]ToolCall/[]Warning, never a
	// bare slice of a primitive).
	VoiceEngagementIDs []VoiceEngagementID
	GateClaimedBy      string
	GateClaimedAt      string
	WinnerEngagementID string
	GateSource         string

	// Stuck/StuckReason are NEW, DERIVED, NEVER STORED: a FACT ("this
	// parent cannot self-resolve"), never a prescription. It never feeds
	// deriveRecommendation's "no kill, no restart, no retry" rule —
	// KILL/HARVEST/RE-DISPATCH are a separate action surface, not
	// something this field suggests.
	Stuck       bool
	StuckReason string
	// StuckVoiceID names the specific voice StuckReason is about — Go-side
	// only (not on the JSON wire; jsonHireParent has no field for it),
	// used by FormatDetail to mark the one stuck voice's line with
	// "(STUCK)" rather than re-parsing StuckReason's prose.
	StuckVoiceID string

	// VoiceDetail is one entry per VoiceEngagementIDs, in that order — the
	// same set finishParentHire/the reaper sweep already gather
	// (hire_parent.go:307-314, reaper/parent.go:151-176).
	VoiceDetail []HireVoiceDetail
}

// VoiceEngagementID wraps one voice's engagement id — see
// HireParent.VoiceEngagementIDs's doc comment for why this is a
// one-field struct and not a bare string element.
type VoiceEngagementID struct {
	EngagementID string
}

// HireVoiceDetail is one voice's read-only detail under a HireParent.
type HireVoiceDetail struct {
	EngagementID string
	Seat         string
	Timing       *registry.TurnTiming
	State        registry.State
	Terminal     bool
	// Branch is the deterministic worktree.BranchName(seat, engagement_id)
	// convention (worktree.go:203-206) — never a new registry field, since
	// archival/creation already address the same branch by this formula.
	Branch string

	// LeaseState/LeaseStateKnown, PID/PIDKnown are populated only for a
	// NON-TERMINAL voice: lease liveness is not a meaningful concept once
	// a voice is terminal — its lease, if any, has already been removed
	// by the normal finish path. LeaseStateKnown/PIDKnown false on a
	// terminal voice, or on a non-terminal voice with nothing to report,
	// distinguishes "not applicable"/"no lease" from a zero value.
	//
	// LeaseState is supervisor.Evaluate's ladder verdict (the same
	// machinery reap's ladder already calls), with one addition:
	// "never_started" — a voice at registry.StateMinting structurally
	// never has a lease file at all (a lease is written only inside
	// invokeHireVoice, which runs only after minting -> invoking), so
	// Evaluate's own "minting" verdict is replaced with this more
	// specific, honestly-named value distinguishing "no lease was ever
	// written" from "a lease existed and expired" (StateAbandoned).
	LeaseState      string
	LeaseStateKnown bool
	PID             int
	PIDKnown        bool

	// HasOutput is envelope EXISTENCE (does this voice have any turn-0+
	// envelope at all), never has_commits — they are independent axes.
	// HARVEST is the verb that resolves both together; this is only ever
	// the cheaper existence check loadVoiceCandidate already makes
	// (hire_parent.go:387).
	HasOutput bool

	// FailureReason is the error code of a copy that failed, also after the
	// copy was put away.
	FailureReason string

	// AgeSeconds is time since this voice's own CreatedAt (mint time),
	// NOT "last row write" — LastTurnAt is nil until a voice's first turn
	// completes, which a minting voice by definition never has, so
	// CreatedAt is the one clock that is always available and never
	// ambiguous for the state `stuck` cares most about.
	AgeSeconds int
}

func buildHireParent(row *registry.Row, opts Options, now time.Time) *HireParent {
	if row.FenceBasis != fence.BasisNoInvocation {
		return nil
	}

	hp := &HireParent{Voices: row.Voices}
	for _, id := range row.VoiceEngagementIDs {
		hp.VoiceEngagementIDs = append(hp.VoiceEngagementIDs, VoiceEngagementID{EngagementID: id})
	}
	if row.GateClaimedBy != nil {
		hp.GateClaimedBy = *row.GateClaimedBy
	}
	if row.GateClaimedAt != nil {
		hp.GateClaimedAt = *row.GateClaimedAt
	}
	if row.WinnerEngagementID != nil {
		hp.WinnerEngagementID = *row.WinnerEngagementID
	}
	if row.GateSource != nil {
		hp.GateSource = *row.GateSource
	}

	envelopeRoot := opts.EnvelopeRoot
	if envelopeRoot == "" {
		envelopeRoot = stateroot.Path("envelopes")
	}

	threshold := reaper.DefaultWorkflowDeadAfter
	var stuckVoiceID, stuckDetail string

	for _, id := range row.VoiceEngagementIDs {
		v, err := opts.readRow(opts.RegistryRoot, id)
		if err != nil || v == nil || v.EngagementID != id || (v.ParentEngagementID != nil && *v.ParentEngagementID != row.EngagementID) {
			continue
		}
		vd := HireVoiceDetail{
			EngagementID: v.EngagementID,
			Seat:         v.Seat,
			Timing:       v.LatestTiming(),
			State:        v.State,
			Terminal:     v.State.Terminal(),
			Branch:       worktree.BranchName(v.Seat, v.EngagementID),
		}
		if t, terr := time.Parse(time.RFC3339, v.CreatedAt); terr == nil {
			vd.AgeSeconds = int(now.Sub(t).Seconds())
		}

		if !vd.Terminal {
			lease, _ := supervisor.LoadLease(opts.LeaseDir, id)
			vd.LeaseState = voiceLeaseState(v, lease, opts, now)
			vd.LeaseStateKnown = true
			if lease != nil {
				vd.PID = lease.Pid
				vd.PIDKnown = true
			}

			if stuckVoiceID == "" && (vd.LeaseState == "never_started" || vd.LeaseState == string(supervisor.StateAbandoned)) && time.Duration(vd.AgeSeconds)*time.Second > threshold {
				stuckVoiceID = v.EngagementID
				stuckDetail = fmt.Sprintf("voice %s %s %ds, no process, no lease", v.EngagementID, v.State, vd.AgeSeconds)
			}
		}

		if env, eerr := opts.readEnvelope(envelopeRoot, id); eerr == nil && env != nil {
			vd.HasOutput = true
		}
		if vd.State == registry.StateError || vd.State == registry.StateRetired {
			vd.FailureReason = opts.failureCode(envelopeRoot, id)
		}

		hp.VoiceDetail = append(hp.VoiceDetail, vd)
	}

	if row.State == registry.StateInvoking && row.GateClaimedBy == nil && stuckVoiceID != "" {
		hp.Stuck = true
		hp.StuckReason = stuckDetail
		hp.StuckVoiceID = stuckVoiceID
	}

	return hp
}

func voiceLeaseState(v *registry.Row, lease *supervisor.Lease, opts Options, now time.Time) string {
	state := supervisor.Evaluate(v, lease, now, opts.Probe, opts.Host)
	if v.State == registry.StateMinting && lease == nil && state == supervisor.StateMinting {
		return "never_started"
	}
	return string(state)
}

func (p *HireParent) everyCopyFailed() bool {
	if p == nil || len(p.VoiceDetail) == 0 || len(p.VoiceDetail) != len(p.VoiceEngagementIDs) {
		return false
	}
	for _, v := range p.VoiceDetail {
		if v.State != registry.StateError && v.State != registry.StateRetired {
			return false
		}
	}
	return p.WinnerEngagementID == ""
}

func deriveRunFailure(s *Snapshot) string {
	switch {
	case s.State == registry.StateError && s.HireParent.everyCopyFailed():
		return "every copy failed"
	case s.State == registry.StateError && s.Panel != nil:
		return "no agent answered"
	}
	return ""
}
