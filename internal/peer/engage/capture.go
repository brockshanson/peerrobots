package engage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

// hireCaptureOptions names the operator-owned facts Capture must receive.
// The worktree's .git pointer is writable by some seats, so the helper never
// infers a repository root from the lane after a provider turn.
type hireCaptureOptions struct {
	RepoRoot          string
	BaseRef           string
	StartedAt         time.Time
	Stderr            io.Writer
	ProcessTreeExited func() bool
}

func captureHireWorktree(ctx context.Context, row *registry.Row, env *envelope.Envelope, opts hireCaptureOptions) (worktree.CaptureResult, string, error) {
	if row.Verb != "hire" || row.Workdir == nil || *row.Workdir == "" {
		return worktree.CaptureResult{}, "", nil
	}

	workdir := *row.Workdir
	branch := worktree.BranchName(row.Seat, row.EngagementID)
	var (
		capture         worktree.CaptureResult
		capErr          error
		captureWithheld bool
	)
	if postRunHashMismatch(env) {
		captureWithheld = true
		capErr = fmt.Errorf("refusing worktree capture after the provider binary identity changed during the run")
	} else if opts.RepoRoot == "" {
		capErr = fmt.Errorf("repository root is unavailable")
	} else {
		capture, capErr = worktree.Capture(ctx, opts.RepoRoot, workdir,
			branch, opts.BaseRef,
			fmt.Sprintf("chore(hire): capture lane work (%s)", row.EngagementID),
			filepath.Base(artifactPath(workdir, row.EngagementID)))
	}
	var recoveredIndexLock string
	if capErr != nil && !captureWithheld {
		if recovered, err := recoverCaptureIndexLock(ctx, workdir, opts); err != nil {
			capErr = fmt.Errorf("%w; index.lock recovery: %v", capErr, err)
		} else if recovered != "" {
			recoveredIndexLock = recovered
			capture, capErr = worktree.Capture(ctx, opts.RepoRoot, workdir,
				branch, opts.BaseRef,
				fmt.Sprintf("chore(hire): capture lane work (%s)", row.EngagementID),
				filepath.Base(artifactPath(workdir, row.EngagementID)))
		}
	}

	for _, rel := range capture.NestedRepositories {
		fmt.Fprintf(opts.Stderr, "peer: warning: hire: %q is a Git repository of its own, so its files are not in the commit; peer won't land the hire or remove its folder until you move everything out of %q, .git included, and leave that folder empty\n", rel, filepath.Join(workdir, filepath.FromSlash(rel)))
	}
	switch {
	case capErr != nil:
		captureFailure := captureFailureMessage(ctx, opts.RepoRoot, workdir, capErr, opts.StartedAt)
		if errors.Is(capErr, worktree.ErrJunction) {
			captureFailure += fmt.Sprintf(". Then run peer nudge %s \"Reply with done.\", which commits the work after the reply", row.EngagementID)
		}
		if env.Status == envelope.StatusSuccess {
			env.Status = envelope.StatusError
			env.Error = &envelope.Error{
				Code:    "worktree_capture_failed",
				Message: captureFailure,
			}
		} else if env.Error != nil {
			env.Error.Message = fmt.Sprintf("%s; additionally, %s", env.Error.Message, captureFailure)
		} else {
			env.Error = &envelope.Error{Code: "worktree_capture_failed", Message: captureFailure}
		}
		fmt.Fprintf(opts.Stderr, "peer: warning: %s\n", captureFailure)
	case capture.Captured:
		env.WorktreeCaptureSHA = capture.CommitSHA
		if capture.SignedByPeer {
			env.Warnings = append(env.Warnings, envelope.Warning{Code: envelope.WarningCodeNoGitIdentity,
				Message: "Git has no name and email set here, so peer committed this work as " + worktree.PeerIdentity + ". To use yours next time, set user.name and user.email in Git."})
		}
		fmt.Fprintf(opts.Stderr, "peer: hire: captured %d file(s) as %s\n", capture.FilesChanged, capture.CommitSHA)
	case capture.AlreadyClean && capture.Ahead == 0 && len(capture.NestedRepositories) == 0:
		fmt.Fprintf(opts.Stderr, "peer: warning: hire: %s changed nothing\n", row.EngagementID)
	}

	if capErr == nil && opts.RepoRoot != "" {
		if tip, terr := worktree.ResolveRef(ctx, opts.RepoRoot, branch); terr == nil {
			env.WorktreeCaptureSHA = tip
			if empty, derr := worktree.DiffEmpty(ctx, opts.RepoRoot, opts.BaseRef, tip); derr == nil {
				env.DiffEmpty = &empty
			}
		}
	}
	return capture, recoveredIndexLock, capErr
}

// recoverCaptureIndexLock only removes the failed fenced-seat git-add lock.
func recoverCaptureIndexLock(ctx context.Context, workdir string, opts hireCaptureOptions) (string, error) {
	// A known PID guards against an escaped provider; false positives retain the lock.
	if opts.ProcessTreeExited != nil && !opts.ProcessTreeExited() {
		return "", nil
	}

	candidate, err := worktree.LinkedWorktreeIndexLockPath(ctx, opts.RepoRoot, workdir)
	if err != nil {
		return "", nil
	}

	info, err := os.Lstat(candidate)
	if err != nil || !info.Mode().IsRegular() {
		return "", nil
	}
	if info.Size() != 0 {
		return "", nil
	}
	if !info.ModTime().After(opts.StartedAt) {
		return "", nil
	}
	if err := os.Remove(candidate); err != nil {
		return "", err
	}
	fmt.Fprintf(opts.Stderr, "peer: warning: hire: removed a leftover empty %s; retrying capture\n", candidate)
	return candidate, nil
}

func providerProcessTreeExited(registryRoot, engagementID string) func() bool {
	return func() bool {
		lease, err := supervisor.LoadLease(registryRoot, engagementID)
		if err != nil {
			return false
		}
		if lease == nil || lease.ProviderPid == nil {
			return true
		}
		return !supervisor.DefaultPidProbe(*lease.ProviderPid)
	}
}
