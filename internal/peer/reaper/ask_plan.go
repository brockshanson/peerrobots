package reaper

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

// AskPlanSweepOptions configures SweepAskPlans.
type AskPlanSweepOptions struct {
	RegistryRoot string
	LeaseDir     string // defaults to RegistryRoot
	Probe        supervisor.PidProbe
	Host         string
	Now          func() time.Time
	Stderr       *os.File
	loadRow      func(root, engagementID string) (*registry.Row, error)
}

// AskPlanSweepEntry is one ask-plan parent's disposition this sweep.
type AskPlanSweepEntry struct {
	ParentEngagementID string
	// Settled is the parent's new state when this sweep settled it, else "".
	Settled              string
	TerminalizedChildren []string
}

// AskPlanSweepResult summarizes one pass.
type AskPlanSweepResult struct {
	Visited int
	Entries []AskPlanSweepEntry
	Errors  []AskPlanSweepError
}

// AskPlanSweepError is one registry row the sweep could not load.
type AskPlanSweepError struct {
	EngagementID string
	Err          string
}

var errAskPlanSweepRaced = errors.New("reaper: ask-plan row changed since the sweep read it")

// SweepAskPlans settles ask-plan parents that no process will ever settle.
// A crash between minting the plan and
// starting its workers, or a foreground multi-ask killed mid-run, left the
// parent invoking and its children minting or invoking forever: the hire
// parent sweep skips ParentKind=="ask", and only a child's own harvest,
// FailAskStart or ask kill ever settled the parent.
//
// It reuses the lease evaluation `peer status` reports as lease_state. A
// child is failed only on an ABANDONED verdict from this host, re-checked
// under the child's row lock. The parent is then settled from its children
// exactly as a child's own harvest would: idle if any child is idle, error
// otherwise, and only while it is still invoking.
func SweepAskPlans(opts AskPlanSweepOptions) (*AskPlanSweepResult, error) {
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
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	if opts.loadRow == nil {
		opts.loadRow = registry.LoadForReading
	}
	if opts.Host == "" {
		h, err := os.Hostname()
		if err != nil {
			return nil, fmt.Errorf("reaper: ask-plan sweep: hostname: %w", err)
		}
		opts.Host = h
	}
	entries, err := os.ReadDir(opts.RegistryRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return &AskPlanSweepResult{}, nil
		}
		return nil, fmt.Errorf("reaper: ask-plan sweep: read %s: %w", opts.RegistryRoot, err)
	}
	result := &AskPlanSweepResult{}
	now := opts.Now()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !registry.IsRowFileName(name) {
			continue
		}
		id := name[:len(name)-len(".json")]
		parent, err := opts.loadRow(opts.RegistryRoot, id)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			detail := fmt.Sprintf("load: %v", err)
			result.Errors = append(result.Errors, AskPlanSweepError{EngagementID: id, Err: detail})
			fmt.Fprintf(opts.Stderr, "peer reap: could not read %s: %v\n", id, err)
			continue
		}
		if parent.ParentKind != "ask" || parent.State != registry.StateInvoking {
			continue
		}
		result.Visited++
		if err := parent.RefuseChange(); err != nil {
			fmt.Fprintf(opts.Stderr, "peer reap: kept %s: %v\n", id, err)
			continue
		}
		entry := sweepOneAskPlan(opts, parent, now)
		if entry.Settled != "" || len(entry.TerminalizedChildren) > 0 {
			result.Entries = append(result.Entries, entry)
		}
	}
	return result, nil
}

func sweepOneAskPlan(opts AskPlanSweepOptions, parent *registry.Row, now time.Time) AskPlanSweepEntry {
	entry := AskPlanSweepEntry{ParentEngagementID: parent.EngagementID}
	settled, success := true, false
	for _, id := range parent.VoiceEngagementIDs {
		child, err := registry.LoadForReading(opts.RegistryRoot, id)
		if errors.Is(err, fs.ErrNotExist) && registry.PanelSynthesisSkipped(opts.RegistryRoot, parent.EngagementID) {
			continue
		}
		if err != nil {
			fmt.Fprintf(opts.Stderr, "peer reap: panel %s: could not read voice %s: %v\n", parent.EngagementID, id, err)
			return entry
		}
		if child.State == registry.StateMinting || child.State == registry.StateInvoking {
			if !askChildAbandoned(opts, child, now) {
				settled = false
				continue
			}
			snap := child.State
			updated, uerr := registry.Update(opts.RegistryRoot, id, func(r *registry.Row) error {
				if r.State != snap {
					return errAskPlanSweepRaced
				}
				r.State = registry.StateError
				return nil
			})
			if uerr != nil {
				settled = false
				continue
			}
			fmt.Fprintf(opts.Stderr, "peer reap: panel %s: voice %s was abandoned (state=%s); marked failed\n", parent.EngagementID, id, snap)
			entry.TerminalizedChildren = append(entry.TerminalizedChildren, id)
			child = updated
		}
		if child.State == registry.StateIdle {
			success = true
		}
	}
	if !settled {
		return entry
	}
	target := registry.StateError
	if success {
		target = registry.StateIdle
	}
	if _, err := registry.Update(opts.RegistryRoot, parent.EngagementID, func(r *registry.Row) error {
		if r.State != registry.StateInvoking {
			return errAskPlanSweepRaced
		}
		r.State = target
		return nil
	}); err == nil {
		entry.Settled = string(target)
		fmt.Fprintf(opts.Stderr, "peer reap: panel %s settled as %s\n", parent.EngagementID, target)
	}
	return entry
}

func askChildAbandoned(opts AskPlanSweepOptions, row *registry.Row, now time.Time) bool {
	lease, err := supervisor.LoadLease(opts.LeaseDir, row.EngagementID)
	if err != nil {
		return false
	}
	if lease == nil && row.State == registry.StateMinting {
		verdict, _ := supervisor.EvaluateMintingWithoutLease(row, now, opts.Probe, opts.Host)
		return verdict == supervisor.StateAbandoned
	}
	leaseRow := row
	if row.State == registry.StateMinting {
		c := *row
		c.State = registry.StateInvoking
		leaseRow = &c
	}
	return supervisor.Evaluate(leaseRow, lease, now, opts.Probe, opts.Host) == supervisor.StateAbandoned
}
