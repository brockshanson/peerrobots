// parent.go implements a reaper rung that sweeps every PARENT engagement
// row (identified by fence_basis:no_invocation, never by verb alone —
// verb alone would also match every single-voice hire) for two failure
// modes — a voice worker that died mid-invoke, and a claimant that died
// mid-gate — and terminalize on EVIDENCE only. The reaper never judges:
// it never runs the gate itself, and when a success candidate exists it
// names the recovery lever (`peer hire finish <parent>`) rather than
// discarding a retrievable result.
package reaper

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

// ParentSweepOptions configures SweepParentedHires. Cadence stays an
// operator/scheduler concern, same as every other reaper in this package —
// this is the on-demand sweep `peer hire reap` calls.
type ParentSweepOptions struct {
	RegistryRoot string
	LeaseDir     string
	Probe        supervisor.PidProbe
	Host         string
	Now          func() time.Time
	// GateClaimedDeadAfter is how long a claimed-but-unfinished parent must
	// sit before its claimant is presumed dead mid-gate. Defaults to
	// DefaultWorkflowDeadAfter (60m), the same evidence-ladder
	// shape as every other "presumed dead" threshold in this package.
	GateClaimedDeadAfter time.Duration
	Stderr               *os.File
	// Bead, when non-nil, is how the two terminalizing paths actually
	// release the parent's bead with the reason ("error + release"). nil
	// means the caller holds no runner and the release is REPORTED on
	// stderr for the operator instead, kept as a degraded mode rather
	// than the only one. `peer hire reap` passes bead.CLIRunner{}.
	LocalOnly bool
	Bead      bead.Runner
	BeadActor string // for rows with no recorded bead_actor; defaults to "peer-hire", the actor MintHire claims as
	loadRow   func(root, engagementID string) (*registry.Row, error)
}

// ParentSweepOutcome is one parent row's disposition this sweep, named
// loudly rather than silently skipped (worktree_reap.go's PRESERVED
// vocabulary).
type ParentSweepOutcome string

const (
	ParentSweepStillRunning        ParentSweepOutcome = "still_running"
	ParentSweepVoiceTerminalized   ParentSweepOutcome = "voice_terminalized"
	ParentSweepClaimantDead        ParentSweepOutcome = "claimant_dead_errored"
	ParentSweepAllAbandonedErrored ParentSweepOutcome = "all_abandoned_errored"
	ParentSweepPreservedElectable  ParentSweepOutcome = "preserved_electable"
	ParentSweepSkipped             ParentSweepOutcome = "skipped"
	ParentSweepLoadError           ParentSweepOutcome = "load_error"
)

// ParentSweepEntry records one parent row's outcome for the caller to print.
type ParentSweepEntry struct {
	ParentEngagementID string
	Outcome            ParentSweepOutcome
	Detail             string
	// TerminalizedVoices names any voice ids the sweep moved to error on
	// ladder evidence (step 1) — reported even when the parent itself was
	// left running (step 4) or preserved (step 3).
	TerminalizedVoices []string
}

// ParentSweepResult summarizes one pass.
type ParentSweepResult struct {
	Visited int
	Entries []ParentSweepEntry
}

// SweepParentedHires applies a four-step rung to every parent row on
// disk. It reuses supervisor.Evaluate for per-voice ladder verdicts — the
// existing seven rungs, reused rather than re-derived — for liveness
// evidence.
func SweepParentedHires(opts ParentSweepOptions) (*ParentSweepResult, error) {
	if opts.RegistryRoot == "" {
		opts.RegistryRoot = registry.DefaultRoot
	}
	if opts.LeaseDir == "" {
		opts.LeaseDir = opts.RegistryRoot
	}
	if opts.Probe == nil {
		opts.Probe = supervisor.DefaultPidProbe
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.GateClaimedDeadAfter == 0 {
		opts.GateClaimedDeadAfter = DefaultWorkflowDeadAfter
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	if opts.BeadActor == "" {
		opts.BeadActor = "peer-hire"
	}
	if opts.loadRow == nil {
		opts.loadRow = registry.LoadForReading
	}
	if opts.Host == "" {
		h, err := os.Hostname()
		if err != nil {
			return nil, fmt.Errorf("reaper: parent sweep: hostname: %w", err)
		}
		opts.Host = h
	}

	entries, err := os.ReadDir(opts.RegistryRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return &ParentSweepResult{}, nil
		}
		return nil, fmt.Errorf("reaper: parent sweep: read %s: %w", opts.RegistryRoot, err)
	}
	result := &ParentSweepResult{}
	now := opts.Now()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !registry.IsRowFileName(name) {
			continue
		}
		id := name[:len(name)-len(".json")]
		row, err := opts.loadRow(opts.RegistryRoot, id)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			detail := fmt.Sprintf("load: %v", err)
			result.Entries = append(result.Entries, ParentSweepEntry{ParentEngagementID: id, Outcome: ParentSweepLoadError, Detail: detail})
			fmt.Fprintf(opts.Stderr, "peer hire reap: could not read %s: %v\n", id, err)
			continue
		}
		// Identified by fence_basis:no_invocation, never by verb alone —
		// a single-voice hire's row is verb=hire too.
		if row.FenceBasis != fence.BasisNoInvocation || row.ParentKind == "ask" {
			continue
		}
		if row.State != registry.StateInvoking {
			continue
		}
		if err := newerFamily(opts.RegistryRoot, row); err != nil {
			result.Visited++
			result.Entries = append(result.Entries, ParentSweepEntry{ParentEngagementID: id, Outcome: ParentSweepSkipped, Detail: err.Error()})
			fmt.Fprintf(opts.Stderr, "peer hire reap: kept %s: %v\n", id, err)
			continue
		}
		if preserveMCPCustody(opts.RegistryRoot, row) {
			result.Visited++
			result.Entries = append(result.Entries, ParentSweepEntry{ParentEngagementID: id, Outcome: ParentSweepSkipped, Detail: "mcp_hire_cleanup_unsupported"})
			fmt.Fprintf(opts.Stderr, "peer hire reap: kept %s: started over MCP\n", id)
			continue
		}
		result.Visited++
		entry := sweepOneParent(opts, row, now)
		result.Entries = append(result.Entries, entry)
	}
	return result, nil
}

func sweepOneParent(opts ParentSweepOptions, parent *registry.Row, now time.Time) ParentSweepEntry {
	entry := ParentSweepEntry{ParentEngagementID: parent.EngagementID}
	if preserveMCPCustody(opts.RegistryRoot, parent) {
		entry.Outcome = ParentSweepSkipped
		entry.Detail = "mcp_hire_cleanup_unsupported"
		return entry
	}

	if opts.LocalOnly && !parent.SkipsSharedLedger() {
		entry.Outcome = ParentSweepSkipped
		entry.Detail = "tracked hire; needs beads"
		fmt.Fprintf(opts.Stderr, "peer hire reap: kept %s: %s\n", parent.EngagementID, entry.Detail)
		return entry
	}

	var terminalized []string
	voices := make([]*registry.Row, 0, len(parent.VoiceEngagementIDs))
	for _, id := range parent.VoiceEngagementIDs {
		v, err := registry.Load(opts.RegistryRoot, id)
		if err != nil {
			fmt.Fprintf(opts.Stderr, "peer hire reap: %s: could not read voice %s: %v\n", parent.EngagementID, id, err)
			continue
		}
		if v.State == registry.StateInvoking {
			lease, lerr := supervisor.LoadLease(opts.LeaseDir, id)
			if lerr != nil {
				fmt.Fprintf(opts.Stderr, "peer hire reap: %s: could not read the lease of voice %s: %v\n", parent.EngagementID, id, lerr)
			} else if supervisor.Evaluate(v, lease, now, opts.Probe, opts.Host) == supervisor.StateAbandoned {
				if _, uerr := registry.Update(opts.RegistryRoot, id, func(r *registry.Row) error {
					// The verdict came from an unlocked snapshot; the voice may
					// have harvested since. Never overwrite its own terminal
					// write.
					if r.State != registry.StateInvoking {
						return errParentSweepRaced
					}
					r.State = registry.StateError
					return nil
				}); uerr != nil {
					fmt.Fprintf(opts.Stderr, "peer hire reap: %s: could not close voice %s: %v\n", parent.EngagementID, id, uerr)
				} else {
					fmt.Fprintf(opts.Stderr, "peer hire reap: %s: voice %s was abandoned; marked failed\n", parent.EngagementID, id)
					terminalized = append(terminalized, id)
					v, _ = registry.Load(opts.RegistryRoot, id)
				}
			}
		}
		voices = append(voices, v)
	}
	entry.TerminalizedVoices = terminalized

	if parent.GateClaimedBy != nil && parent.GateClaimedAt != nil {
		claimedAt, perr := time.Parse(time.RFC3339, *parent.GateClaimedAt)
		// The claimant is a voice row, or the `peer hire finish` sentinel
		// (no row at all — harvest fix 2026-09-06). A claimant that has no
		// row cannot be shown alive by its row, so only the age threshold
		// below gates presuming it dead; a voice-row claimant must also be
		// terminal, since a still-invoking claimant is by definition not
		// past its own harvest yet.
		claimantRow, cerr := registry.Load(opts.RegistryRoot, *parent.GateClaimedBy)
		claimantTerminal := cerr != nil || claimantRow.State.Terminal()
		if perr == nil && claimantTerminal && now.Sub(claimedAt) > opts.GateClaimedDeadAfter {
			claimedBy, claimedAtStamp := *parent.GateClaimedBy, *parent.GateClaimedAt
			if _, uerr := registry.Update(opts.RegistryRoot, parent.EngagementID, func(p *registry.Row) error {
				if p.State != registry.StateInvoking || p.GateClaimedBy == nil || *p.GateClaimedBy != claimedBy || p.GateClaimedAt == nil || *p.GateClaimedAt != claimedAtStamp {
					return errParentSweepRaced
				}
				p.State = registry.StateError
				return nil
			}); uerr != nil {
				entry.Outcome = ParentSweepSkipped
				entry.Detail = fmt.Sprintf("gate run by %s never finished; could not mark the hire failed: %v", *parent.GateClaimedBy, uerr)
				return entry
			}
			names := make([]string, 0, len(voices))
			for _, v := range voices {
				names = append(names, v.EngagementID)
			}
			reason := fmt.Sprintf("hire %s: gate run by %s started at %s and never finished; voices: %v",
				parent.EngagementID, *parent.GateClaimedBy, *parent.GateClaimedAt, names)
			releaseParentBead(opts, parent, reason)
			entry.Outcome = ParentSweepClaimantDead
			entry.Detail = reason
			return entry
		}
		entry.Outcome = ParentSweepStillRunning
		entry.Detail = "gate still running"
		return entry
	}

	allTerminal := true
	successCount := 0
	names := make([]string, 0, len(voices))
	for _, v := range voices {
		names = append(names, v.EngagementID)
		if !v.State.Terminal() {
			allTerminal = false
		}
		if v.State == registry.StateIdle {
			successCount++
		}
	}
	if !allTerminal {
		entry.Outcome = ParentSweepStillRunning
		if len(terminalized) > 0 {
			entry.Outcome = ParentSweepVoiceTerminalized
		}
		entry.Detail = "voices still running"
		return entry
	}

	if successCount == 0 {
		if _, uerr := registry.Update(opts.RegistryRoot, parent.EngagementID, func(p *registry.Row) error {
			// A voice worker or `peer hire finish` may have claimed the
			// election since this sweep's snapshot. The claimant owns the
			// terminal write then.
			if p.State != registry.StateInvoking || p.GateClaimedBy != nil {
				return errParentSweepRaced
			}
			p.State = registry.StateError
			return nil
		}); uerr != nil {
			entry.Outcome = ParentSweepSkipped
			entry.Detail = fmt.Sprintf("every voice failed; could not mark the hire failed: %v", uerr)
			return entry
		}
		reason := fmt.Sprintf("hire %s: all %d voice(s) failed: %v", parent.EngagementID, len(voices), names)
		releaseParentBead(opts, parent, reason)
		entry.Outcome = ParentSweepAllAbandonedErrored
		entry.Detail = reason
		return entry
	}

	detail := fmt.Sprintf("%s has %d finished voice(s) and no winner: peer hire finish %s", parent.EngagementID, successCount, parent.EngagementID)
	fmt.Fprintf(opts.Stderr, "peer hire reap: kept %s\n", detail)
	entry.Outcome = ParentSweepPreservedElectable
	entry.Detail = detail
	return entry
}

var errParentSweepRaced = errors.New("reaper: row changed since the sweep read it")

func releaseParentBead(opts ParentSweepOptions, parent *registry.Row, reason string) {
	if parent.BeadID == nil || parent.SkipsSharedLedger() {
		fmt.Fprintf(opts.Stderr, "peer hire reap: %s\n", reason)
		return
	}
	if opts.Bead == nil {
		fmt.Fprintf(opts.Stderr, "peer hire reap: %s (bead %s not released: bd was not available)\n", reason, *parent.BeadID)
		return
	}
	actor := opts.BeadActor
	if parent.BeadActor != "" {
		actor = parent.BeadActor
	}
	if err := opts.Bead.Release(context.Background(), *parent.BeadID, actor, reason); err != nil {
		fmt.Fprintf(opts.Stderr, "peer hire reap: %s (bead %s not released: %v)\n", reason, *parent.BeadID, err)
		return
	}
	fmt.Fprintf(opts.Stderr, "peer hire reap: %s (bead %s released)\n", reason, *parent.BeadID)
}
