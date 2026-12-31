// Package engage implements the launch transaction for the `ask` verb:
// mint, brief, register, fence-check, start-event, launch, harvest — in
// the numbered order, ascending blast radius, with every receipt written
// before the next step's effect becomes possible.
//
// `ask` carries no durable obligation, so this implementation never
// touches a bead or the ledger: the bead-claim and bead-release steps of
// the full sequence are unconditionally absent here, not merely skipped by
// a runtime check. That is what makes `ask` work offline — there is no
// code path in this package that can queue a shared-state effect.
package engage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/effect"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

type writerEmitter struct {
	w       *pevent.Writer
	agentID string
	roleID  string
}

func (we *writerEmitter) Emit(engagementID string, t pevent.EventType, data map[string]interface{}, metrics map[string]interface{}) error {
	_, err := we.w.AppendWithMetrics(engagementID, t, we.agentID, we.roleID, data, metrics)
	return err
}

// AskOptions configures one `peer ask <seat> "<request>"` run.
type AskOptions struct {
	// Unfenced accepts a grant whose fs slat is only honoured, which ask
	// otherwise refuses with UnenforcedFenceError.
	Unfenced                       bool
	Attachments                    []FrozenAttachment
	Source                         *registry.Source
	BudgetGetenv                   func(string) string
	BudgetClock                    func() time.Time
	PlanDispatch                   AskPlanDispatch
	Voice                          *AskVoice
	engagementID                   string
	delegationID                   string
	askPlanGrant                   *admissionrecord.PlanGrant
	askPlanRole                    string
	admitPlan                      askPlanAdmitter
	budget                         *AskBudget
	afterConfirmStrandedLeaseCheck func()
	afterKillLoad                  func()
	Request                        string
	Seat                           string
	ModelRequested                 string
	// EffortRequested is codex's resolved reasoning-effort override; empty otherwise.
	EffortRequested string
	FenceRequest    fence.Request
	// Role is the persona and limits this ask runs under. Nil means neither.
	Role  *role.Role
	rules launchRules

	RegistryRoot string
	BlobRoot     string
	EnvelopeRoot string
	LogDir       string
	// ScratchRoot is where ask's per-engagement scratch directories are
	// minted. Default ScratchRoot (this package's own constant, below).
	ScratchRoot string
	// ProjectDir is a folder in the project the ask is about, or "" for the current one.
	ProjectDir string
	// Workdir replaces the disposable scratch directory when a caller pins an
	// ask to a temporary Git worktree.
	Workdir string
	// BaseRef, set only by hire/nudge, is the lane's fixed base commit —
	// threaded to startProviderLease's Observer so diff_shape keeps
	// measuring the lane's full residue across a capture commit, which
	// otherwise advances the worktree's own HEAD out from under a "diff
	// against HEAD" sample. Empty for a plain consultant
	// ask, which has no base-ref concept and whose HEAD never moves mid-turn.
	BaseRef string
	// RepoRoot, set only by hire/nudge, is the repository that made the lane.
	RepoRoot string

	SessionID string
	RunID     string

	Stderr io.Writer

	mintSnapshot func(registry.Row)

	startLease leaseStarter
}

type leaseStarter func(supervisor.Options) (*supervisor.Handle, *supervisor.Lease, error)

// AskResult is what the CLI layer reports to the user and uses for its exit code.
type AskResult struct {
	Budget       *AskBudget
	EngagementID string
	DelegationID string
	Envelope     *envelope.Envelope
	Refused      bool // fence preflight refusal, turn 0, no provider call
	Failed       bool // provider or capture failure
	// Keep resolved effort in the registry, not Envelope, so the CLI does not re-resolve it.
	EffortRequested string
}

const engagementSchemaVersion = registry.SchemaVersion

// ScratchRoot is where ask's per-engagement scratch directories live —
// deliberately a sibling of worktree.DefaultRoot (".peerrobots/worktrees"),
// never nested under it: the worktree reaper enumerates that directory's
// entries by a plain os.ReadDir listing, never by walking registry rows,
// so a scratch dir living outside that tree is structurally inert to the
// reaper — not merely unclaimed by it — with no deletion hook required.
// Also a sibling of EnvelopeRoot's own default (".peerrobots/envelopes"),
// the closest existing precedent for "disposable per-run state under
// .peerrobots/".
const ScratchRoot = ".peerrobots/scratch"

func ownsScratch(row *registry.Row) bool {
	return row.Verb == "ask" && row.Workdir != nil && filepath.Base(*row.Workdir) == row.EngagementID
}

func scratchDirFor(root, engagementID string) (string, error) {
	if root == "" {
		root = ScratchRoot
	}
	abs, err := filepath.Abs(filepath.Join(root, engagementID))
	if err != nil {
		return "", fmt.Errorf("engage: resolve scratch dir: %w", err)
	}
	return abs, nil
}

// DefaultAskRequest builds the fence request `ask` uses. fs is pinned to
// "worktree": the scratch directory this package mints in prepareAsk is what
// Engagement.Workdir points at, and "worktree" is the mode seats enforce there.
//
// It does not call fence.MinimalRequest(), whose fs="readonly" rests on "ask
// has no fs writes".
func DefaultAskRequest() fence.Request {
	return fence.Request{
		fence.SlatFS:       "worktree",
		fence.SlatLedger:   "none",
		fence.SlatNet:      "deny",
		fence.SlatServices: "deny",
		fence.SlatSecrets:  "deny",
	}
}

// Ask runs the full launch transaction for one ask engagement against the
// given Launcher. It is the numbered sequence documented on prepareAsk and
// invokeAsk below, minus the bead steps ask never performs.
func Ask(ctx context.Context, opts AskOptions, launcher driver.Launcher) (*AskResult, error) {
	opts, row, events, refused, err := prepareAsk(ctx, opts, launcher)
	if err != nil {
		return nil, err
	}
	if refused != nil {
		return refused, nil
	}
	result, err := invokeAsk(ctx, opts, row, events, opts.Request, launcher)
	if result != nil {
		result.Budget = opts.budget
	}
	return result, wrapAskError(err, opts.budget, row.EngagementID)
}

// MintAsk publishes the durable pre-launch receipts for a detached ask. Its
// successful result deliberately has no envelope: the provider has not run
// yet. ResumeAsk is the only path permitted to advance that minting row.
func MintAsk(opts AskOptions, launcher driver.Launcher) (*AskResult, error) {
	return MintAskContext(context.Background(), opts, launcher)
}
func MintAskContext(ctx context.Context, opts AskOptions, launcher driver.Launcher) (*AskResult, error) {
	opts, row, _, refused, err := prepareAsk(ctx, opts, launcher)
	if err != nil {
		return nil, err
	}
	if refused != nil {
		return refused, nil
	}
	return &AskResult{EngagementID: row.EngagementID, DelegationID: row.DelegationID, Budget: opts.budget, EffortRequested: row.EffortRequested}, nil
}

// ResumeAsk continues exactly one durable minting ask. It exists for the
// detached CLI worker: it reuses the engagement id and persisted brief rather
// than minting a second identifier or relying on parent-process memory.
func ResumeAsk(ctx context.Context, engagementID string, opts AskOptions, launcher driver.Launcher) (result *AskResult, err error) {
	if engagementID == "" {
		return nil, fmt.Errorf("engage: empty engagement id")
	}
	opts = normalizeAskOptions(opts)
	defer func() {
		if result != nil {
			result.Budget = opts.budget
		}
		err = wrapAskError(err, opts.budget, engagementID)
	}()
	row, err := registry.Load(opts.RegistryRoot, engagementID)
	if err != nil {
		return nil, fmt.Errorf("engage: load minting row %s: %w", engagementID, err)
	}
	if row.Verb != "ask" || row.ParentKind != "" || row.State != registry.StateMinting {
		return nil, fmt.Errorf("engage: %s is not a resumable minting ask", engagementID)
	}
	if row.AskPlanGrant != nil {
		if e := retryBudgetLocked(ctx, func() error {
			_, e := (askbudget.Service{Clock: opts.BudgetClock}).VerifyAskPlanChild(ctx, opts.RegistryRoot, row.EngagementID, row.AskPlanGrant.RequestSHA256)
			return e
		}); e != nil {
			return nil, e
		}
	}
	err = retryBudgetLocked(ctx, func() error {
		var e error
		opts.budget, e = lookupAskBudget(ctx, opts, engagementID)
		return e
	})
	if err != nil {
		return nil, err
	}
	brief, err := fsutil.ReadFile(row.Brief.Path)
	if err != nil {
		return nil, fmt.Errorf("engage: read brief for %s: %w", engagementID, err)
	}
	if sum := sha256.Sum256(brief); hex.EncodeToString(sum[:]) != row.Brief.SHA256 || int64(len(brief)) != row.Brief.Bytes {
		return nil, fmt.Errorf("engage: brief integrity failure")
	}
	if err := verifyAskManifest(opts.RegistryRoot, row, brief, launcher); err != nil {
		return nil, err
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		return nil, fmt.Errorf("engage: open event writer: %w", err)
	}
	events.SetWriterDelegationID(row.DelegationID)
	if row.Workdir == nil {
		return nil, fmt.Errorf("engage: minting ask lacks scratch directory")
	}
	if err := verifyAttachments(*row.Workdir, row.Attachments); err != nil {
		return nil, fmt.Errorf("engage: durable attachments: %w", err)
	}
	if granted, err := recheckLaunch(budgetEnv(opts), row, launcher, ""); err != nil {
		return refuseOnFence(opts, row, events, launcher, granted, err, refusalRowPersistence{create: func(next *registry.Row) error {
			_, err := registry.Update(opts.RegistryRoot, row.EngagementID, func(current *registry.Row) error {
				if current.State != registry.StateMinting {
					return fmt.Errorf("engage: %s is not minting (state=%s)", current.EngagementID, current.State)
				}
				current.Fence, current.FenceBasis = next.Fence, next.FenceBasis
				return nil
			})
			return err
		}})
	}
	return invokeAsk(ctx, opts, row, events, string(brief), launcher)
}

func normalizeAskOptions(opts AskOptions) AskOptions {
	if opts.Source == nil {
		source := registry.CaptureSource(".")
		opts.Source = &source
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
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	if opts.FenceRequest == nil {
		opts.FenceRequest = DefaultAskRequest()
	}
	if opts.ScratchRoot == "" {
		opts.ScratchRoot = stateroot.Path("scratch")
	}
	return opts
}

func prepareAsk(ctx context.Context, opts AskOptions, launcher driver.Launcher) (prepared AskOptions, rowOut *registry.Row, eventsOut *pevent.Writer, resultOut *AskResult, err error) {
	var admittedID string
	defer func() {
		if resultOut != nil {
			resultOut.Budget = opts.budget
		}
		if opts.budget != nil {
			err = wrapAskError(err, opts.budget, admittedID)
		}
	}()
	if opts.Request == "" {
		return AskOptions{}, nil, nil, nil, fmt.Errorf("engage: empty request")
	}
	opts = normalizeAskOptions(opts)
	if !opts.rules.checked {
		if opts.rules, err = checkAskLaunch(opts, launcher); err != nil {
			return AskOptions{}, nil, nil, nil, err
		}
	}

	engagementID, err := opts.engagementID, error(nil)
	if engagementID == "" {
		engagementID, err = idgen.NewEngagementID()
	}
	if err != nil {
		return AskOptions{}, nil, nil, nil, fmt.Errorf("engage: mint engagement id: %w", err)
	}
	delegationID := opts.delegationID
	if delegationID == "" {
		delegationID, err = idgen.NewDelegationID()
	}
	if err != nil {
		return AskOptions{}, nil, nil, nil, fmt.Errorf("engage: mint delegation id: %w", err)
	}

	if opts.askPlanGrant == nil {
		opts.budget, err = admitAsk(ctx, opts, engagementID)
		if err != nil {
			return AskOptions{}, nil, nil, nil, err
		}
		if opts.budget != nil && opts.budget.Decision != nil && !opts.budget.Decision.Admitted {
			return AskOptions{}, nil, nil, nil, wrapAskError(fmt.Errorf("ask admission refused"), opts.budget, engagementID)
		}
		admittedID = engagementID
	}

	name := fmt.Sprintf("ask-%s-%s", opts.Seat, engagementID[len(engagementID)-6:])

	scratchDir := opts.Workdir
	if scratchDir == "" {
		var err error
		scratchDir, err = scratchDirFor(opts.ScratchRoot, engagementID)
		if err != nil {
			return AskOptions{}, nil, nil, nil, err
		}
		if err := stateroot.MkdirAll(scratchDir, 0o755); err != nil {
			return AskOptions{}, nil, nil, nil, fmt.Errorf("engage: create scratch dir: %w", err)
		}
	}

	granted, fenceErr := grantWriteLimited(launcher, opts.Seat, opts.FenceRequest, opts.Unfenced)

	if fenceErr == nil {
		fenceErr = opts.rules.check("ask", launcher, opts.FenceRequest, granted)
	}
	if fenceErr == nil {
		fenceErr = opts.rules.checkHidden("ask", launcher, scratchDir)
	}

	attachments, attachmentPreamble, err := copyAttachments(scratchDir, opts.Attachments, launchReach(launcher).TextInPrompt)
	if err != nil {
		return AskOptions{}, nil, nil, nil, err
	}
	artPath := artifactPath(scratchDir, engagementID)
	opts.Request = briefArtifactPreambleForGrant(granted, launcher, artPath) + projectPreamble(opts.rules.place(), opts.rules.readLimit("ask")) + attachmentPreamble + opts.Role.Compose(opts.Request)

	briefRef, err := blob.Write(opts.BlobRoot, []byte(opts.Request))
	if err != nil {
		return AskOptions{}, nil, nil, nil, fmt.Errorf("engage: write brief blob: %w", err)
	}

	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		return AskOptions{}, nil, nil, nil, fmt.Errorf("engage: open event writer: %w", err)
	}
	events.SetWriterDelegationID(delegationID)

	row := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            engagementID,
		DelegationID:            delegationID,
		Name:                    name,
		Verb:                    "ask",
		Attachments:             attachments,
		Source:                  opts.Source,
		Seat:                    opts.Seat,
		Role:                    roleRecord(opts.Role),
		CallerEngagementID:      opts.rules.caller.ID,
		ReadLimit:               opts.rules.readLimit("ask"),
		SecretsLimit:            opts.rules.secretsLimit(),
		Project:                 opts.rules.place(),
		WebSearch:               opts.rules.role.SearchesWeb(),
		NetSites:                opts.rules.role.Sites(),
		DriverTier:              string(launcher.Tier()),
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateMinting,
		Brief: registry.BriefRef{
			SHA256: briefRef.SHA256,
			Path:   briefRef.Path,
			Bytes:  briefRef.Bytes,
		},
		FenceRequest:    opts.FenceRequest,
		Workdir:         &scratchDir,
		Turns:           0,
		ModelRequested:  opts.ModelRequested,
		EffortRequested: opts.EffortRequested,
		CreatedAt:       askCreatedAt(opts),
	}

	if opts.askPlanGrant != nil {
		row.AskPlanGrant = opts.askPlanGrant
		row.AskPlanRole = opts.askPlanRole
		id := opts.askPlanGrant.PlanID
		row.ParentEngagementID = &id
	}
	if fenceErr != nil {
		result, err := refuseOnFence(opts, row, events, launcher, granted, fenceErr)
		return opts, nil, nil, result, err
	}
	row.Fence = granted
	row.FenceBasis = fence.BasisApplied
	row.Grant = opts.rules.grant("ask", launcher, opts.FenceRequest, granted)
	if line := fence.WarningLine(opts.Seat, granted); line != "" {
		fmt.Fprintln(opts.Stderr, line)
	}
	opts.rules.tellNotes(opts.Seat, opts.Stderr)

	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		if _, isParentRefusal := parentAdmissionRefusalCode(err); isParentRefusal {
			result, refusalErr := refuseOnParentAdmission(opts, row, events, launcher, err)
			return opts, nil, nil, result, refusalErr
		}
		return AskOptions{}, nil, nil, nil, fmt.Errorf("engage: create registry row: %w", err)
	}
	if opts.mintSnapshot != nil {
		opts.mintSnapshot(*row)
	}

	if _, err := events.Append(engagementID, pevent.EngagementStarted, "peer", opts.Seat, withRoleEvent(map[string]interface{}{
		"verb":         "ask",
		"seat":         opts.Seat,
		"driver_tier":  string(launcher.Tier()),
		"fence":        granted,
		"brief_sha256": briefRef.SHA256,
	}, opts.Role)); err != nil {
		return AskOptions{}, nil, nil, nil, fmt.Errorf("engage: emit engagement_started: %w", err)
	}

	return opts, row, events, nil, nil
}

func invokeAsk(ctx context.Context, opts AskOptions, row *registry.Row, events *pevent.Writer, request string, launcher driver.Launcher) (*AskResult, error) {
	if row.Workdir != nil {
		seatfile.TrustGit(*row.Workdir)
	}
	engagement := &driver.Engagement{
		EngagementID:    row.EngagementID,
		Seat:            driver.SeatID(row.Seat),
		ModelRequested:  row.ModelRequested,
		Fence:           row.Fence,
		EffortRequested: row.EffortRequested,
		Turn:            row.Turns + 1,
		Workdir:         row.Workdir,
		OwnScratch:      ownsScratch(row),
	}
	applyErr := applyRow(row, launcher)
	if engagement.Project = opts.rules.view; applyErr == nil && engagement.Project == nil {
		engagement.Project, applyErr = projectView(row, row.ReadLimit, launcher, budgetEnv(opts))
	}
	if applyErr != nil {
		if err := FailAskStart(opts.RegistryRoot, row.EngagementID); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("engage: %w", applyErr)
	}
	engagement.Caller = callerForTurn(row, launcher, row.Fence, row.ReadLimit)
	if err := driver.CheckSignIn(ctx, launcher, engagement); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return refuseOnSignIn(opts, row, events, err)
	}

	turn := reachOfTurn(row, launcher, row.Fence, row.ReadLimit, nil)
	updated, err := registry.Update(opts.RegistryRoot, row.EngagementID, func(current *registry.Row) error {
		if current.State != registry.StateMinting {
			return fmt.Errorf("engage: %s is not minting (state=%s)", current.EngagementID, current.State)
		}
		current.State = registry.StateInvoking
		current.ReadLimit, current.SecretsLimit = row.ReadLimit, row.SecretsLimit
		current.Fence, current.FenceBasis = row.Fence, row.FenceBasis
		turn.saveTo(current)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("engage: save invoking state: %w", err)
	}
	row = updated
	lease := startProviderLease(opts, row, events, "consultant", launcher)
	defer lease.stop()
	engagement.FirstOutput = lease.firstOutput
	defer openHistory(ctx, row, opts.RegistryRoot, launcher, engagement, opts.Stderr)()

	if te, ok := launcher.(interface {
		EnableTelemetry(provstream.Emitter)
	}); ok {
		te.EnableTelemetry(&writerEmitter{w: events, agentID: opts.Seat, roleID: "consultant"})
	}

	env, invokeErr := runChecked(ctx, launcher, opts.Stderr, row.Fence, regrant(launcher, row), engagement, func(ctx context.Context) (*envelope.Envelope, error) {
		return launcher.Invoke(withSearchHome(ctx, opts), engagement, request)
	})
	lease.ended()
	if invokeErr != nil {
		msg := string(driver.RedactVendorLog([]byte(invokeErr.Error())))
		var vendorLog *envelope.VendorLog
		if env != nil {
			vendorLog = env.VendorLog
		}
		env = &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			EngagementID:    row.EngagementID,
			Turn:            engagement.Turn,
			Seat:            row.Seat,
			DriverTier:      string(launcher.Tier()),
			Status:          envelope.StatusError,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel(opts.ModelRequested),
			Usage:           envelope.CaptureFailedUsage(),
			Fence:           row.Fence,
			FenceBasis:      row.FenceBasis,
			Error:           &envelope.Error{Code: "driver_contract_violation", Message: msg},
			VendorLog:       vendorLog,
			StartedAt:       time.Now().UTC().Format(time.RFC3339),
			EndedAt:         time.Now().UTC().Format(time.RFC3339),
		}
	}
	recordSeatIdentity(env, launcher)
	if env.Fence == nil {
		env.Fence = row.Fence
	}
	if env.FenceBasis == "" {
		env.FenceBasis = row.FenceBasis
	}
	announceFenceDowngrade(opts.Stderr, row.Seat, env, row.Fence, false)

	var parseCoverage map[string]interface{}
	if tc, ok := launcher.(interface{ TelemetryCoverage() provstream.Coverage }); ok {
		parseCoverage = tc.TelemetryCoverage().ToMap()
	}

	var messageBlobSHA256 string
	artifactState := ArtifactContractNotApplied
	writeCapable := seatWriteCapable(launcher)
	artifactFence := artifactFence(row.Fence, env)
	if row.Workdir != nil && artifactContractApplies(artifactFence, writeCapable) {
		artifactState = ArtifactContractApplied
		messageBlobSHA256 = enforceAssignedArtifact(opts.BlobRoot, artifactPath(*row.Workdir, row.EngagementID), env)
	} else {
		refuseBlankAnswer(opts.BlobRoot, env)
	}

	return harvest(opts, row, events, env, parseCoverage, messageBlobSHA256, artifactState, fenceDowngradeForEvent(env, row.Fence), "")
}

func postRunHashMismatch(env *envelope.Envelope) bool {
	return env != nil && env.FenceDowngrade != nil && env.FenceDowngrade.Reason == envelope.FenceDowngradeReasonBinaryIdentityChanged
}

func policyMovedFence(env *envelope.Envelope) bool {
	return env.FenceDowngrade != nil && env.FenceDowngrade.Reason == envelope.FenceDowngradeReasonCompanyPolicy && fence.IsComplete(env.Fence)
}

func postRunHashMismatchRow(row *registry.Row) bool {
	return row != nil && row.PostRunFenceDowngrade != nil && row.PostRunFenceDowngrade.Reason == envelope.FenceDowngradeReasonBinaryIdentityChanged
}

func announceFenceDowngrade(stderr io.Writer, seat string, env *envelope.Envelope, preflight fence.Profile, capturesWorktree bool) {
	if postRunHashMismatch(env) {
		withheld := "its answer file was not used"
		if capturesWorktree {
			withheld += " and its worktree was not captured"
		}
		fmt.Fprintf(stderr, "peer: warning: the %s program changed during the run; %s\n", seat, withheld)
		return
	}
	if fsEnforcementWeakened(env.Fence, preflight) {
		fmt.Fprintf(stderr, "peer: warning: %s write limit weakened during the run: %s before, %s after\n", seat, preflight[fence.SlatFS].Enforcement, env.Fence[fence.SlatFS].Enforcement)
	}
}

type signInRowUpdater func(func(*registry.Row) error) (*registry.Row, error)

func signInRefusalCode(err error) string {
	switch driver.SignInCode(err) {
	case driver.SignInNotSignedIn:
		return "sign_in_required"
	case driver.SignInFenceSetupFail:
		return "fence_setup_failed"
	case driver.SignInContract:
		return "driver_contract_violation"
	case driver.SignInUnmeasured:
		return "sign_in_preflight_unmeasured"
	case driver.SignInSeatMissing:
		return "seat_unavailable"
	case driver.SignInTimedOut:
		return "sign_in_check_timed_out"
	default:
		return "driver_contract_violation"
	}
}

func refuseOnSignIn(opts AskOptions, row *registry.Row, events *pevent.Writer, signInErr error, updates ...signInRowUpdater) (*AskResult, error) {
	return refuseBeforeStart(opts, row, events, signInRefusalCode(signInErr), signInErr.Error(), updates...)
}

func refuseBeforeStart(opts AskOptions, row *registry.Row, events *pevent.Writer, code, message string, updates ...signInRowUpdater) (*AskResult, error) {
	if !fence.IsComplete(row.Fence) {
		row.Fence = fence.DegenerateProfile()
	}
	env := &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    row.EngagementID,
		Turn:            0,
		Seat:            row.Seat,
		DriverTier:      row.DriverTier,
		Status:          envelope.StatusRefused,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel(row.ModelRequested),
		Usage:           envelope.CaptureFailedUsage(),
		Fence:           row.Fence,
		FenceBasis:      row.FenceBasis,
		Error:           &envelope.Error{Code: code, Message: message},
		StartedAt:       time.Now().UTC().Format(time.RFC3339),
		EndedAt:         time.Now().UTC().Format(time.RFC3339),
	}
	env.Attachments = row.Attachments
	path, sha, stored, err := envelope.StoreIfAbsent(opts.EnvelopeRoot, env)
	if err != nil {
		return nil, fmt.Errorf("engage: store sign-in preflight envelope: %w", err)
	}
	if !stored {
		return nil, fmt.Errorf("engage: sign-in preflight receipt already exists for %s", row.EngagementID)
	}
	update := func(change func(*registry.Row) error) (*registry.Row, error) {
		return registry.Update(opts.RegistryRoot, row.EngagementID, change)
	}
	if len(updates) != 0 && updates[0] != nil {
		update = updates[0]
	}
	updated, err := update(func(current *registry.Row) error {
		if current.State != registry.StateMinting {
			return fmt.Errorf("engage: %s is not minting (state=%s)", current.EngagementID, current.State)
		}
		current.State = registry.StateError
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("engage: save sign-in preflight refusal state: %w", err)
	}
	*row = *updated
	finalizeAskParent(opts.RegistryRoot, row)
	if _, err := events.Append(row.EngagementID, pevent.EngagementFailed, "peer", row.Seat, map[string]interface{}{
		"turn":         0,
		"status":       string(envelope.StatusRefused),
		"error":        map[string]interface{}{"code": code, "message": message},
		"envelope_ref": pevent.EnvelopeRef{Path: path, SHA256: sha},
	}); err != nil {
		return nil, fmt.Errorf("engage: emit sign-in preflight failure: %w", err)
	}
	return &AskResult{EngagementID: row.EngagementID, DelegationID: row.DelegationID, Envelope: env, Refused: true, EffortRequested: row.EffortRequested}, nil
}

// fsEnforcementDowngrade is the original generic driver-report event shape.
// A typed record names binary identity drift; other driver reports retain this
// narrower evidence so event consumers can distinguish the two cases.
type fsEnforcementDowngrade struct {
	Slat      string            `json:"slat"`
	Preflight fence.Enforcement `json:"preflight"`
	Invoke    fence.Enforcement `json:"invoke"`
}

func fenceDowngradeForEvent(env *envelope.Envelope, preflight fence.Profile) interface{} {
	if env == nil {
		return nil
	}
	if env.FenceDowngrade != nil {
		return env.FenceDowngrade
	}
	if !fsEnforcementWeakened(env.Fence, preflight) {
		return nil
	}
	return &fsEnforcementDowngrade{
		Slat:      string(fence.SlatFS),
		Preflight: preflight[fence.SlatFS].Enforcement,
		Invoke:    env.Fence[fence.SlatFS].Enforcement,
	}
}

func artifactFence(preflight fence.Profile, env *envelope.Envelope) fence.Profile {
	if postRunHashMismatch(env) {
		return env.Fence
	}
	return preflight
}

func fsEnforcementWeakened(reported, preflight fence.Profile) bool {
	return enforcementStrength(reported[fence.SlatFS].Enforcement) < enforcementStrength(preflight[fence.SlatFS].Enforcement)
}

func enforcementStrength(value fence.Enforcement) int {
	switch value {
	case fence.Enforced:
		return 3
	case fence.Brokered:
		return 2
	case fence.Honor:
		return 1
	default:
		return 0
	}
}

const fenceConfigErrorCode = "fence_config_error"

func parentAdmissionRefusalCode(err error) (string, bool) {
	switch {
	case errors.Is(err, registry.ErrParentMissing):
		return "parent_missing", true
	case errors.Is(err, registry.ErrParentUnreadable):
		return "parent_unreadable", true
	default:
		var notSpawnable *registry.ErrParentNotSpawnable
		if errors.As(err, &notSpawnable) {
			return "parent_not_spawnable", true
		}
		return "", false
	}
}

type refusalRowPersistence struct {
	create func(*registry.Row) error
	save   func(*registry.Row) error
}

func refuseOnParentAdmission(opts AskOptions, row *registry.Row, events *pevent.Writer, launcher driver.Launcher, parentErr error, saveRow ...func(*registry.Row) error) (*AskResult, error) {
	code, ok := parentAdmissionRefusalCode(parentErr)
	if !ok {
		return nil, fmt.Errorf("engage: unexpected parent admission error: %w", parentErr)
	}
	if !fence.IsComplete(row.Fence) {
		row.Fence = fence.DegenerateProfile()
	}
	row.State = registry.StateError
	persist := func(r *registry.Row) error { return registry.Save(opts.RegistryRoot, r) }
	if len(saveRow) != 0 {
		persist = saveRow[0]
	}
	if err := persist(row); err != nil {
		return nil, fmt.Errorf("engage: save parent-refusal registry row: %w", err)
	}

	msg := parentErr.Error()
	env := &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    row.EngagementID,
		Turn:            0,
		Seat:            row.Seat,
		DriverTier:      row.DriverTier,
		Status:          envelope.StatusRefused,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel(row.ModelRequested),
		Usage:           envelope.CaptureFailedUsage(),
		Fence:           row.Fence,
		FenceBasis:      row.FenceBasis,
		Error:           &envelope.Error{Code: code, Message: msg},
		StartedAt:       time.Now().UTC().Format(time.RFC3339),
		EndedAt:         time.Now().UTC().Format(time.RFC3339),
	}
	recordSeatIdentity(env, launcher)
	env.Attachments = row.Attachments
	path, sha, err := envelope.Store(opts.EnvelopeRoot, env)
	if err != nil {
		return nil, fmt.Errorf("engage: store parent-refusal envelope: %w", err)
	}
	if _, err := events.Append(row.EngagementID, pevent.EngagementFailed, "peer", row.Seat, map[string]interface{}{
		"turn":         0,
		"status":       string(envelope.StatusRefused),
		"error":        map[string]interface{}{"code": code, "message": msg},
		"envelope_ref": pevent.EnvelopeRef{Path: path, SHA256: sha},
	}); err != nil {
		return nil, fmt.Errorf("engage: emit engagement_failed (parent refusal): %w", err)
	}
	return &AskResult{EngagementID: row.EngagementID, DelegationID: row.DelegationID, Envelope: env, Refused: true, EffortRequested: row.EffortRequested}, nil
}

func refusalCode(err error) string {
	var violation fence.Violation
	var violationPtr *fence.Violation
	var unenforced UnenforcedFenceError
	var missing *driver.SignInError
	var refused *role.Refusal
	switch {
	case errors.As(err, &refused):
		return refused.Code
	case errors.As(err, &missing):
		return signInRefusalCode(missing)
	case errors.As(err, &unenforced):
		return "fence_unenforced"
	case errors.As(err, &violation), errors.As(err, &violationPtr):
		return "fence_violation"
	}
	return fenceConfigErrorCode
}

func refuseOnFence(opts AskOptions, row *registry.Row, events *pevent.Writer, launcher driver.Launcher, ceilingProfile fence.Profile, fenceErr error, persistence ...refusalRowPersistence) (*AskResult, error) {
	code := refusalCode(fenceErr)
	msg := fenceErr.Error()
	if !fence.IsComplete(ceilingProfile) {
		ceilingProfile = fence.DegenerateProfile()
	}
	row.Fence = ceilingProfile
	row.FenceBasis = fence.BasisRefusedCeiling
	create := func(r *registry.Row) error { return registry.Create(opts.RegistryRoot, r) }
	save := func(r *registry.Row) error { return registry.Save(opts.RegistryRoot, r) }
	if len(persistence) != 0 {
		if persistence[0].create != nil {
			create = persistence[0].create
		}
		if persistence[0].save != nil {
			save = persistence[0].save
		}
	}
	if err := create(row); err != nil {
		if _, isParentRefusal := parentAdmissionRefusalCode(err); isParentRefusal {
			if saveErr := save(row); saveErr != nil {
				return nil, fmt.Errorf("engage: save fence-refusal registry row after parent refusal: %w", saveErr)
			}
		} else {
			return nil, fmt.Errorf("engage: create registry row: %w", err)
		}
	}
	env := &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    row.EngagementID,
		Turn:            0,
		Seat:            row.Seat,
		DriverTier:      row.DriverTier,
		Status:          envelope.StatusRefused,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel(row.ModelRequested),
		Usage:           envelope.CaptureFailedUsage(),
		Fence:           ceilingProfile,
		FenceBasis:      fence.BasisRefusedCeiling,
		Error:           &envelope.Error{Code: code, Message: msg},
		StartedAt:       time.Now().UTC().Format(time.RFC3339),
		EndedAt:         time.Now().UTC().Format(time.RFC3339),
	}
	recordSeatIdentity(env, launcher)
	env.Attachments = row.Attachments
	path, sha, err := envelope.Store(opts.EnvelopeRoot, env)
	if err != nil {
		return nil, fmt.Errorf("engage: store refusal envelope: %w", err)
	}
	updated, err := registry.Update(opts.RegistryRoot, row.EngagementID, func(current *registry.Row) error {
		current.State = registry.StateError
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("engage: save error state: %w", err)
	}
	*row = *updated
	if _, err := events.Append(row.EngagementID, pevent.EngagementFailed, "peer", row.Seat, map[string]interface{}{
		"turn":         0,
		"status":       string(envelope.StatusRefused),
		"error":        map[string]interface{}{"code": code, "message": msg},
		"envelope_ref": pevent.EnvelopeRef{Path: path, SHA256: sha},
	}); err != nil {
		return nil, fmt.Errorf("engage: emit engagement_failed (refusal): %w", err)
	}
	return &AskResult{EngagementID: row.EngagementID, DelegationID: row.DelegationID, Envelope: env, Refused: true, EffortRequested: row.EffortRequested}, nil
}

func harvest(opts AskOptions, row *registry.Row, events *pevent.Writer, env *envelope.Envelope, parseCoverage map[string]interface{}, messageBlobSHA256 string, artifactState ArtifactContractState, fenceDowngrade interface{}, recoveredIndexLock string) (*AskResult, error) {
	result := &AskResult{EngagementID: row.EngagementID, DelegationID: row.DelegationID, Envelope: env, EffortRequested: row.EffortRequested}
	// Check before writing: a late provider result must not replace a kill's receipt.
	current, err := registry.Load(opts.RegistryRoot, row.EngagementID)
	if err != nil {
		return nil, fmt.Errorf("engage: load %s before harvest: %w", row.EngagementID, err)
	}
	if current.State.Terminal() {
		preserveLateHarvestEvidence(opts, row.EngagementID, current.State, env)
		result.Failed = true
		return result, nil
	}
	env.Attachments = row.Attachments
	path, sha, stored, err := envelope.StoreIfAbsent(opts.EnvelopeRoot, env)
	if err != nil {
		return nil, fmt.Errorf("engage: store envelope: %w", err)
	}
	if !stored {
		// A terminal row permits the normal kill race; otherwise refuse an unexplained receipt.
		current, loadErr := registry.Load(opts.RegistryRoot, row.EngagementID)
		if loadErr != nil {
			return nil, fmt.Errorf("engage: reload %s after receipt collision: %w", row.EngagementID, loadErr)
		}
		if current.State.Terminal() {
			preserveLateHarvestEvidence(opts, row.EngagementID, current.State, env)
			result.Failed = true
			return result, nil
		}
		preserveLateHarvestEvidence(opts, row.EngagementID, "already recorded", env)
		return nil, fmt.Errorf("engage: receipt already exists for %s turn %d", row.EngagementID, env.Turn)
	}

	state := registry.StateIdle
	if env.Status != envelope.StatusSuccess {
		state = registry.StateError
		result.Failed = true
	}
	if env.Status == envelope.StatusRefused {
		result.Refused = true
	}
	now := time.Now().UTC().Format(time.RFC3339)
	terminal := false
	updated, err := registry.Update(opts.RegistryRoot, row.EngagementID, func(current *registry.Row) error {
		if current.State.Terminal() {
			terminal = true
			return nil
		}
		current.State = state
		current.Turns = env.Turn
		if postRunHashMismatch(env) && fence.IsComplete(env.Fence) {
			current.Fence = env.Fence
			current.FenceBasis = env.FenceBasis
			current.PostRunFenceDowngrade = env.FenceDowngrade
		}
		if policyMovedFence(env) {
			current.Fence, current.FenceBasis, current.SecretsLimit = env.Fence, env.FenceBasis, ""
		}
		if env.Continuation.ID != nil {
			current.Continuation = &registry.ContinuationRef{Kind: env.Continuation.Kind, ID: env.Continuation.ID, Scope: env.Continuation.Scope}
		}
		if env.Model.Observed != nil {
			current.ModelObserved = env.Model.Observed
		}
		current.LastTurnAt = &now
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("engage: save %s state: %w", state, err)
	}
	*row = *updated
	if terminal {
		result.Failed = true
		return result, nil
	}
	finalizeAskParent(opts.RegistryRoot, row)

	if env.Status == envelope.StatusSuccess {
		captureData := map[string]interface{}{
			"turn":         env.Turn,
			"status":       string(env.Status),
			"envelope_ref": pevent.EnvelopeRef{Path: path, SHA256: sha},
		}
		if parseCoverage != nil {
			captureData["parse_coverage"] = parseCoverage
		}
		if messageBlobSHA256 != "" {
			captureData["message_blob_sha256"] = messageBlobSHA256
		}
		if artifactState != "" {
			captureData["artifact_contract"] = string(artifactState)
		}
		if fenceDowngrade != nil {
			captureData["fence_downgrade"] = fenceDowngrade
		}
		if recoveredIndexLock != "" {
			captureData["recovered_index_lock"] = recoveredIndexLock
		}
		if _, err := events.Append(row.EngagementID, pevent.EngagementCaptured, "peer", row.Seat, captureData); err != nil {
			return nil, fmt.Errorf("engage: emit engagement_captured: %w", err)
		}
		return result, nil
	}

	errCode, errMsg := "unknown", "no error detail captured"
	if env.Error != nil {
		errCode, errMsg = env.Error.Code, env.Error.Message
	}
	failureData := map[string]interface{}{
		"turn":         env.Turn,
		"status":       string(env.Status),
		"error":        map[string]interface{}{"code": errCode, "message": errMsg},
		"envelope_ref": pevent.EnvelopeRef{Path: path, SHA256: sha},
	}
	if recoveredIndexLock != "" {
		failureData["recovered_index_lock"] = recoveredIndexLock
	}
	if fenceDowngrade != nil {
		failureData["fence_downgrade"] = fenceDowngrade
	}
	if _, err := events.Append(row.EngagementID, pevent.EngagementFailed, "peer", row.Seat, failureData); err != nil {
		return nil, fmt.Errorf("engage: emit engagement_failed: %w", err)
	}
	return result, nil
}

func preserveLateHarvestEvidence(opts AskOptions, engagementID string, terminalState registry.State, env *envelope.Envelope) {
	encoded, err := json.Marshal(env)
	if err != nil {
		if opts.Stderr != nil {
			fmt.Fprintf(opts.Stderr, "peer: warning: %s: answer arrived after it was %s and could not be encoded: %v\n", engagementID, terminalState, err)
		}
		return
	}
	ref, err := blob.Write(opts.BlobRoot, encoded)
	if err != nil {
		if opts.Stderr != nil {
			fmt.Fprintf(opts.Stderr, "peer: warning: %s: answer arrived after it was %s and could not be saved: %v\n", engagementID, terminalState, err)
		}
		return
	}
	responseRef := "none"
	if env.Response != nil {
		responseRef = fmt.Sprintf("sha256=%s store=%s blob_path=%s bytes=%d", env.Response.SHA256, env.Response.Store, env.Response.BlobPath, env.Response.Bytes)
	}
	if opts.Stderr != nil {
		fmt.Fprintf(opts.Stderr, "peer: warning: %s: answer arrived after it was %s; record saved at %s (sha256=%s), answer %s\n", engagementID, terminalState, ref.Path, ref.SHA256, responseRef)
	}
}

type providerPidReceiver interface {
	SetProviderPidCallback(cb func(pid int))
}

type providerLease struct {
	firstOutput func(time.Time)
	ended       func()
	stop        func()
}

func startProviderLease(opts AskOptions, row *registry.Row, events *pevent.Writer, roleID string, launcher driver.Launcher) providerLease {
	workdir := ""
	if row.Workdir != nil {
		workdir = *row.Workdir
	}
	observer := effect.New(opts.RepoRoot, workdir, row.Fence[fence.SlatFS].Mode == "readonly", opts.BaseRef, row.EngagementID+".result")
	observer.Observe(context.Background(), time.Now())
	clearObserver := events.SetEffectObserver(row.EngagementID, func() interface{} { return observer.Observe(context.Background(), time.Now()) })

	turn := row.Turns + 1
	record := func(what string, err error) {
		if err != nil && opts.Stderr != nil {
			fmt.Fprintf(opts.Stderr, "peer: warning: could not record when %s's %s: %v\n", row.EngagementID, what, err)
		}
	}
	engagementID := row.EngagementID
	ended := func() {
		record("provider ended", registry.RecordTurnEnded(opts.RegistryRoot, engagementID, turn, time.Now()))
	}

	starter := opts.startLease
	if starter == nil {
		starter = supervisor.Start
	}
	handle, _, err := starter(supervisor.Options{
		EngagementID: row.EngagementID,
		DriverTier:   row.DriverTier,
		LeaseDir:     opts.RegistryRoot,
		Events:       events,
		AgentID:      row.Seat,
		RoleID:       roleID,
	})
	if err != nil {
		fmt.Fprintf(opts.Stderr, "peer: warning: supervisor lease unavailable for %s: %v; continuing unleased\n", row.EngagementID, err)
		return providerLease{ended: ended, stop: clearObserver}
	}
	if pr, ok := launcher.(providerPidReceiver); ok {
		pr.SetProviderPidCallback(func(pid int) {
			at := time.Now()
			handle.SetProviderPidAt(pid, at)
			record("provider started", registry.RecordTurnStarted(opts.RegistryRoot, engagementID, turn, at))
		})
	}
	return providerLease{
		firstOutput: func(at time.Time) {
			handle.SetFirstOutputAt(at)
			record("first output arrived", registry.RecordTurnFirstOutput(opts.RegistryRoot, engagementID, turn, at))
		},
		ended: ended,
		stop: func() {
			if workerStopHook != nil {
				workerStopHook(row.EngagementID)
			}
			handle.Stop()
			if err := supervisor.RecordWorkerStopped(opts.RegistryRoot, row.EngagementID, time.Now()); err != nil && opts.Stderr != nil {
				fmt.Fprintf(opts.Stderr, "peer: warning: could not record that %s's worker stopped: %v\n", row.EngagementID, err)
			}
			clearObserver()
		},
	}
}

var workerStopHook func(engagementID string)
