package engage

import (
	"context"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"io"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

// NudgeOptions configures one follow-up turn against a persisted engagement.
// The row, rather than the caller, remains the authority for the seat,
// requested model, worktree, and continuation being resumed.
type NudgeOptions struct {
	// LoadRow optionally supplies a stricter server-owned reader. It is used
	// for the initial row and again under the existing update lock, before
	// mutation. Nil preserves the historical CLI loader.
	LoadRow      func(root, id string) (*registry.Row, error)
	RegistryRoot string
	BlobRoot     string
	EnvelopeRoot string
	LogDir       string
	SessionID    string
	RunID        string
	// RepoRoot is the operator-owned repository that owns a resumed hire's
	// worktree. It is ignored for ask nudges, which never capture a branch.
	RepoRoot string
	// BaseRef mirrors HireOptions for Capture's ahead-of-base reporting.
	BaseRef string

	Getenv func(string) string
	Stderr io.Writer

	// ResolveLauncher is test-only injection for the resolver boundary. A
	ResolveLauncher func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error)

	startLease leaseStarter
}

// NudgeOriginUnsupportedError separates recorded MCP custody from authority
// to buy a further provider turn. Initial-start grants are not resume permits.
type NudgeOriginUnsupportedError struct{ EngagementID string }

func (e *NudgeOriginUnsupportedError) Error() string {
	return "nudge: an engagement started over MCP cannot be steered; " + steerAlternative(e.EngagementID)
}

func steerAlternative(id string) string {
	return fmt.Sprintf("start a new peer ask that quotes the prior answer (read it with peer result %s)", id)
}

// NudgeResumeUnsupportedError is a known pre-effect capability refusal. Unlike
// a driver error after Resume entry, it requires no admission recovery.
type NudgeResumeUnsupportedError struct {
	EngagementID string
	Seat         string
}

func (e *NudgeResumeUnsupportedError) Error() string {
	return fmt.Sprintf("nudge: resume unsupported for recorded agent %q; %s", e.Seat, steerAlternative(e.EngagementID))
}

// NudgeAdmissionError refuses a stale or active snapshot before a durable
// intervention or provider call. It does not authorize an automatic retry.
type NudgeAdmissionError struct {
	EngagementID string
	Reason       string
}

func (e *NudgeAdmissionError) Error() string {
	return fmt.Sprintf("nudge: admission refused for %s (%s)", e.EngagementID, e.Reason)
}

// NudgePreparationError means admission is still held but provider Resume
// was never entered. Recovery requires a separate ownership-aware operation;
// callers must not infer safe automatic retry from this pre-provider failure.
type NudgePreparationError struct {
	EngagementID string
	Operation    string
	Err          error
}

func (e *NudgePreparationError) Error() string {
	return fmt.Sprintf("nudge: admission held for %s; %s failed before provider Resume; recovery required: %v", e.EngagementID, e.Operation, e.Err)
}
func (e *NudgePreparationError) Unwrap() error { return e.Err }

// NudgeNotStartedError means the seat's process exited before a provider
// turn began, so the engagement was put back exactly as it was: no turn was
// recorded and its state is unchanged.
type NudgeNotStartedError struct {
	EngagementID string
	Seat         string
	Code         string
	Message      string
}

func (e *NudgeNotStartedError) Error() string {
	return fmt.Sprintf("nudge: %s did not start a turn (%s: %s); engagement %s is unchanged", e.Seat, e.Code, e.Message, e.EngagementID)
}

func nudgeFence(launcher driver.Launcher, row *registry.Row) (fence.Profile, error) {
	req := row.FenceRequest
	if len(req) == 0 {
		req = DefaultAskRequest()
		if row.Verb == "hire" {
			req = defaultHireRequest()
		}
	}
	granted, err := grantWriteLimited(launcher, row.Seat, req, false)
	if row.Verb == "hire" {
		localLedgerGrant(row, granted)
	}
	var unenforced UnenforcedFenceError
	var missing *driver.SignInError
	switch {
	case err == nil:
		return granted, nil
	case errors.As(err, &missing):
		return nil, &NudgeNotStartedError{EngagementID: row.EngagementID, Seat: row.Seat, Code: signInRefusalCode(missing), Message: missing.Message}
	case !errors.As(err, &unenforced):
		return nil, &NudgeNotStartedError{EngagementID: row.EngagementID, Seat: row.Seat, Code: fenceConfigErrorCode, Message: err.Error()}
	}
	if was := row.Fence[fence.SlatFS]; was.Enforcement == fence.Honor && reflect.DeepEqual(was.Detail, unenforced.Detail) {
		return granted, nil
	}
	return nil, &NudgeNotStartedError{EngagementID: row.EngagementID, Seat: row.Seat, Code: "fence_unenforced",
		Message: strings.TrimSuffix(err.Error(), UnfencedRemedy) + "; " + steerAlternative(row.EngagementID)}
}

func nudgeWorkdirRefusal(row *registry.Row) string {
	// A hire always starts with a worktree, so one without it was reaped.
	if row.Verb == "hire" && (row.Workdir == nil || *row.Workdir == "") {
		return "workdir_missing"
	}
	return ""
}

func electionPending(root string, row *registry.Row) bool {
	if row.ParentEngagementID == nil || row.Verb != "hire" {
		return false
	}
	parent, err := registry.Load(root, *row.ParentEngagementID)
	if err != nil {
		return true // cannot prove the election is over
	}
	return parent.ParentKind != "ask" && parent.State == registry.StateInvoking
}

func nudgeResumableState(state registry.State) bool {
	return state == registry.StateIdle || state == registry.StateError
}

// NudgeRowReadError identifies a failed secure read before admission writes.
// The underlying reader may expose a more specific transport precondition.
type NudgeRowReadError struct {
	EngagementID string
	Err          error
}

func (e *NudgeRowReadError) Error() string {
	return fmt.Sprintf("nudge: read %s before admission: %v", e.EngagementID, e.Err)
}
func (e *NudgeRowReadError) Unwrap() error { return e.Err }

// Nudge loads a recorded engagement, resumes it with message, and harvests
// the resulting turn. It performs every row-derived precondition before a
// provider call: a missing continuation and an unknown seat therefore fail
// loudly without asking any launcher to run.
func Nudge(ctx context.Context, engagementID, message string, opts NudgeOptions) (*AskResult, error) {
	if engagementID == "" {
		return nil, fmt.Errorf("nudge: empty engagement id")
	}
	if message == "" {
		return nil, fmt.Errorf("nudge: empty message")
	}
	if opts.RegistryRoot == "" {
		opts.RegistryRoot = stateroot.Path("registry")
	}
	if opts.BlobRoot == "" {
		opts.BlobRoot = stateroot.Path("blobs")
	}
	if opts.EnvelopeRoot == "" {
		opts.EnvelopeRoot = stateroot.Path("envelopes")
	}
	if opts.LogDir == "" {
		opts.LogDir = pevent.DefaultLogDir
	}
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}

	loadRow := registry.Load
	if opts.LoadRow != nil {
		loadRow = opts.LoadRow
	}
	row, err := loadRow(opts.RegistryRoot, engagementID)
	if err != nil {
		if opts.LoadRow != nil {
			return nil, &NudgeRowReadError{EngagementID: engagementID, Err: err}
		}
		return nil, fmt.Errorf("nudge: load %s: %w", engagementID, err)
	}
	if err := row.RefuseChange(); err != nil {
		return nil, fmt.Errorf("nudge: %w", err)
	}
	if postRunHashMismatchRow(row) {
		return nil, &NudgeAdmissionError{EngagementID: engagementID, Reason: "post_run_binary_identity_changed"}
	}
	if _, present := registry.MCPAdmissionOf(row); present {
		return nil, &NudgeOriginUnsupportedError{EngagementID: engagementID}
	}
	if opts.BaseRef == "" && row.Verb == "hire" && row.BaseCommit != "" {
		if !fullCommitOID.MatchString(row.BaseCommit) {
			return nil, fmt.Errorf("nudge: hire row %s has invalid base_commit", engagementID)
		}
		opts.BaseRef = row.BaseCommit
	}
	if !row.Continuation.Usable() {
		return nil, fmt.Errorf("nudge: engagement %s has no continuation to resume", engagementID)
	}

	if opts.ResolveLauncher == nil {
		opts.ResolveLauncher = askseat.ResolveLauncher
		if row.Verb == "hire" {
			opts.ResolveLauncher = askseat.ResolveHireLauncher
		}
	}
	launcher, model, effort, err := opts.ResolveLauncher(row.Seat, row.ModelRequested, row.EffortRequested, opts.Getenv, opts.Stderr)
	if err != nil {
		return nil, fmt.Errorf("nudge: resolve agent %q: %w", row.Seat, err)
	}

	if row.State == registry.StateRetired {
		return nil, fmt.Errorf("nudge: engagement %s is retired", engagementID)
	}

	if row.EngagementID != engagementID {
		return nil, &NudgeAdmissionError{EngagementID: engagementID, Reason: "identity_mismatch"}
	}
	if !nudgeResumableState(row.State) {
		return nil, &NudgeAdmissionError{EngagementID: engagementID, Reason: "state_not_resumable"}
	}
	if capability, ok := launcher.(driver.ResumeIncapable); ok && capability.ResumeUnsupported() {
		return nil, &NudgeResumeUnsupportedError{EngagementID: engagementID, Seat: row.Seat}
	}
	if reason := nudgeWorkdirRefusal(row); reason != "" {
		return nil, &NudgeAdmissionError{EngagementID: engagementID, Reason: reason}
	}
	if electionPending(opts.RegistryRoot, row) {
		return nil, &NudgeAdmissionError{EngagementID: engagementID, Reason: "election_pending"}
	}
	e := &driver.Engagement{
		EngagementID:    row.EngagementID,
		Seat:            driver.SeatID(row.Seat),
		ModelRequested:  model,
		EffortRequested: effort,
		Turn:            row.Turns + 1,
		Workdir:         row.Workdir,
		OwnScratch:      ownsScratch(row),
		BaseCommit:      row.BaseCommit,
		Continuation: &driver.EngagementContinuation{
			Kind: row.Continuation.Kind,
			ID:   row.Continuation.ID,
		},
	}
	ran, err := recordedRole(row)
	if err != nil {
		return nil, fmt.Errorf("nudge: %w", err)
	}
	warnStrayPolicy(opts.Getenv, opts.Stderr)
	rules, err := loadLaunchRules(opts.Getenv, ran)
	if err != nil {
		return nil, fmt.Errorf("nudge: %w", err)
	}
	if err := rules.checkModel(row.Verb, row.Seat, model, effort); err != nil {
		return nil, err
	}
	if err := applyRow(row, launcher); err != nil {
		return nil, fmt.Errorf("nudge: %w", err)
	}
	rules.follow(row)
	rules.addTo(row, launcher)
	if err := rules.checkJobFolder(row, launcher); err != nil {
		return nil, err
	}
	if row.Verb == "hire" {
		if err := rules.checkCommitted(row.Seat, opts.RepoRoot, row.BaseCommit); err != nil {
			return nil, err
		}
		if err := rules.checkBorrowed(row.Seat, opts.RepoRoot, opts.Getenv); err != nil {
			return nil, err
		}
	}
	turnFence, err := nudgeFence(launcher, row)
	if err != nil {
		return nil, err
	}
	var laneErr error
	if err := rules.check(row.Verb, launcher, row.FenceRequest, turnFence); err != nil {
		return nil, err
	}
	if row.Verb == "hire" {
		if err := worktree.CheckCaptureGit(ctx, opts.RepoRoot); err != nil {
			return nil, &NudgeNotStartedError{EngagementID: engagementID, Seat: row.Seat, Code: "git_unsupported", Message: err.Error()}
		}
		var lane worktree.Lane
		if lane, laneErr = worktree.OpenLane(ctx, *row.Workdir, opts.RepoRoot); laneErr == nil {
			seatfile.KnowGit(*row.Workdir, lane.AdminDir())
			laneErr = lane.CheckPointer()
			if laneErr == nil && row.Seat == "gemini" {
				e.AgentsLink.Outer, laneErr = lane.CheckLink(ctx, row.BaseCommit, ".agents")
				if laneErr == nil && e.AgentsLink.Outer == "" {
					e.AgentsLink.Inner, _ = lane.CheckLink(ctx, row.BaseCommit, ".agents/agents")
				}
			}
		}
	}
	if e.Project, err = projectView(row, rules.limit, launcher, opts.Getenv); err != nil {
		return nil, fmt.Errorf("nudge: %w", err)
	}
	reads, err := openForBuild(e, rules.limit, opts.RepoRoot, opts.Getenv, opts.Stderr)
	if err != nil {
		return nil, fmt.Errorf("nudge: %w", err)
	}
	e.Fence = turnFence
	e.Caller = callerForTurn(row, launcher, turnFence, rules.limit)
	if err := driver.CheckSignIn(ctx, launcher, e); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, &NudgeNotStartedError{EngagementID: engagementID, Seat: row.Seat, Code: signInRefusalCode(err), Message: err.Error()}
	}
	turn := reachOfTurn(row, launcher, turnFence, rules.limit, reads)
	// Reserve the turn under the lock before anything is saved, so that a second process with the same snapshot neither resumes nor records its message.
	updated, err := registry.Update(opts.RegistryRoot, row.EngagementID, func(current *registry.Row) error {
		if _, present := registry.MCPAdmissionOf(current); present {
			return &NudgeOriginUnsupportedError{EngagementID: engagementID}
		}
		if opts.LoadRow != nil {
			verified, err := opts.LoadRow(opts.RegistryRoot, engagementID)
			if err != nil {
				return &NudgeRowReadError{EngagementID: engagementID, Err: err}
			}
			if _, present := registry.MCPAdmissionOf(verified); present {
				return &NudgeOriginUnsupportedError{EngagementID: engagementID}
			}
			if !reflect.DeepEqual(current, verified) {
				return &NudgeAdmissionError{EngagementID: engagementID, Reason: "row_read_changed"}
			}
		}
		if current.Turns != row.Turns || current.State != row.State || current.EngagementID != row.EngagementID || current.Seat != row.Seat || current.ModelRequested != row.ModelRequested || current.EffortRequested != row.EffortRequested || !reflect.DeepEqual(current.Continuation, row.Continuation) || !reflect.DeepEqual(current.Workdir, row.Workdir) {
			return &NudgeAdmissionError{EngagementID: engagementID, Reason: "snapshot_changed"}
		}
		if !nudgeResumableState(current.State) {
			return &NudgeAdmissionError{EngagementID: engagementID, Reason: "state_not_resumable"}
		}
		if reason := nudgeWorkdirRefusal(current); reason != "" {
			return &NudgeAdmissionError{EngagementID: engagementID, Reason: reason}
		}
		if electionPending(opts.RegistryRoot, current) {
			return &NudgeAdmissionError{EngagementID: engagementID, Reason: "election_pending"}
		}
		if laneErr != nil {
			return &NudgeNotStartedError{EngagementID: engagementID, Seat: row.Seat, Code: "worktree_changed", Message: laneErr.Error()}
		}
		current.State = registry.StateInvoking
		// harvested_at is about the turn that ended. Kept, it would file a new
		// failure under recent instead of needs-you (docs/state-machines.md SM-2).
		current.HarvestedAt = nil
		turn.saveTo(current)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("nudge: admit next turn: %w", err)
	}
	admittedFrom := row
	row = updated

	// Send the stored bytes, so a resumed turn replays exactly what was sent.
	resumeMessage := message
	if row.Workdir != nil {
		artPath := artifactPath(*row.Workdir, row.EngagementID)
		composedMessage := briefArtifactPreambleForGrant(turnFence, launcher, artPath) + message
		briefRef, werr := blob.Write(opts.BlobRoot, []byte(composedMessage))
		if werr != nil {
			return nil, &NudgePreparationError{EngagementID: engagementID, Operation: "write brief blob", Err: werr}
		}
		briefBytes, rerr := os.ReadFile(briefRef.Path)
		if rerr != nil {
			return nil, &NudgePreparationError{EngagementID: engagementID, Operation: "read back brief blob", Err: rerr}
		}
		resumeMessage = string(briefBytes)
	}

	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		return nil, &NudgePreparationError{EngagementID: engagementID, Operation: "open event writer", Err: err}
	}
	if line := fence.WarningLine(row.Seat, turnFence); line != "" {
		fmt.Fprintln(opts.Stderr, line)
	}

	lease := startProviderLease(AskOptions{
		RepoRoot:     opts.RepoRoot,
		RegistryRoot: opts.RegistryRoot,
		Stderr:       opts.Stderr,
		startLease:   opts.startLease,
		BaseRef:      opts.BaseRef,
	}, row, events, "consultant", launcher)
	defer lease.stop()
	e.FirstOutput = lease.firstOutput
	defer openHistory(ctx, row, opts.RegistryRoot, launcher, e, opts.Stderr)()

	invokingStartedAt := time.Now().UTC()
	env, err := runChecked(ctx, launcher, opts.Stderr, turnFence, func() (fence.Profile, error) { return nudgeFence(launcher, row) }, e, func(ctx context.Context) (*envelope.Envelope, error) {
		return launcher.Resume(withSearchHome(ctx, AskOptions{RegistryRoot: opts.RegistryRoot, BlobRoot: opts.BlobRoot, EnvelopeRoot: opts.EnvelopeRoot, LogDir: opts.LogDir,
			SessionID: opts.SessionID, RunID: opts.RunID, startLease: opts.startLease}), e, resumeMessage)
	})
	lease.ended()
	if err != nil {
		// The provider may have been reached, so the driver's error keeps the hold.
		return nil, err
	}
	reads.warn(env, row)
	recordSeatIdentity(env, launcher)
	if env == nil {
		return nil, fmt.Errorf("nudge: launcher %q returned a nil envelope", row.Seat)
	}
	if env.Status != envelope.StatusSuccess && env.Error != nil && env.Error.ProviderNotStarted {
		// Nothing reached the provider, so nothing is recorded: undo the
		// admission and leave the row in the state it was admitted from.
		if _, rerr := registry.Update(opts.RegistryRoot, row.EngagementID, func(current *registry.Row) error {
			if current.State != registry.StateInvoking || current.Turns != row.Turns {
				return &NudgeAdmissionError{EngagementID: engagementID, Reason: "snapshot_changed"}
			}
			current.State, current.Widest, current.HireReads = admittedFrom.State, admittedFrom.Widest, admittedFrom.HireReads
			return nil
		}); rerr != nil {
			return nil, &NudgePreparationError{EngagementID: engagementID, Operation: "restore state after a turn that did not start", Err: rerr}
		}
		return nil, &NudgeNotStartedError{EngagementID: engagementID, Seat: row.Seat, Code: env.Error.Code, Message: env.Error.Message}
	}
	if env.Fence == nil {
		env.Fence = turnFence
	}
	if env.FenceBasis == "" {
		env.FenceBasis = row.FenceBasis
	}
	announceFenceDowngrade(opts.Stderr, row.Seat, env, turnFence, row.Verb == "hire")

	var messageBlobSHA256 string
	artifactState := ArtifactContractNotApplied
	writeCapable := seatWriteCapable(launcher)
	artifactFence := artifactFence(turnFence, env)
	if row.Workdir != nil && artifactContractApplies(artifactFence, writeCapable) {
		artifactState = ArtifactContractApplied
		messageBlobSHA256 = enforceAssignedArtifact(opts.BlobRoot, artifactPath(*row.Workdir, row.EngagementID), env)
	} else {
		refuseBlankAnswer(opts.BlobRoot, env)
	}
	// Capture failure terminalizes env; harvest keeps the provider turn durable.
	_, recoveredIndexLock, _ := captureHireWorktree(ctx, row, env, hireCaptureOptions{
		RegistryRoot:      opts.RegistryRoot,
		RepoRoot:          opts.RepoRoot,
		BaseRef:           opts.BaseRef,
		StartedAt:         invokingStartedAt,
		Stderr:            opts.Stderr,
		ProcessTreeExited: providerProcessTreeExited(opts.RegistryRoot, row.EngagementID),
	})

	return harvest(AskOptions{
		RegistryRoot: opts.RegistryRoot,
		BlobRoot:     opts.BlobRoot,
		EnvelopeRoot: opts.EnvelopeRoot,
		Stderr:       opts.Stderr,
	}, row, events, env, nil, messageBlobSHA256, artifactState, fenceDowngradeForEvent(env, turnFence), recoveredIndexLock)
}
