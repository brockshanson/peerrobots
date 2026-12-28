// Package reaper implements the registry-reconciliation collectors,
// scoped in this slice to exactly archiving a competing-hire loser. It
// never destroys a worktree or branch — destruction stays behind the
// worktree package's explicit --destructive gate, which nothing in this
// package calls.
package reaper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/harness"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

// ArchiveLoserResult is what the caller needs to print/log/record.
type ArchiveLoserResult struct {
	Bundle worktree.Archive
}

// ArchiveLoserIn preserves a non-winning hire voice's worktree (git bundle +
// tarball, both existence-verified — worktree.Do's contract) and marks its
// registry row retired with the given reason. It does NOT remove the
// worktree or delete the branch: archiving is permitted without
// confirmation, but removal is gated separately and out of scope for
// "archived by the reaper".
//
// The caller-supplied row (hire.go's HireVoice.Row is the widest
// cross-process exposure window in the tree — held from mint through
// every sibling voice's provider call and the judge's gate.Pick) is used
// ONLY to read Workdir/Seat before the archive step; the retirement WRITE
// goes through registry.Update against the CURRENT on-disk row, under
// registry's per-engagement lock, so a concurrent writer's change (a
// finished ask/nudge turn, a promote) landing during the archive's git/tar
// work is not silently reverted by this call's stale snapshot the way
// registry.Save would revert it.
func ArchiveLoserIn(ctx context.Context, repoRoot, registryRoot, archiveRoot string, row *registry.Row, reason string) (*ArchiveLoserResult, error) {
	if row.Workdir == nil || *row.Workdir == "" {
		return nil, fmt.Errorf("reaper: row %s has no workdir to archive", row.EngagementID)
	}
	branch := worktree.BranchName(row.Seat, row.EngagementID)
	archive, err := worktree.DoIn(ctx, repoRoot, *row.Workdir, branch, archiveRoot, row.EngagementID)
	if err != nil {
		return nil, fmt.Errorf("reaper: archive %s: %w", row.EngagementID, err)
	}

	reasonCopy := reason
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := registry.Update(registryRoot, row.EngagementID, func(r *registry.Row) error {
		r.State = registry.StateRetired
		r.RetireReason = &reasonCopy
		r.RetiredAt = &now
		return nil
	}); err != nil {
		return nil, fmt.Errorf("reaper: save retired row %s (archive already written to %s, %s): %w",
			row.EngagementID, archive.BundlePath, archive.TarPath, err)
	}

	return &ArchiveLoserResult{Bundle: archive}, nil
}

const (
	// DefaultWorkflowDeadAfter: a parent transcript mtime older than this
	// threshold, together with an absent task output, is the liveness
	// evidence for a dead Workflow session.
	DefaultWorkflowDeadAfter = 60 * time.Minute
	// DefaultUnenrichedWorkflowAgeFloor prevents a rare missing-enrichment row
	// from being terminalized solely because its parent transcript is old.
	DefaultUnenrichedWorkflowAgeFloor = 2 * time.Hour
)

// WorkflowSweepOptions configures the Workflow-boundary terminal reaper. The
// caller owns cadence; this package only applies the measured evidence ladder.
type WorkflowSweepOptions struct {
	RegistryRoot        string
	BlobRoot            string
	EnvelopeRoot        string
	LogDir              string
	WorkflowPendingRoot string
	RunID               string
	DeadAfter           time.Duration
	UnenrichedAgeFloor  time.Duration
	Now                 func() time.Time
}

// WorkflowSweepResult summarizes all rows observed by one pass.
type WorkflowSweepResult struct {
	Visited         int
	Captured        int
	FailedFast      int
	FailedOrphaned  int
	LeftOpen        int
	AlreadyTerminal int
	// Errors names each boundary this pass could not process.
	Errors []WorkflowSweepError
}

// WorkflowSweepError is one boundary the sweep could not process.
type WorkflowSweepError struct {
	EngagementID string
	Err          string
}

// SweepWorkflowBoundaries applies the four-rung Workflow evidence ladder.
// It deliberately does not parse a parent transcript: the transcript is only
// a C3 mtime liveness signal and an error-detail pointer for a fast failure.
func SweepWorkflowBoundaries(opts WorkflowSweepOptions) (*WorkflowSweepResult, error) {
	if opts.RegistryRoot == "" {
		opts.RegistryRoot = registry.DefaultRoot
	}
	if opts.DeadAfter == 0 {
		opts.DeadAfter = DefaultWorkflowDeadAfter
	}
	if opts.UnenrichedAgeFloor == 0 {
		opts.UnenrichedAgeFloor = DefaultUnenrichedWorkflowAgeFloor
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	entries, err := harness.ListWorkflowPending(opts.WorkflowPendingRoot)
	if err != nil {
		return nil, err
	}
	result := &WorkflowSweepResult{}
	for _, entry := range entries {
		row, err := registry.Load(opts.RegistryRoot, entry.EngagementID)
		if err != nil {
			result.Errors = append(result.Errors, WorkflowSweepError{EngagementID: entry.EngagementID, Err: fmt.Sprintf("load: %v", err)})
			continue
		}
		if row.State != registry.StateInvoking {
			result.AlreadyTerminal++
			continue
		}
		result.Visited++
		outcome, err := sweepWorkflowBoundary(opts, entry)
		if err != nil {
			result.Errors = append(result.Errors, WorkflowSweepError{EngagementID: entry.EngagementID, Err: err.Error()})
			continue
		}
		switch outcome {
		case workflowSweepCaptured:
			result.Captured++
		case workflowSweepFailedFast:
			result.FailedFast++
		case workflowSweepFailedOrphaned:
			result.FailedOrphaned++
		case workflowSweepLeftOpen:
			result.LeftOpen++
		}
	}
	return result, nil
}

type workflowSweepOutcome string

const (
	workflowSweepCaptured       workflowSweepOutcome = "captured"
	workflowSweepFailedFast     workflowSweepOutcome = "failed_fast"
	workflowSweepFailedOrphaned workflowSweepOutcome = "failed_orphaned"
	workflowSweepLeftOpen       workflowSweepOutcome = "left_open"
)

func sweepWorkflowBoundary(opts WorkflowSweepOptions, entry harness.WorkflowPendingEntry) (workflowSweepOutcome, error) {
	if entry.TaskID == "" || entry.TranscriptDir == "" {
		dead, err := workflowSessionDead(entry.TranscriptPath, opts.Now(), opts.DeadAfter)
		if err != nil {
			return "", err
		}
		oldEnough, err := workflowEntryOlderThan(entry.MintedAt, opts.Now(), opts.UnenrichedAgeFloor)
		if err != nil {
			return "", err
		}
		if !dead || !oldEnough {
			return workflowSweepLeftOpen, nil
		}
		_, err = harness.FinalizeReapedWorkflowBoundary(harness.WorkflowReapOptions{
			Entry:               entry,
			RegistryRoot:        opts.RegistryRoot,
			BlobRoot:            opts.BlobRoot,
			EnvelopeRoot:        opts.EnvelopeRoot,
			LogDir:              opts.LogDir,
			WorkflowPendingRoot: opts.WorkflowPendingRoot,
			RunID:               opts.RunID,
			ReasonCode:          "orphaned_dead_session",
			Reason:              "Workflow boundary was never enriched and its parent transcript exceeded the dead-session threshold",
			TranscriptPath:      entry.TranscriptPath,
			ReapEvidence:        "unenriched_boundary_dead_session_after_age_floor",
		})
		if err != nil {
			return "", err
		}
		return workflowSweepFailedOrphaned, nil
	}

	outputPath := workflowTaskOutputPath(entry)
	data, err := os.ReadFile(outputPath)
	if err == nil {
		if len(data) == 0 {
			_, err := harness.FinalizeReapedWorkflowBoundary(harness.WorkflowReapOptions{
				Entry:               entry,
				RegistryRoot:        opts.RegistryRoot,
				BlobRoot:            opts.BlobRoot,
				EnvelopeRoot:        opts.EnvelopeRoot,
				LogDir:              opts.LogDir,
				WorkflowPendingRoot: opts.WorkflowPendingRoot,
				RunID:               opts.RunID,
				ReasonCode:          "workflow_failed_fast",
				Reason:              "Workflow task output exists but is zero bytes; see transcript_path for failure detail",
				TranscriptPath:      entry.TranscriptPath,
				ReapEvidence:        "zero_byte_task_output",
			})
			if err != nil {
				return "", err
			}
			return workflowSweepFailedFast, nil
		}
		spend, err := workflowOutputSpend(data)
		if err != nil {
			return "", fmt.Errorf("reaper: parse workflow output %s: %w", outputPath, err)
		}
		_, err = harness.FinalizeReapedWorkflowBoundary(harness.WorkflowReapOptions{
			Entry:               entry,
			RegistryRoot:        opts.RegistryRoot,
			BlobRoot:            opts.BlobRoot,
			EnvelopeRoot:        opts.EnvelopeRoot,
			LogDir:              opts.LogDir,
			WorkflowPendingRoot: opts.WorkflowPendingRoot,
			RunID:               opts.RunID,
			Captured:            true,
			Artifact:            data,
			Spend:               spend,
			TranscriptPath:      entry.TranscriptPath,
			ReapEvidence:        "parseable_task_output",
		})
		if err != nil {
			return "", err
		}
		return workflowSweepCaptured, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("reaper: read workflow output %s: %w", outputPath, err)
	}
	dead, err := workflowSessionDead(entry.TranscriptPath, opts.Now(), opts.DeadAfter)
	if err != nil {
		return "", err
	}
	if !dead {
		return workflowSweepLeftOpen, nil
	}
	_, err = harness.FinalizeReapedWorkflowBoundary(harness.WorkflowReapOptions{
		Entry:               entry,
		RegistryRoot:        opts.RegistryRoot,
		BlobRoot:            opts.BlobRoot,
		EnvelopeRoot:        opts.EnvelopeRoot,
		LogDir:              opts.LogDir,
		WorkflowPendingRoot: opts.WorkflowPendingRoot,
		RunID:               opts.RunID,
		ReasonCode:          "orphaned_dead_session",
		Reason:              "Workflow task output is absent and the parent transcript exceeded the dead-session threshold",
		TranscriptPath:      entry.TranscriptPath,
		ReapEvidence:        "absent_task_output_dead_parent_transcript",
	})
	if err != nil {
		return "", err
	}
	return workflowSweepFailedOrphaned, nil
}

func workflowTaskOutputPath(entry harness.WorkflowPendingEntry) string {
	if entry.TranscriptDir != "" {
		sessionDir := filepath.Dir(filepath.Dir(filepath.Dir(entry.TranscriptDir)))
		return filepath.Join(sessionDir, "tasks", entry.TaskID+".output")
	}
	return filepath.Join(filepath.Dir(entry.TranscriptPath), "tasks", entry.TaskID+".output")
}

func workflowSessionDead(transcriptPath string, now time.Time, deadAfter time.Duration) (bool, error) {
	if transcriptPath == "" {
		return false, nil
	}
	info, err := os.Stat(transcriptPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("reaper: stat parent transcript %s: %w", transcriptPath, err)
	}
	return now.Sub(info.ModTime()) > deadAfter, nil
}

func workflowEntryOlderThan(mintedAt string, now time.Time, floor time.Duration) (bool, error) {
	when, err := time.Parse(time.RFC3339, mintedAt)
	if err != nil {
		return false, fmt.Errorf("reaper: parse workflow mint timestamp %q: %w", mintedAt, err)
	}
	return now.Sub(when) > floor, nil
}

func workflowOutputSpend(data []byte) (harness.WorkflowSpend, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var output map[string]interface{}
	if err := decoder.Decode(&output); err != nil {
		return harness.WorkflowSpend{}, err
	}
	progress, ok := output["workflowProgress"]
	if !ok {
		return harness.WorkflowSpend{}, nil
	}
	tokens, err := workflowProgressTokens(progress)
	if err != nil {
		return harness.WorkflowSpend{}, err
	}
	return harness.WorkflowSpend{SubagentTokens: &tokens}, nil
}

func workflowProgressTokens(value interface{}) (int64, error) {
	var total int64
	var visit func(interface{}) error
	visit = func(current interface{}) error {
		switch typed := current.(type) {
		case map[string]interface{}:
			for key, child := range typed {
				if key == "tokens" {
					number, ok := child.(json.Number)
					if !ok {
						return fmt.Errorf("workflowProgress tokens has type %T, want JSON number", child)
					}
					value, err := number.Int64()
					if err != nil {
						return err
					}
					total += value
					continue
				}
				if err := visit(child); err != nil {
					return err
				}
			}
		case []interface{}:
			for _, child := range typed {
				if err := visit(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := visit(value); err != nil {
		return 0, err
	}
	return total, nil
}
