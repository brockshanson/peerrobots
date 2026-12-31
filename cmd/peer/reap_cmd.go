// reap_cmd.go implements `peer reap` (and its alias `peer hire reap`): reclaim
// hire worktrees whose work is provably safe elsewhere, then sweep parent rows
// and ask plans. --dry-run only lists verdicts and sizes.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/reporoot"
)

type reapArgs struct {
	DryRun bool
	Force  bool
	JSON   bool
}

type reapJSONArchive struct {
	BundlePath     string `json:"bundle_path,omitempty"`
	BundleSHA256   string `json:"bundle_sha256,omitempty"`
	ContainedIn    string `json:"contained_in,omitempty"`
	ContainedInOID string `json:"contained_in_oid,omitempty"`
	TarPath        string `json:"tar_path"`
	TarSHA256      string `json:"tar_sha256"`
}

type reapJSONEntry struct {
	EngagementID string           `json:"engagement_id"`
	Path         string           `json:"path"`
	SizeBytes    int64            `json:"size_bytes"`
	Branch       *string          `json:"branch"`
	Verdict      string           `json:"verdict"`
	ReasonCode   string           `json:"reason_code"`
	Reason       string           `json:"reason"`
	Archive      *reapJSONArchive `json:"archive"`
}

type reapJSONSweep struct {
	Visited int `json:"visited"`
}

type reapJSONStrandedEntry struct {
	EngagementID string `json:"engagement_id"`
	Reason       string `json:"reason"`
}

type reapJSONStrandedSweep struct {
	Visited      int                     `json:"visited"`
	Terminalized []reapJSONStrandedEntry `json:"terminalized"`
}

type reapJSONTotals struct {
	Removed          int   `json:"removed"`
	WouldRemove      int   `json:"would_remove"`
	Kept             int   `json:"kept"`
	Skipped          int   `json:"skipped"`
	ReclaimedBytes   int64 `json:"reclaimed_bytes"`
	ReclaimableBytes int64 `json:"reclaimable_bytes"`
}

type reapJSONError struct {
	Sweep        string `json:"sweep"`
	EngagementID string `json:"engagement_id"`
	Detail       string `json:"detail"`
}

type reapJSON struct {
	Kind          string                 `json:"kind"`
	DryRun        bool                   `json:"dry_run"`
	Force         bool                   `json:"force"`
	Entries       []reapJSONEntry        `json:"entries"`
	Totals        reapJSONTotals         `json:"totals"`
	ParentSweep   *reapJSONSweep         `json:"parent_sweep"`
	AskPlanSweep  *reapJSONSweep         `json:"ask_plan_sweep"`
	StrandedSweep *reapJSONStrandedSweep `json:"stranded_sweep"`
	Errors        []reapJSONError        `json:"errors"`
}

func (r *reapJSON) addSweepError(sweep, engagementID, detail string) {
	r.Errors = append(r.Errors, reapJSONError{Sweep: sweep, EngagementID: engagementID, Detail: detail})
}

func parseReapArgs(args []string) (reapArgs, error) {
	var parsed reapArgs
	for _, arg := range args {
		var flag *bool
		switch arg {
		case "--dry-run":
			flag = &parsed.DryRun
		case "--force":
			flag = &parsed.Force
		case "--json":
			flag = &parsed.JSON
		default:
			return reapArgs{}, fmt.Errorf("unknown argument %q", arg)
		}
		if *flag {
			return reapArgs{}, fmt.Errorf("%s may be given only once", arg)
		}
		*flag = true
	}
	return parsed, nil
}

func reapVerdict(outcome reaper.WorktreeReapOutcome) string {
	switch outcome {
	case reaper.WorktreeReapRemoved:
		return "removed"
	case reaper.WorktreeReapWouldRemove:
		return "would_remove"
	case reaper.WorktreeReapPreserved:
		return "kept"
	}
	return "skipped"
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func reapFail(stdout, stderr *os.File, verb string, asJSON bool, code, context string, err error) {
	message := reportCLIError(stderr, verb, context, err)
	if asJSON {
		writeAskCLIError(stdout, code, message, "")
	}
}

func runReap(verb string, args []string, stdout, stderr *os.File) int {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			verbUsage(stdout, "reap")
			return exitOK
		}
	}
	parsed, err := parseReapArgs(args)
	if err != nil {
		reapFail(stdout, stderr, verb, hasJSONFlag(args), "usage_error", "usage", err)
		return exitUsage
	}
	getenv := os.Getenv
	rowLoadFailed := false
	repoRoot, err := reporoot.ResolveStrict()
	if err != nil {
		reapFail(stdout, stderr, verb, parsed.JSON, "transaction_failed", "resolve repo root", err)
		return exitTransactionError
	}
	sweep := reaper.WorktreeReapOptions{
		RepoRoot:     repoRoot,
		WorktreeRoot: worktreeRootFromEnv(getenv),
		RegistryRoot: registryRootFromEnv(getenv),
		ArchiveRoot:  archiveRootFromEnv(getenv),
		BaseRef:      getenv("PEER_HIRE_REAP_BASE_REF"),
		DryRun:       parsed.DryRun,
		Force:        parsed.Force,
	}
	result, err := reaper.ReapEngagementWorktrees(context.Background(), sweep)
	if moved := gemini.OutsideTemp(sweep.WorktreeRoot, getenv); err == nil && moved != sweep.WorktreeRoot {
		sweep.WorktreeRoot = moved
		var more *reaper.WorktreeReapResult
		if more, err = reaper.ReapEngagementWorktrees(context.Background(), sweep); err == nil {
			result.Add(more)
		}
	}
	if err != nil {
		reapFail(stdout, stderr, verb, parsed.JSON, "transaction_failed", "command failed", err)
		return exitTransactionError
	}
	out := reapJSON{Kind: "reap", DryRun: parsed.DryRun, Force: parsed.Force, Entries: make([]reapJSONEntry, 0, len(result.Entries)), Errors: make([]reapJSONError, 0)}
	out.Totals = reapJSONTotals{Removed: result.Removed, WouldRemove: result.WouldRemove, Kept: result.Preserved, Skipped: result.Skipped, ReclaimedBytes: result.ReclaimedBytes, ReclaimableBytes: result.ReclaimableBytes}
	for _, e := range result.Entries {
		entry := reapJSONEntry{EngagementID: e.EngagementID, Path: e.Path, SizeBytes: e.SizeBytes, Verdict: reapVerdict(e.Outcome), ReasonCode: e.Code, Reason: e.Reason}
		if entry.ReasonCode == "" {
			entry.ReasonCode = "error"
		}
		if e.Branch != "" {
			branch := e.Branch
			entry.Branch = &branch
		}
		if e.Archive != nil {
			entry.Archive = &reapJSONArchive{BundlePath: e.Archive.BundlePath, BundleSHA256: e.Archive.BundleSHA256, ContainedIn: e.Archive.ContainedIn, ContainedInOID: e.Archive.ContainedInOID, TarPath: e.Archive.TarPath, TarSHA256: e.Archive.TarSHA256}
		}
		out.Entries = append(out.Entries, entry)
		if !parsed.JSON {
			writeReapEntry(stdout, entry)
		}
	}
	if !parsed.JSON {
		writeReapTotals(stdout, result, parsed.DryRun)
	}
	if !parsed.DryRun {
		parentResult, perr := reaper.SweepParentedHires(reaper.ParentSweepOptions{
			RegistryRoot: registryRootFromEnv(getenv), Stderr: stderr,
			Bead: bead.CLIRunner{}, LocalOnly: getenv("PEER_HIRE_NO_BEAD") == "1",
		})
		if perr != nil {
			reapFail(stdout, stderr, verb, parsed.JSON, "transaction_failed", "parent sweep", perr)
			return exitTransactionError
		}
		for _, e := range parentResult.Entries {
			switch e.Outcome {
			case reaper.ParentSweepClaimantDead, reaper.ParentSweepAllAbandonedErrored:
				if !parsed.JSON {
					fmt.Fprintf(stdout, "closed %s: %s\n", e.ParentEngagementID, e.Detail)
				}
			case reaper.ParentSweepLoadError:
				rowLoadFailed = true
				out.addSweepError("parent", e.ParentEngagementID, e.Detail)
				if !parsed.JSON {
					fmt.Fprintf(stdout, "unreadable %s: %s\n", e.ParentEngagementID, e.Detail)
				}
			}
		}
		out.ParentSweep = &reapJSONSweep{Visited: parentResult.Visited}
		askResult, aerr := reaper.SweepAskPlans(reaper.AskPlanSweepOptions{RegistryRoot: registryRootFromEnv(getenv), Stderr: stderr})
		if aerr != nil {
			reapFail(stdout, stderr, verb, parsed.JSON, "transaction_failed", "ask-plan sweep", aerr)
			return exitTransactionError
		}
		for _, e := range askResult.Entries {
			if !parsed.JSON && e.Settled != "" {
				fmt.Fprintf(stdout, "settled %s: %s\n", e.ParentEngagementID, e.Settled)
			}
		}
		for _, e := range askResult.Errors {
			out.addSweepError("ask_plan", e.EngagementID, e.Err)
			if !parsed.JSON {
				fmt.Fprintf(stdout, "unreadable %s: %s\n", e.EngagementID, e.Err)
			}
		}
		out.AskPlanSweep = &reapJSONSweep{Visited: askResult.Visited}
		if len(askResult.Errors) > 0 {
			rowLoadFailed = true
		}
		strandedResult, serr := reaper.SweepStrandedInvocations(reaper.StrandedInvocationSweepOptions{
			RegistryRoot: registryRootFromEnv(getenv), LeaseDir: registryRootFromEnv(getenv), EnvelopeRoot: envelopeRootFromEnv(getenv), BlobRoot: blobRootFromEnv(getenv), Stderr: stderr,
		})
		if serr != nil {
			reapFail(stdout, stderr, verb, parsed.JSON, "transaction_failed", "stranded invocation sweep", serr)
			return exitTransactionError
		}
		stranded := &reapJSONStrandedSweep{Visited: strandedResult.Visited, Terminalized: make([]reapJSONStrandedEntry, 0, len(strandedResult.Terminalized))}
		for _, entry := range strandedResult.Terminalized {
			stranded.Terminalized = append(stranded.Terminalized, reapJSONStrandedEntry{EngagementID: entry.EngagementID, Reason: entry.Reason})
			if !parsed.JSON {
				fmt.Fprintf(stdout, "closed %s: %s\n", entry.EngagementID, entry.Reason)
			}
		}
		for _, sweepErr := range strandedResult.Errors {
			out.addSweepError("stranded", sweepErr.EngagementID, sweepErr.Err)
			if !parsed.JSON {
				fmt.Fprintf(stdout, "unreadable %s: %s\n", sweepErr.EngagementID, sweepErr.Err)
			}
		}
		out.StrandedSweep = stranded
		if len(strandedResult.Errors) > 0 {
			rowLoadFailed = true
		}
	}
	if parsed.JSON {
		if err := json.NewEncoder(stdout).Encode(out); err != nil {
			reportCLIError(stderr, verb, "encode", err)
			return exitTransactionError
		}
	}
	if rowLoadFailed {
		return exitTransactionError
	}
	return exitOK
}
