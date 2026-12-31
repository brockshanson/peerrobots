// worktree_reap.go implements the symmetric cleanup half of the pattern
// worktree.Create/hire.go's hireOneVoice starts: a hire engagement mints
// a worktree and a branch, which must eventually be reclaimed once the
// engagement is harvested. This file walks the actual
// worktree directories on disk (not just registry rows — a stale worktree
// is a filesystem fact first) and, for each one whose owning engagement has
// reached a terminal, harvested state, archives it (same preserve-before-
// destroy contract as ArchiveLoserIn/worktree.Destroy) and removes it — or,
// when the worktree is dirty or its unmerged changes cannot be proved
// already landed on the harvest target, leaves it in place and reports why.
package reaper

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/standin"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

// WorktreeReapOptions configures one sweep over WorktreeRoot.
type WorktreeReapOptions struct {
	RepoRoot     string // git toplevel; required
	WorktreeRoot string
	RegistryRoot string
	ArchiveRoot  string
	// EnvelopeRoot is the durable harvest evidence. It is consulted only to
	// distinguish the engine's own assigned result artifact from operator
	// worktree content; it defaults to the shared state root's envelopes.
	EnvelopeRoot string
	BaseRef      string
	// DryRun reports each verdict and its size without changing anything.
	DryRun bool
	// Force also removes clean worktrees whose branch holds commits no other
	// local branch contains, after bundling the branch; dirty trees are never
	// removed.
	Force bool

	// Now / Probe / Host override the lease-eligibility check's inputs —
	// same injection seam as internal/peer/status.Options and
	// internal/peer/supervisor, so tests can drive the ladder
	// deterministically. Defaults: time.Now, supervisor.DefaultPidProbe,
	// os.Hostname().
	Now   func() time.Time
	Probe supervisor.PidProbe
	Host  string
}

// WorktreeReapOutcome names what happened to one worktree directory found on
// disk. A directory always gets exactly one outcome, never zero and never
// more than one — the caller's report is built by counting these.
type WorktreeReapOutcome string

const (
	// WorktreeReapRemoved: clean and merged or proved content-equivalent to BaseRef — archived,
	// then the worktree and branch were both destroyed.
	WorktreeReapRemoved WorktreeReapOutcome = "removed"
	// WorktreeReapPreserved: dirty content or unmerged commits found. Never
	// touched; the caller must be told loudly (O3), never just skipped.
	WorktreeReapPreserved WorktreeReapOutcome = "preserved"
	// WorktreeReapSkipped: the owning engagement is not eligible for reap
	// yet (still in flight) or ever (tenure=resumable, kept alive for
	// future nudges) — or its registry row could not be read at all, which
	// this sweep treats as "leave it alone", not "safe to remove".
	WorktreeReapSkipped WorktreeReapOutcome = "skipped"
	// WorktreeReapWouldRemove: a dry run found the worktree removable.
	WorktreeReapWouldRemove WorktreeReapOutcome = "would_remove"
)

// WorktreeReapEntry is one worktree directory's outcome.
type WorktreeReapEntry struct {
	EngagementID string
	Path         string
	Branch       string
	Outcome      WorktreeReapOutcome
	// Code is the stable reason: merged, no_commits, landed_content,
	// forced_unmerged, unmerged, dirty, live, unreadable, resumable or error.
	Code      string
	Reason    string
	SizeBytes int64
	Archive   *worktree.Archive
}

// WorktreeReapResult summarizes a full sweep.
type WorktreeReapResult struct {
	Entries          []WorktreeReapEntry
	Removed          int
	Preserved        int
	Skipped          int
	WouldRemove      int
	ReclaimedBytes   int64
	ReclaimableBytes int64
}

// Add joins the result of a second sweep.
func (r *WorktreeReapResult) Add(o *WorktreeReapResult) {
	r.Entries = append(r.Entries, o.Entries...)
	r.Removed += o.Removed
	r.Preserved += o.Preserved
	r.Skipped += o.Skipped
	r.WouldRemove += o.WouldRemove
	r.ReclaimedBytes += o.ReclaimedBytes
	r.ReclaimableBytes += o.ReclaimableBytes
}

// ReapEngagementWorktrees walks every directory directly under
// opts.WorktreeRoot, treating each directory name as an engagement_id (the
// convention worktree.Create uses), and reaps the ones that are safe to
// reap. It never fails the whole sweep over one bad entry: a per-entry
// error becomes a WorktreeReapSkipped with the error text as Reason, so one
// unreadable registry row cannot block reclaiming everything else.
func ReapEngagementWorktrees(ctx context.Context, opts WorktreeReapOptions) (*WorktreeReapResult, error) {
	if opts.RepoRoot == "" {
		return nil, fmt.Errorf("reaper: ReapEngagementWorktrees requires RepoRoot")
	}
	if opts.WorktreeRoot == "" {
		opts.WorktreeRoot = worktree.DefaultRoot
	}
	if opts.RegistryRoot == "" {
		opts.RegistryRoot = registry.DefaultRoot
	}
	if opts.ArchiveRoot == "" {
		opts.ArchiveRoot = worktree.DefaultArchiveRoot
	}
	if opts.EnvelopeRoot == "" {
		opts.EnvelopeRoot = stateroot.Path("envelopes")
	}
	if opts.BaseRef == "" {
		opts.BaseRef = "HEAD"
	}
	if err := worktree.UnsafeHistory(ctx, opts.RepoRoot); err != nil {
		return nil, fmt.Errorf("reaper: %w", err)
	}
	if opts.BaseRef == "HEAD" {
		if ref, err := reapGit(ctx, opts.RepoRoot, "symbolic-ref", "-q", "HEAD"); err == nil && ref != "" {
			opts.BaseRef = ref
		} else if oid, err := reapGit(ctx, opts.RepoRoot, "rev-parse", "--verify", "HEAD^{commit}"); err == nil {
			opts.BaseRef = oid
		}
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

	absWorktreeRoot := opts.WorktreeRoot
	if !filepath.IsAbs(absWorktreeRoot) {
		absWorktreeRoot = filepath.Join(opts.RepoRoot, absWorktreeRoot)
	}

	dirEntries, err := os.ReadDir(absWorktreeRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return &WorktreeReapResult{}, nil
		}
		return nil, fmt.Errorf("reaper: list worktree root %s: %w", absWorktreeRoot, err)
	}

	result := &WorktreeReapResult{}
	for _, de := range dirEntries {
		if !de.IsDir() {
			continue
		}
		engagementID := de.Name()
		path := filepath.Join(absWorktreeRoot, engagementID)
		entry := reapOne(ctx, opts, engagementID, path)
		result.Entries = append(result.Entries, entry)
		switch entry.Outcome {
		case WorktreeReapRemoved:
			result.Removed++
			result.ReclaimedBytes += entry.SizeBytes
		case WorktreeReapWouldRemove:
			result.WouldRemove++
			result.ReclaimableBytes += entry.SizeBytes
		case WorktreeReapPreserved:
			result.Preserved++
		default:
			result.Skipped++
		}
	}
	return result, nil
}

var reapInspectHook func()

var errWorktreeReapRaced = errors.New("reaper: row changed since the worktree reap read it")

func reapOne(ctx context.Context, opts WorktreeReapOptions, engagementID, path string) WorktreeReapEntry {
	entry := WorktreeReapEntry{EngagementID: engagementID, Path: path, SizeBytes: reapDirSize(path)}

	row, err := registry.Load(opts.RegistryRoot, engagementID)
	if err != nil {
		entry.Outcome, entry.Code = WorktreeReapSkipped, "unreadable"
		entry.Reason = fmt.Sprintf("record unreadable: %v", err)
		return entry
	}
	if preserveMCPCustody(opts.RegistryRoot, row) {
		if !row.State.Terminal() {
			entry.Outcome, entry.Code = WorktreeReapSkipped, "live"
			entry.Reason = fmt.Sprintf("still running over MCP (state=%s)", row.State)
			return entry
		}
		if why := reapMCPStopUnconfirmed(opts, row); why != "" {
			entry.Outcome, entry.Code, entry.Reason = WorktreeReapSkipped, "live", why
			return entry
		}
	}
	if _, mcp := registry.MCPAdmissionOf(row); !mcp && !opts.DryRun {
		// peer holds this lock until the reap ends, so a missing workdir under a free lock is one that a killed reap left.
		unlock, err := lockfile.Acquire(filepath.Join(opts.RegistryRoot, engagementID+".reap.lock"), 0)
		if err == nil {
			defer unlock()
			row, err = registry.Load(opts.RegistryRoot, engagementID)
		}
		if err == nil && row.Workdir == nil {
			row, err = registry.Update(opts.RegistryRoot, engagementID, func(r *registry.Row) error {
				if r.Workdir == nil {
					r.Workdir = &path
				}
				return nil
			})
		}
		if err != nil {
			entry.Outcome, entry.Code = WorktreeReapSkipped, "error"
			entry.Reason = fmt.Sprintf("another peer reap may be working on it; worktree kept: %v", err)
			return entry
		}
	}
	branch := worktree.BranchName(row.Seat, row.EngagementID)
	entry.Branch = branch

	switch row.State {
	case registry.StateMinting, registry.StateInvoking:
		// row.State alone cannot tell a live run from a supervisor that
		// died without ever writing a terminal state — a stuck row reads
		// "invoking" or "minting" forever either way.
		lease, lerr := supervisor.LoadLease(opts.RegistryRoot, engagementID)
		if lerr != nil {
			entry.Outcome, entry.Code = WorktreeReapSkipped, "live"
			entry.Reason = fmt.Sprintf("still running (state=%s); lease unreadable: %v", row.State, lerr)
			return entry
		}

		leaseState := supervisor.LeaseState("")
		mintEvidence := ""
		if lease == nil && row.State == registry.StateMinting {
			leaseState, mintEvidence = supervisor.EvaluateMintingWithoutLease(row, opts.Now(), opts.Probe, opts.Host)
		} else {
			leaseRow := row
			if row.State == registry.StateMinting {
				leaseRowCopy := *row
				leaseRowCopy.State = registry.StateInvoking
				leaseRow = &leaseRowCopy
			}
			leaseState = supervisor.Evaluate(leaseRow, lease, opts.Now(), opts.Probe, opts.Host)
		}
		if leaseState != supervisor.StateAbandoned {
			entry.Outcome, entry.Code = WorktreeReapSkipped, "live"
			entry.Reason = fmt.Sprintf("still running (state=%s, lease_state=%s", row.State, leaseState)
			if mintEvidence != "" {
				entry.Reason += fmt.Sprintf(", mint_evidence=%s", mintEvidence)
			}
			entry.Reason += ")"
			return entry
		}
		if mintEvidence != "" {
			entry.Reason = fmt.Sprintf("abandoned before it started (state=%s, mint_evidence=%s)", row.State, mintEvidence)
		} else {
			entry.Reason = fmt.Sprintf("abandoned (state=%s, lease_state=%s)", row.State, leaseState)
		}
	}
	if row.Tenure == "resumable" {
		entry.Outcome, entry.Code = WorktreeReapSkipped, "resumable"
		entry.Reason = "resumable with peer nudge"
		return entry
	}

	st, err := worktree.Inspect(ctx, opts.RepoRoot, path, branch, opts.BaseRef)
	if reapInspectHook != nil {
		reapInspectHook()
	}
	harvestedArtifact := false
	if st.Dirty {
		harvestedArtifact = isHarvestedArtifactOnly(path, row, opts.EnvelopeRoot, st.StatusOutput)
		if harvestedArtifact {
		} else {
			entry.Outcome, entry.Code = WorktreeReapPreserved, "dirty"
			entry.Reason = fmt.Sprintf("has local changes: %q", strings.TrimSpace(st.StatusOutput))
			return entry
		}
	}
	if err != nil {
		entry.Outcome, entry.Code = WorktreeReapSkipped, "error"
		entry.Reason = fmt.Sprintf("inspect failed: %v", err)
		return entry
	}
	var landing *worktree.LandingProof
	tip, candidates, why := reapMergeEvidence(ctx, opts, row, branch, st)
	proofBase, code := "", "unmerged"
	var proofErr error
	for _, c := range candidates {
		proof, err := worktree.ProveLanded(ctx, opts.RepoRoot, path, branch, c.base)
		if err == nil {
			landing, proofBase, code, why = proof, c.base, c.code, c.why
			break
		}
		proofErr = err
	}
	if code == "unmerged" && proofErr != nil {
		why += fmt.Sprintf("; landing unproved: %v", proofErr)
	}
	forced := false
	if code == "unmerged" && opts.Force {
		if err := reapCheckoutOnTip(ctx, opts.RepoRoot, path, branch, tip); err != nil {
			entry.Outcome, entry.Code, entry.Reason = WorktreeReapPreserved, "unmerged", why+"; --force refused: "+err.Error()
			return entry
		}
	}
	if code == "unmerged" {
		if !opts.Force {
			entry.Outcome, entry.Code, entry.Reason = WorktreeReapPreserved, "unmerged", why
			return entry
		}
		forced = true
		entry.Code = "forced_unmerged"
		entry.Reason = why + "; --force: the branch is bundled, then deleted"
	} else {
		entry.Code = code
		if entry.Reason != "" {
			why = entry.Reason + "; " + why
		}
		entry.Reason = why
	}
	if opts.DryRun {
		entry.Outcome = WorktreeReapWouldRemove
		return entry
	}

	snapState, snapTurns, snapWorkdir := row.State, row.Turns, ""
	if row.Workdir != nil {
		snapWorkdir = *row.Workdir
	}
	_, mcpRow := registry.MCPAdmissionOf(row)
	if mcpRow {
		current, err := registry.Load(opts.RegistryRoot, engagementID)
		if err != nil || current.State != snapState || current.Turns != snapTurns || current.Workdir == nil || *current.Workdir != snapWorkdir {
			entry.Outcome = WorktreeReapSkipped
			entry.Reason = fmt.Sprintf("changed during the reap; worktree kept: %v", errWorktreeReapRaced)
			return entry
		}
	} else if _, err := registry.Update(opts.RegistryRoot, engagementID, func(r *registry.Row) error {
		if r.State != snapState || r.Turns != snapTurns || r.Workdir == nil || *r.Workdir != snapWorkdir {
			return errWorktreeReapRaced
		}
		r.Workdir = nil
		if r.State == registry.StateMinting || r.State == registry.StateInvoking {
			r.State = registry.StateError
		}
		return nil
	}); err != nil {
		entry.Outcome = WorktreeReapSkipped
		entry.Reason = fmt.Sprintf("changed during the reap; worktree kept: %v", err)
		return entry
	}
	reserved := !mcpRow
	defer func() {
		if !reserved {
			return
		}
		if _, statErr := os.Stat(path); statErr != nil {
			return
		}
		_, _ = registry.Update(opts.RegistryRoot, engagementID, func(r *registry.Row) error {
			if r.Workdir == nil {
				w := snapWorkdir
				r.Workdir = &w
			}
			return nil
		})
	}()

	archive, err := worktree.DoIn(ctx, opts.RepoRoot, path, branch, opts.ArchiveRoot, engagementID)
	if err != nil {
		entry.Outcome = WorktreeReapSkipped
		entry.Reason = fmt.Sprintf("archive failed, worktree kept: %v", err)
		return entry
	}
	entry.Archive = &archive

	if harvestedArtifact {
		// Destroy's final authoritative-status gate correctly rejects every
		// dirty worktree. Re-check the artifact's exact path and harvested
		// digest after the archive exists, then remove only that already-CASed
		// engine residue so the same final gate still protects any concurrent
		// operator changes. If the proof no longer holds, leave the archived
		// worktree intact rather than treating a changed file as disposable.
		current, inspectErr := worktree.Inspect(ctx, opts.RepoRoot, path, branch, opts.BaseRef)
		if inspectErr != nil || !isHarvestedArtifactOnly(path, row, opts.EnvelopeRoot, current.StatusOutput) {
			entry.Outcome = WorktreeReapPreserved
			entry.Reason = "answer file changed after archiving; worktree kept"
			return entry
		}
		if err := os.Remove(harvestedArtifactPath(path, row.EngagementID)); err != nil {
			entry.Outcome = WorktreeReapSkipped
			entry.Reason = fmt.Sprintf("archived but could not remove the answer file: %v", err)
			return entry
		}
	}

	if forced {
		if heads, err := reapGit(ctx, opts.RepoRoot, "bundle", "list-heads", archive.BundlePath, "refs/heads/"+branch); err != nil || heads != tip+" refs/heads/"+branch {
			entry.Outcome = WorktreeReapSkipped
			entry.Reason = fmt.Sprintf("archived (bundle=%s) but the bundle does not hold %s at %s; worktree kept", archive.BundlePath, branch, tip)
			return entry
		}
		if reapForceHook != nil {
			reapForceHook("archived")
		}
		if err := reapCheckoutOnTip(ctx, opts.RepoRoot, path, branch, tip); err != nil {
			entry.Outcome = WorktreeReapSkipped
			entry.Reason = fmt.Sprintf("archived (bundle=%s) but the checkout moved after archiving (%v); worktree kept", archive.BundlePath, err)
			return entry
		}
		if err := worktree.RefuseHiddenOrDirty(ctx, opts.RepoRoot, path); err != nil {
			entry.Outcome = WorktreeReapSkipped
			entry.Reason = fmt.Sprintf("archived (bundle=%s) but the checkout changed after archiving (%v); worktree kept", archive.BundlePath, err)
			return entry
		}
		if err := worktree.Remove(ctx, opts.RepoRoot, path, worktree.RemoveOptions{}); err != nil {
			entry.Outcome = WorktreeReapSkipped
			entry.Reason = fmt.Sprintf("archived (bundle=%s tar=%s) but git refused to remove the worktree: %v", archive.BundlePath, archive.TarPath, err)
			return entry
		}
		reserved = false
		if reapForceHook != nil {
			reapForceHook("removed")
		}
		if list, err := reapGit(ctx, opts.RepoRoot, "worktree", "list", "--porcelain"); err != nil || strings.Contains(list+"\n", "branch refs/heads/"+branch+"\n") {
			entry.Outcome = WorktreeReapSkipped
			entry.Reason = fmt.Sprintf("archived (bundle=%s); worktree removed but %s is checked out elsewhere, so the branch is kept", archive.BundlePath, branch)
			return entry
		}
		if err := reapRefIsDirect(ctx, opts.RepoRoot, "refs/heads/"+branch); err != nil {
			entry.Outcome = WorktreeReapSkipped
			entry.Reason = fmt.Sprintf("archived (bundle=%s); worktree removed but %v, so it is kept", archive.BundlePath, err)
			return entry
		}
		pins, err := worktree.BundlePrerequisitePins(ctx, opts.RepoRoot, archive.BundlePath)
		if err != nil {
			entry.Outcome = WorktreeReapSkipped
			entry.Reason = fmt.Sprintf("archived (bundle=%s); worktree removed but %v, so %s is kept", archive.BundlePath, err, branch)
			return entry
		}
		if reapForceHook != nil {
			reapForceHook("pinned")
		}
		if err := reapDeleteWithPins(ctx, opts.RepoRoot, "refs/heads/"+branch, tip, pins); err != nil {
			entry.Outcome = WorktreeReapSkipped
			entry.Reason = fmt.Sprintf("archived (bundle=%s holds %s); worktree removed but %s moved from that tip, so it is kept: %v", archive.BundlePath, tip, branch, err)
			return entry
		}
		entry.Outcome = WorktreeReapRemoved
		entry.Reason += "; its files, ignored files included, are in " + archive.TarPath
		return entry
	}
	if reapForceHook != nil {
		reapForceHook("landed_archived")
	}
	if err := worktree.Destroy(ctx, opts.RepoRoot, path, branch, proofBase, worktree.DestroyOptions{Archive: archive, Landing: landing}); err != nil {
		entry.Outcome = WorktreeReapSkipped
		if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
			entry.Reason = fmt.Sprintf("archived (bundle=%s tar=%s); worktree removed but branch cleanup unconfirmed: %v", archive.BundlePath, archive.TarPath, err)
		} else {
			entry.Reason = fmt.Sprintf("archived (bundle=%s tar=%s) but destroy failed, worktree kept: %v", archive.BundlePath, archive.TarPath, err)
		}
		return entry
	}

	reserved = false
	entry.Outcome = WorktreeReapRemoved
	entry.Reason += "; its files, ignored files included, are in " + archive.TarPath
	return entry
}

func isHarvestedArtifactOnly(workdir string, row *registry.Row, envelopeRoot, status string) bool {
	if row == nil || row.State != registry.StateIdle {
		return false
	}
	artifactName := row.EngagementID + ".result"
	if status != "?? "+artifactName+"\n" {
		return false
	}
	artifactPath := harvestedArtifactPath(workdir, row.EngagementID)
	info, err := os.Lstat(artifactPath)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := seatfile.Read(workdir, filepath.Base(artifactPath))
	if err != nil {
		return false
	}
	env, err := envelope.LoadLatest(envelopeRoot, row.EngagementID)
	if err != nil || env.EngagementID != row.EngagementID || env.Status != envelope.StatusSuccess || env.Response == nil {
		return false
	}
	return env.Response.Bytes == int64(len(data)) && env.Response.SHA256 == hashutil.SHA256Hex(data)
}

func harvestedArtifactPath(workdir, engagementID string) string {
	return filepath.Join(workdir, engagementID+".result")
}

func reapGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := standin.Git(ctx, append([]string{"--no-optional-locks", "--no-replace-objects", "-c", seatfile.NoHooks, "-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_GRAFT_FILE="+os.DevNull, "GIT_NO_REPLACE_OBJECTS=1")
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

type reapCandidate struct{ base, code, why string }

func reapMergeEvidence(ctx context.Context, opts WorktreeReapOptions, row *registry.Row, branch string, st worktree.Status) (string, []reapCandidate, string) {
	ref := "refs/heads/" + branch
	tip, err := reapGit(ctx, opts.RepoRoot, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", nil, fmt.Sprintf("branch %s is unreadable: %v", branch, err)
	}
	var candidates []reapCandidate
	recorded := opts.BaseRef
	if admission, ok := registry.MCPAdmissionOf(row); ok && admission.Execution.BaseCommit != "" {
		recorded = admission.Execution.BaseCommit
	}
	if count, err := reapGit(ctx, opts.RepoRoot, "rev-list", "--count", "--end-of-options", recorded+".."+tip); err == nil && count == "0" {
		candidates = append(candidates, reapCandidate{recorded, "no_commits", fmt.Sprintf("no commits beyond its base %s", recorded)})
	}
	if refs, err := worktree.DirectNonHireBranches(ctx, opts.RepoRoot, tip); err == nil && len(refs) > 0 {
		candidates = append(candidates, reapCandidate{refs[0][0], "merged", fmt.Sprintf("tip %s is on %s", tip, refs[0][0])})
	}
	if st.AheadOfBase == 0 {
		candidates = append(candidates, reapCandidate{opts.BaseRef, "merged", fmt.Sprintf("tip %s is on %s", tip, opts.BaseRef)})
	}
	nearest, ahead := opts.BaseRef, st.AheadOfBase
	if refs, err := worktree.DirectNonHireBranches(ctx, opts.RepoRoot, ""); err == nil {
		for _, ref := range refs {
			candidate := ref[0]
			out, err := reapGit(ctx, opts.RepoRoot, "rev-list", "--count", "--end-of-options", candidate+".."+tip)
			if n, convErr := strconv.Atoi(out); err == nil && convErr == nil && n < ahead {
				nearest, ahead = candidate, n
			}
		}
	}
	candidates = append(candidates, reapCandidate{opts.BaseRef, "landed_content", fmt.Sprintf("%d commit(s) not on %s, but their content is", st.AheadOfBase, opts.BaseRef)})
	if nearest != opts.BaseRef {
		candidates = append(candidates, reapCandidate{nearest, "landed_content", fmt.Sprintf("%d commit(s) beyond %s, but their content is there", ahead, nearest)})
	}
	return tip, candidates, fmt.Sprintf("%d commit(s) beyond %s, the nearest local branch", ahead, nearest)
}

var reapForceHook func(step string)

func reapRefIsDirect(ctx context.Context, repoRoot, ref string) error {
	cmd := standin.Git(ctx, "--no-optional-locks", "-C", repoRoot, "symbolic-ref", "-q", ref)
	out, err := cmd.Output()
	if err == nil {
		return fmt.Errorf("%s is a symbolic ref to %s", ref, strings.TrimSpace(string(out)))
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil
	}
	return err
}

func reapCheckoutOnTip(ctx context.Context, repoRoot, path, branch, tip string) error {
	if err := reapRefIsDirect(ctx, repoRoot, "refs/heads/"+branch); err != nil {
		return err
	}
	lane, err := worktree.OpenLane(ctx, path, repoRoot)
	if err != nil {
		return err
	}
	sym, err := lane.Output(ctx, "symbolic-ref", "-q", "HEAD")
	if err != nil || sym != "refs/heads/"+branch {
		return fmt.Errorf("checkout HEAD %q is not %s", sym, branch)
	}
	head, err := lane.Output(ctx, "rev-parse", "--verify", "HEAD")
	if err != nil || head != tip {
		return fmt.Errorf("checkout HEAD %s is not the branch tip %s", head, tip)
	}
	return nil
}

func reapMCPStopUnconfirmed(opts WorktreeReapOptions, row *registry.Row) string {
	lease, err := supervisor.LoadLease(opts.RegistryRoot, row.EngagementID)
	if err != nil {
		return fmt.Sprintf("worker lease unreadable: %v", err)
	}
	if lease != nil {
		leaseRow := *row
		leaseRow.State = registry.StateInvoking
		if state := supervisor.Evaluate(&leaseRow, lease, opts.Now(), opts.Probe, opts.Host); state != supervisor.StateAbandoned {
			return fmt.Sprintf("worker lease is %s", state)
		}
	}
	stopped, err := supervisor.LoadWorkerStopped(opts.RegistryRoot, row.EngagementID)
	if err != nil {
		return fmt.Sprintf("worker-stopped record unreadable: %v", err)
	}
	if stopped == nil {
		return "no record that its worker stopped; hires from older releases never have one"
	}
	return ""
}

func reapDirSize(path string) int64 {
	var total int64
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

func reapDeleteWithPins(ctx context.Context, repoRoot, ref, tip string, pins [][2]string) error {
	var script strings.Builder
	script.WriteString("option no-deref\n")
	for _, pin := range pins {
		fmt.Fprintf(&script, "verify %s %s\n", pin[0], pin[1])
	}
	fmt.Fprintf(&script, "delete %s %s\n", ref, tip)
	cmd := standin.Git(ctx, "--no-optional-locks", "-c", seatfile.NoHooks, "-C", repoRoot, "update-ref", "--stdin")
	cmd.Stdin = strings.NewReader(script.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git update-ref --stdin: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
