// hire.go implements the `hire` verb: ask's launch transaction (mint,
// brief, register, fence, start-event, launch, harvest) plus the
// obligations ask deliberately never takes on: a worktree as registry
// state (step 3, before the fence check so the fence's ceiling can be
// worktree-scoped), a bead claimed before the provider is invoked (step 6),
// and — when --voices > 1 — a judge gate over the resulting candidates with
// the loser archived, never destroyed, by the reaper.
package engage

import (
	"context"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"io"
	"os"
	"regexp"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

var fullCommitOID = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)

// HireOptions configures one `peer hire <seat> "<brief>"` run.
type HireOptions struct {
	MCPConfig *hireauth.Config
	binding   *hireauth.Binding
	election  *electionAttempt
	mcpJudge  gate.Judge

	planned        *plannedMint
	plannedVoice   int
	delegationID   string
	ledgerOverride registry.LedgerMode
	Source         *registry.Source
	Brief          string
	Seat           string
	ModelRequested string
	// EffortRequested is the codex seat's resolved reasoning-effort override
	// (askseat.ResolveEffort's result). Empty for every seat but codex.
	EffortRequested string
	// Voices is how many independent worktree+fence engagements this hire
	// deploys against the identical brief. Each voice is its own registry
	// row — "voices is not parentage": they are siblings under one hire
	// call, not a parent/child engagement tree.
	Voices int

	// Unfenced accepts a grant whose fs slat is only honoured, which hire
	// otherwise refuses (UnenforcedFenceError). When fs is enforced it
	// requests fs=live instead, which an enforcing driver's ceiling refuses.
	// Either way it needs UnfencedConfirmed.
	Unfenced          bool
	UnfencedConfirmed bool

	// ParentBeadID, if set, makes the hired bead a child of it. A hire with
	// no --parent still gets its own bead; the parent is left alone.
	ParentBeadID string
	BeadActor    string
	BeadRunner   bead.Runner

	// Role is the persona and limits every voice runs under. Nil means neither.
	Role *role.Role
	// Getenv finds the operator's policy. Nil means the process environment.
	Getenv func(string) string
	rules  launchRules

	RepoRoot     string
	WorktreeRoot string
	ArchiveRoot  string
	BaseRef      string
	baseBranch   string

	RegistryRoot string
	BlobRoot     string
	EnvelopeRoot string
	LogDir       string

	SessionID string
	RunID     string

	Judge gate.Judge // nil is legal; gate.Pick degrades honestly (see gate.go)

	Stderr io.Writer

	// Build is the launcher's self-description for the durable started event.
	// It is nil for library callers that do not own a binary build identity.
	Build *BuildRecord

	startLease leaseStarter
}

// BuildRecord distinguishes an engagement that was allowed to use the shared
// ledger from a local-only development engagement. It intentionally carries
// only the build facts the operator needs to audit that distinction.
type BuildRecord struct {
	Stamped bool   `json:"stamped"`
	Dirty   bool   `json:"dirty"`
	Release bool   `json:"release"`
	Version string `json:"version"`
	Ledger  string `json:"-"`
}

func hireStartedData(opts HireOptions, data map[string]interface{}) map[string]interface{} {
	data = withRoleEvent(data, opts.Role)
	if opts.Build == nil {
		return data
	}
	data["build"] = struct {
		Stamped bool   `json:"stamped"`
		Dirty   bool   `json:"dirty"`
		Release bool   `json:"release"`
		Version string `json:"version"`
	}{
		Stamped: opts.Build.Stamped,
		Dirty:   opts.Build.Dirty,
		Release: opts.Build.Release,
		Version: opts.Build.Version,
	}
	data["ledger"] = opts.Build.Ledger
	return data
}

// HireVoice is one seat's outcome within a hire call.
type HireVoice struct {
	EngagementID string
	BranchName   string
	Workdir      string
	Row          *registry.Row
	Envelope     *envelope.Envelope
	Refused      bool
	Failed       bool
	// Capture reports what the orchestrator-side retrieval contract did with
	// the bytes this voice left in its worktree.
	Capture worktree.CaptureResult
	// CaptureError is non-nil when the work could not be committed. The
	// engagement is still returned, but it is terminally failed: a caller
	// must never mistake an uncaptured lane for a deliverable. The bytes
	// remain on disk and the worktree is never destroyed without an archive.
	CaptureError error
	// LedgerApplied reports what the ledger broker did with each bead
	// intent this voice wrote to its worktree's intent file — the same
	// "result struct records what actually happened" shape as Capture,
	// applied to the seat's bd intents instead of its git bytes. Empty when
	// the seat wrote no intents.
	LedgerApplied []bead.AppliedIntent
	// LedgerIntentError is non-nil when the intent file itself could not be
	// read (e.g. malformed JSON). Never fatal to the voice: a broken intent
	// file is reported and the hire still completes.
	LedgerIntentError error
}

// HireResult is the full outcome of one `hire` call.
type HireResult struct {
	Voices []*HireVoice
	BeadID string
	// DelegationID is the one dlg_ handle shared by every voice in Voices.
	DelegationID string
	GateDecision *gate.Decision // nil when one voice ran, or when none finished
	// ArchivedLosers records the reaper's archive result for every
	// non-winning voice, keyed by engagement id.
	ArchivedLosers map[string]*reaper.ArchiveLoserResult
}

func normalizeHireOptions(opts HireOptions, requireBrief bool) (HireOptions, error) {
	if requireBrief && opts.Brief == "" {
		return HireOptions{}, fmt.Errorf("engage: hire: empty brief")
	}
	if opts.Voices <= 0 {
		opts.Voices = 1
	}
	if opts.Unfenced && !opts.UnfencedConfirmed {
		return HireOptions{}, fmt.Errorf("engage: hire: --unfenced requires double confirmation (--confirm-unfenced) before any fence is even requested")
	}
	if opts.RepoRoot == "" {
		opts.RepoRoot = "."
	}
	if opts.Source == nil {
		source := registry.CaptureSource(opts.RepoRoot)
		opts.Source = &source
	}
	if opts.WorktreeRoot == "" {
		opts.WorktreeRoot = stateroot.Path("worktrees")
	}
	if opts.ArchiveRoot == "" {
		opts.ArchiveRoot = stateroot.Path("archive")
	}
	if opts.BaseRef == "" {
		opts.BaseRef = "HEAD"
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
	if opts.BeadRunner == nil {
		opts.BeadRunner = bead.CLIRunner{}
		if recordedLedgerMode(opts) != registry.LedgerSharedBeads {
			opts.BeadRunner = bead.NoopRunner{}
		}
	}
	return opts, nil
}

func resolveHireBaseRef(ctx context.Context, opts *HireOptions) error {
	base, err := worktree.ResolveRef(ctx, opts.RepoRoot, opts.BaseRef)
	if err != nil {
		return err
	}
	opts.baseBranch = worktree.LocalBranch(ctx, opts.RepoRoot, opts.BaseRef)
	opts.BaseRef = base
	return nil
}

// HireMintResult is the durable receipt MintHire returns to a caller that
// intends to detach: enough to spawn a __hire-worker (the engagement id)
// and enough to report to the human before that worker has run at all —
// mirrors AskResult's minting-only shape.
type HireMintResult struct {
	// Private custody requires an explicit safe transport projection.
	Planned      *PlannedMintCustody `json:"-"`
	EngagementID string
	// DelegationID is the dlg_ handle this mint minted or reused — shared
	// by EngagementID above and every id in Voices below.
	DelegationID string
	BeadID       string
	Workdir      string
	BranchName   string
	// Refused is set when the fence itself refused before any registry row
	// reached state=invoking — same terminal shape as AskResult.Refused;
	// there is nothing left to resume, so the caller must not spawn a
	// worker.
	Refused      bool
	RefusedVoice *HireVoice

	// Voices lists every voice id minted under a parent (N>1 only) — the
	// caller spawns one __hire-worker per entry with Refused==false. Empty
	// for the N==1 path: no parent row, and the single voice id is
	// EngagementID above.
	Voices []HireMintVoice
}

// HireMintVoice is one sibling voice minted under a parent hire. Refused
// mirrors HireMintResult.Refused's meaning at the per-voice level: a
// refused voice already has a terminal registry row and must not get a
// worker spawned for it.
type HireMintVoice struct {
	EngagementID string
	Refused      bool
}

func hireBeadTitle(brief string, n int) string {
	word := "voice"
	if n != 1 {
		word = "voices"
	}
	return fmt.Sprintf("hire: %s (%d %s dispatched)", truncateForTitle(brief, 72), n, word)
}

// MintHire publishes the durable pre-launch receipts for a detached hire and
// returns before any voice's provider is invoked. ResumeHire is the only
// path permitted to advance a resulting minting voice row.
//
// Voices==1: the bead, the worktree, the fenced registry row at
// state=minting, no parent row at all.
//
// Voices>1: mints one parent engagement row at state=invoking that the N
// detached voice workers rendezvous on — see mintParentHire. The
// cross-process last-finisher election exists to run the gate exactly
// once across those N workers.
func MintHire(ctx context.Context, opts HireOptions, launcher driver.Launcher) (*HireMintResult, error) {
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		return nil, err
	}
	if err := worktree.CheckCaptureGit(ctx, opts.RepoRoot); err != nil {
		return nil, fmt.Errorf("engage: hire: nothing was started: %w", err)
	}
	if err := resolveHireBaseRef(ctx, &opts); err != nil {
		return nil, fmt.Errorf("engage: hire: resolve base ref: %w", err)
	}
	if opts.rules, err = checkHireLaunch(opts, launcher); err != nil {
		return nil, fmt.Errorf("engage: hire: %w", err)
	}
	if opts.Voices > 1 {
		return mintParentHire(ctx, opts, launcher)
	}

	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		return nil, fmt.Errorf("engage: hire: open event writer: %w", err)
	}

	beadTitle := hireBeadTitle(opts.Brief, 1)
	beadID, err := opts.BeadRunner.Create(ctx, beadTitle, opts.Brief, opts.ParentBeadID, opts.BeadActor)
	if err != nil {
		return nil, fmt.Errorf("engage: hire: create bead: %w", err)
	}
	if err := opts.BeadRunner.Claim(ctx, beadID, opts.BeadActor); err != nil {
		return nil, fmt.Errorf("engage: hire: claim bead %s: %w", beadID, err)
	}

	prep, refused, err := prepareHireVoice(ctx, opts, launcher, events, beadID, "")
	if err != nil {
		releaseBead(ctx, opts, beadID, opts.BeadActor,
			fmt.Sprintf("hire: voice failed to launch: %v", err))
		return nil, fmt.Errorf("engage: hire: %w", err)
	}
	if refused != nil {
		return &HireMintResult{BeadID: beadID, DelegationID: refused.Row.DelegationID, Refused: true, RefusedVoice: refused}, nil
	}
	return &HireMintResult{
		EngagementID: prep.row.EngagementID,
		DelegationID: prep.row.DelegationID,
		BeadID:       beadID,
		Workdir:      prep.workdir,
		BranchName:   prep.branchName,
	}, nil
}

func recordedBeadActor(opts HireOptions) string {
	if _, noop := opts.BeadRunner.(bead.NoopRunner); noop {
		return ""
	}
	return opts.BeadActor
}

func recordedLedgerMode(opts HireOptions) registry.LedgerMode {
	if opts.ledgerOverride != "" {
		return opts.ledgerOverride
	}
	if opts.Build != nil {
		switch mode := registry.LedgerMode(opts.Build.Ledger); mode {
		case registry.LedgerSharedBeads, registry.LedgerSkippedDevBuild, registry.LedgerSkippedInternalNoBead:
			return mode
		}
	}
	if _, noop := opts.BeadRunner.(bead.NoopRunner); noop {
		return registry.LedgerSkippedInternalNoBead
	}
	return registry.LedgerSharedBeads
}

// A surface that prints the remedy as its own line trims this.
const UnfencedRemedy = ". Pass --unfenced --confirm-unfenced to run without the limit"

// UnenforcedFenceError refuses an ask or hire whose seat can only honour its
// filesystem boundary. An untested vendor version alone warns and runs; see
// runsUntested. --unfenced --confirm-unfenced is the only way past this.
type UnenforcedFenceError struct {
	Seat   string
	Detail *string
}

func (e UnenforcedFenceError) Error() string {
	why := "this machine does not enforce the limit"
	if e.Detail != nil && *e.Detail != "" {
		why = *e.Detail
	}
	return fmt.Sprintf("%s can't be write-limited: %s", e.Seat, why) + UnfencedRemedy
}

func grantWriteLimited(launcher driver.Launcher, seat string, req fence.Request, unfenced bool) (fence.Profile, error) {
	granted, err := launcher.Fence(req)
	if missing := driver.CheckInstalled(launcher); missing != nil {
		return granted, missing
	}
	if err == nil && !unfenced && granted[fence.SlatFS].Enforcement == fence.Honor && !runsUntested(launcher) {
		err = UnenforcedFenceError{Seat: seat, Detail: granted[fence.SlatFS].Detail}
	}
	return granted, err
}

func runsUntested(launcher driver.Launcher) bool {
	w, ok := launcher.(driver.UntestedVersionWarner)
	return ok && w.UntestedVersionWarning() != ""
}

func defaultHireRequest() fence.Request {
	return fence.Request{
		fence.SlatFS:       "worktree",
		fence.SlatLedger:   "write",
		fence.SlatNet:      "deny",
		fence.SlatServices: "deny",
		fence.SlatSecrets:  "deny",
	}
}

// ResumeHire continues exactly one durable minting hire. It exists for the
// detached CLI worker (__hire-worker): it reuses the engagement id and
// persisted brief blob rather than minting a second identifier or relying
// on the parent process's memory (mirrors ResumeAsk).
func ResumeHire(ctx context.Context, engagementID string, opts HireOptions, launcher driver.Launcher) (*HireResult, error) {
	if engagementID == "" {
		return nil, fmt.Errorf("engage: empty engagement id")
	}
	opts, err := normalizeHireOptions(opts, false)
	if err != nil {
		return nil, err
	}
	row, err := registry.Load(opts.RegistryRoot, engagementID)
	if err != nil {
		return nil, fmt.Errorf("engage: load minting row %s: %w", engagementID, err)
	}
	if row.Verb != "hire" || row.State != registry.StateMinting {
		return nil, fmt.Errorf("engage: %s is not a resumable minting hire", engagementID)
	}
	if row.BeadID == nil {
		return nil, fmt.Errorf("engage: resumable hire row %s has no bead id", engagementID)
	}
	if row.Workdir == nil {
		return nil, fmt.Errorf("engage: resumable hire row %s has no workdir", engagementID)
	}
	opts, err = PrepareRecoveredHireOptions(ctx, row, opts)
	if err != nil {
		return nil, err
	}
	beadID := *row.BeadID
	workdir := *row.Workdir
	if row.BaseCommit != "" {
		if !fullCommitOID.MatchString(row.BaseCommit) {
			return nil, fmt.Errorf("engage: resumable hire row %s has invalid base_commit", engagementID)
		}
		opts.BaseRef = row.BaseCommit
	} else if !fullCommitOID.MatchString(opts.BaseRef) {
		// Only rows minted before base_commit custody lack a mint-time SHA.
		base, err := worktree.ResolveRef(ctx, workdir, "HEAD")
		if err != nil {
			return nil, fmt.Errorf("engage: resume hire: resolve legacy base ref: %w", err)
		}
		opts.BaseRef = base
	}
	if err := worktree.CheckCaptureGit(ctx, opts.RepoRoot); err != nil {
		return nil, fmt.Errorf("engage: resume hire: the seat was not started: %w", err)
	}
	branchName := fmt.Sprintf("hire/%s-%s", row.Seat, engagementID)

	var briefBytes []byte
	if opts.binding != nil {
		briefBytes, err = (resultread.Reader{BlobRoot: opts.BlobRoot}).ReadVerifiedBlobLimited(ctx, row.Brief.Path, row.Brief.SHA256, row.Brief.Bytes, 2<<20)
	} else {
		briefBytes, err = fsutil.ReadFile(row.Brief.Path)
	}
	if err != nil {
		return nil, fmt.Errorf("engage: read brief for %s: %w", engagementID, err)
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		return nil, fmt.Errorf("engage: open event writer: %w", err)
	}
	events.SetWriterDelegationID(row.DelegationID)

	opts.Seat = row.Seat
	opts.ModelRequested = row.ModelRequested
	opts.EffortRequested = row.EffortRequested

	prep := &hirePrep{
		row:            row,
		workdir:        workdir,
		branchName:     branchName,
		effectiveBrief: string(briefBytes),
		granted:        row.Fence,
	}
	var v *HireVoice
	if _, refused := recheckLaunch(opts.Getenv, row, launcher, opts.RepoRoot); refused != nil {
		v, err = refuseHireVoice(ctx, opts, events, prep, refusalCode(refused), refused)
	} else {
		prep.granted = row.Fence
		v, err = invokeHireVoice(ctx, opts, launcher, events, prep)
	}
	if err != nil {
		return nil, err
	}
	result := &HireResult{BeadID: beadID, DelegationID: row.DelegationID, ArchivedLosers: map[string]*reaper.ArchiveLoserResult{}, Voices: []*HireVoice{v}}

	if v.Row.ParentEngagementID != nil {
		return runElectionAndMaybeFinish(ctx, opts, events, result, *v.Row.ParentEngagementID)
	}
	return finishSingleVoiceHire(ctx, opts, result)
}

// Hire runs the launch transaction for Voices independent worktree-scoped
// engagements against the same brief, then (when Voices > 1) gates them and
// archives the losers.
func Hire(ctx context.Context, opts HireOptions, launcher driver.Launcher) (*HireResult, error) {
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		return nil, err
	}
	if err := worktree.CheckCaptureGit(ctx, opts.RepoRoot); err != nil {
		return nil, fmt.Errorf("engage: hire: nothing was started: %w", err)
	}
	if err := resolveHireBaseRef(ctx, &opts); err != nil {
		return nil, fmt.Errorf("engage: hire: resolve base ref: %w", err)
	}
	if opts.rules, err = checkHireLaunch(opts, launcher); err != nil {
		return nil, fmt.Errorf("engage: hire: %w", err)
	}
	if opts.delegationID == "" {
		opts.delegationID, err = idgen.NewDelegationID()
		if err != nil {
			return nil, fmt.Errorf("engage: hire: mint delegation id: %w", err)
		}
	}

	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		return nil, fmt.Errorf("engage: hire: open event writer: %w", err)
	}

	beadTitle := hireBeadTitle(opts.Brief, opts.Voices)
	beadID, err := opts.BeadRunner.Create(ctx, beadTitle, opts.Brief, opts.ParentBeadID, opts.BeadActor)
	if err != nil {
		return nil, fmt.Errorf("engage: hire: create bead: %w", err)
	}
	if err := opts.BeadRunner.Claim(ctx, beadID, opts.BeadActor); err != nil {
		return nil, fmt.Errorf("engage: hire: claim bead %s: %w", beadID, err)
	}

	result := &HireResult{BeadID: beadID, DelegationID: opts.delegationID, ArchivedLosers: map[string]*reaper.ArchiveLoserResult{}}

	for i := 0; i < opts.Voices; i++ {
		voice, verr := hireOneVoice(ctx, opts, launcher, events, beadID)
		if verr != nil {
			releaseBead(ctx, opts, beadID, opts.BeadActor,
				fmt.Sprintf("hire: voice %d/%d failed to launch: %v", i+1, opts.Voices, verr))
			return result, fmt.Errorf("engage: hire: voice %d/%d: %w", i+1, opts.Voices, verr)
		}
		result.Voices = append(result.Voices, voice)
	}

	if len(result.Voices) == 1 {
		return finishSingleVoiceHire(ctx, opts, result)
	}
	return finishCompetingHire(ctx, opts, events, result)
}

var ledgerBrokerBrief = fmt.Sprintf(`LEDGER BROKER — read before touching bd.

Your worktree is fenced: you cannot reach the shared bd/Dolt server, and
running the `+"`bd`"+` CLI directly will fail (or, if it appears to succeed,
is not to be trusted). To record bead state, append one JSON line per
intent to %s (relative to your working directory), using ONLY these two
operations:

  {"op":"comment-add","id":"<bead-id>","args":{"comment":"<text>"}}
  {"op":"close","id":"<bead-id>","args":{"reason":"<text>"}}

The orchestrator reads this file after your turn ends. Comments are applied
to any bead. Closes are proposals: a close is applied only for the tracking
bead peer created for this hire, and a close for any other bead, including
any bead your brief asks you to work on, is held for the orchestrator's
review and not applied. Do not attempt to invoke bd yourself.

---

`, bead.IntentFileName)

const localHireBrief = "This hire is not recorded in an issue tracker. Do not run bd.\n\n---\n\n"

func localLedgerGrant(row *registry.Row, granted fence.Profile) {
	ledger, ok := granted[fence.SlatLedger]
	if !ok || !row.SkipsSharedLedger() || ledger.Enforcement != fence.Brokered {
		return
	}
	ledger.Summary = "This hire is local, so peer records nothing in Beads for it."
	ledger.How = "peer ignores any Beads changes the seat writes down."
	ledger.Detail = fence.Detail(ledger.How)
	granted[fence.SlatLedger] = ledger
}

type hirePrep struct {
	row            *registry.Row
	workdir        string
	branchName     string
	effectiveBrief string
	granted        fence.Profile
}

func hireOneVoice(ctx context.Context, opts HireOptions, launcher driver.Launcher, events *pevent.Writer, beadID string) (*HireVoice, error) {
	prep, refused, err := prepareHireVoice(ctx, opts, launcher, events, beadID, "")
	if err != nil {
		return nil, err
	}
	if refused != nil {
		return refused, nil
	}
	return invokeHireVoice(ctx, opts, launcher, events, prep)
}

func prepareHireVoice(ctx context.Context, opts HireOptions, launcher driver.Launcher, events *pevent.Writer, beadID string, parentEngagementID string) (*hirePrep, *HireVoice, error) {
	if !fullCommitOID.MatchString(opts.BaseRef) {
		return nil, nil, fmt.Errorf("engage: hire: base ref must be a full immutable commit OID")
	}
	engagementID, err := hireVoiceID(opts)
	if err != nil {
		return nil, nil, fmt.Errorf("mint engagement id: %w", err)
	}
	delegationID := opts.delegationID
	if delegationID == "" {
		delegationID, err = idgen.NewDelegationID()
		if err != nil {
			return nil, nil, fmt.Errorf("mint delegation id: %w", err)
		}
	}
	events.SetWriterDelegationID(delegationID)
	name := fmt.Sprintf("hire-%s-%s", opts.Seat, engagementID[len(engagementID)-6:])
	branchName := fmt.Sprintf("hire/%s-%s", opts.Seat, engagementID)

	plannedStage(opts, "voice_worktree", engagementID)
	workdir, err := worktree.Create(ctx, opts.RepoRoot, opts.WorktreeRoot, engagementID, branchName, opts.BaseRef)
	if err != nil {
		return nil, nil, fmt.Errorf("create worktree: %w", err)
	}

	if opts.planned != nil {
		opts.planned.c.Members[opts.plannedVoice].Worktree = MintConfirmed
		opts.planned.c.Members[opts.plannedVoice].Workdir = workdir
	}
	fenceReq := defaultHireRequest()
	ledger := registry.Row{Ledger: recordedLedgerMode(opts)}
	ledgerBrief := ledgerBrokerBrief
	if ledger.SkipsSharedLedger() {
		fenceReq[fence.SlatLedger] = "none"
		ledgerBrief = localHireBrief
	}
	granted, fenceErr := grantWriteLimited(launcher, opts.Seat, fenceReq, opts.Unfenced)
	if fenceErr == nil && opts.Unfenced && granted[fence.SlatFS].Enforcement != fence.Honor {
		fenceReq[fence.SlatFS] = "live"
		granted, fenceErr = launcher.Fence(fenceReq)
	}
	localLedgerGrant(&ledger, granted)

	if fenceErr == nil {
		fenceErr = opts.rules.check("hire", launcher, fenceReq, granted)
	}
	if fenceErr == nil {
		fenceErr = opts.rules.checkHidden("hire", launcher, workdir)
	}

	fenceAdvisory := ""
	if advisor, ok := launcher.(driver.FenceAdvisor); ok {
		fenceAdvisory = advisor.FenceAdvisory(fenceReq)
	}
	hireArtifactPath := artifactPath(workdir, engagementID)
	effectiveBrief := briefArtifactPreambleForGrant(granted, launcher, hireArtifactPath) + fenceAdvisory + ledgerBrief + opts.Role.Compose(opts.Brief)

	plannedStage(opts, "voice_brief", engagementID)
	briefRef, err := blob.Write(opts.BlobRoot, []byte(effectiveBrief))
	if err != nil {
		return nil, nil, fmt.Errorf("write brief blob: %w", err)
	}

	if opts.planned != nil {
		opts.planned.c.Members[opts.plannedVoice].Brief = MintConfirmed
		b := registry.BriefRef{SHA256: briefRef.SHA256, Path: briefRef.Path, Bytes: briefRef.Bytes}
		opts.planned.c.Members[opts.plannedVoice].BriefRef = &b
	}
	beadIDCopy := beadID
	workdirCopy := workdir
	row := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            engagementID,
		DelegationID:            delegationID,
		Name:                    name,
		Verb:                    "hire",
		Source:                  opts.Source,
		Seat:                    opts.Seat,
		Role:                    roleRecord(opts.Role),
		ReadLimit:               opts.rules.readLimit("hire"),
		SecretsLimit:            opts.rules.secretsLimit(),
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
		FenceRequest:    fenceReq,
		Workdir:         &workdirCopy,
		BaseCommit:      opts.BaseRef,
		BaseBranch:      opts.baseBranch,
		BeadID:          &beadIDCopy,
		BeadActor:       recordedBeadActor(opts),
		Ledger:          ledger.Ledger,
		Turns:           0,
		ModelRequested:  opts.ModelRequested,
		EffortRequested: opts.EffortRequested,
		CreatedAt:       hireCreatedAt(opts),
	}
	if parentEngagementID != "" {
		parentCopy := parentEngagementID
		row.ParentEngagementID = &parentCopy
	}

	if fenceErr != nil {
		askOpts := AskOptions{EnvelopeRoot: opts.EnvelopeRoot, RegistryRoot: opts.RegistryRoot}
		if opts.planned != nil {
			opts.planned.c.Members[opts.plannedVoice].FenceRefused = true
		}
		res, rerr := refuseOnFence(askOpts, row, events, launcher, granted, fenceErr, refusalRowPersistence{
			create: func(next *registry.Row) error { return createHireRow(opts, next, false) },
			save:   func(next *registry.Row) error { return saveHireRefusalRow(opts, next) },
		})
		if rerr != nil {
			return nil, nil, rerr
		}
		if opts.planned != nil {
			opts.planned.c.Members[opts.plannedVoice].Event = MintConfirmed
		}
		return nil, &HireVoice{EngagementID: engagementID, BranchName: branchName, Workdir: workdir, Row: row, Envelope: res.Envelope, Refused: true}, nil
	}
	row.Fence = granted
	row.FenceBasis = fence.BasisApplied
	if line := fence.WarningLine(opts.Seat, granted); line != "" {
		fmt.Fprintln(opts.Stderr, line)
	}

	if err := createHireRow(opts, row, false); err != nil {
		if _, isParentRefusal := parentAdmissionRefusalCode(err); isParentRefusal {
			askOpts := AskOptions{EnvelopeRoot: opts.EnvelopeRoot, RegistryRoot: opts.RegistryRoot}
			res, refusalErr := refuseOnParentAdmission(askOpts, row, events, launcher, err, func(next *registry.Row) error {
				return saveHireRefusalRow(opts, next)
			})
			if refusalErr != nil {
				return nil, nil, refusalErr
			}
			if opts.planned != nil {
				opts.planned.c.Members[opts.plannedVoice].Event = MintConfirmed
			}
			return nil, &HireVoice{EngagementID: engagementID, BranchName: branchName, Workdir: workdir, Row: row, Envelope: res.Envelope, Refused: true}, nil
		}
		return nil, nil, fmt.Errorf("create registry row: %w", err)
	}

	plannedStage(opts, "voice_event", engagementID)
	if _, err := events.Append(engagementID, pevent.EngagementStarted, "peer", opts.Seat, hireStartedData(opts, map[string]interface{}{
		"verb":         "hire",
		"seat":         opts.Seat,
		"driver_tier":  string(launcher.Tier()),
		"fence":        granted,
		"brief_sha256": briefRef.SHA256,
		"workdir":      workdir,
		"bead_id":      beadID,
	})); err != nil {
		return nil, nil, fmt.Errorf("emit engagement_started: %w", err)
	}

	if opts.planned != nil {
		opts.planned.c.Members[opts.plannedVoice].Event = MintConfirmed
	}
	return &hirePrep{
		row:            row,
		workdir:        workdir,
		branchName:     branchName,
		effectiveBrief: effectiveBrief,
		granted:        granted,
	}, nil, nil
}

func refuseHireVoice(ctx context.Context, opts HireOptions, events *pevent.Writer, prep *hirePrep, code string, refused error) (*HireVoice, error) {
	update := func(change func(*registry.Row) error) (*registry.Row, error) {
		if opts.planned != nil {
			opts.planned.c.FailureStage = "voice_sign_in_refusal_row"
			opts.planned.c.Members[opts.plannedVoice].Row = MintUnknown
		}
		updated, updateErr := registry.Update(opts.RegistryRoot, prep.row.EngagementID, func(current *registry.Row) error {
			if authorityErr := checkHireAuthority(ctx, opts, current); authorityErr != nil {
				return authorityErr
			}
			return change(current)
		})
		if updateErr == nil && opts.planned != nil {
			opts.planned.c.Members[opts.plannedVoice].Row = MintConfirmed
		}
		return updated, updateErr
	}
	result, refusalErr := refuseBeforeStart(AskOptions{RegistryRoot: opts.RegistryRoot, EnvelopeRoot: opts.EnvelopeRoot}, prep.row, events, code, refused.Error(), update)
	if refusalErr != nil {
		return nil, refusalErr
	}
	if opts.planned != nil {
		opts.planned.c.Members[opts.plannedVoice].Event = MintConfirmed
	}
	return &HireVoice{
		EngagementID: prep.row.EngagementID,
		BranchName:   prep.branchName,
		Workdir:      prep.workdir,
		Row:          prep.row,
		Envelope:     result.Envelope,
		Refused:      true,
	}, nil
}

func invokeHireVoice(ctx context.Context, opts HireOptions, launcher driver.Launcher, events *pevent.Writer, prep *hirePrep) (*HireVoice, error) {
	if !fullCommitOID.MatchString(opts.BaseRef) {
		return nil, fmt.Errorf("engage: hire: invoke voice requires a full immutable base commit OID")
	}
	row := prep.row
	if err := checkHireAuthority(ctx, opts, row); err != nil {
		return nil, err
	}
	if err := applyRow(row, launcher); err != nil {
		return nil, fmt.Errorf("engage: %w", err)
	}
	workdir := prep.workdir
	if lane, err := worktree.OpenLane(ctx, workdir, opts.RepoRoot); err == nil {
		seatfile.KnowGit(workdir, lane.AdminDir())
	}
	branchName := prep.branchName
	effectiveBrief := prep.effectiveBrief
	granted := prep.granted
	engagementID := row.EngagementID
	workdirCopy := workdir
	invokingStartedAt := time.Now().UTC()
	engagement := &driver.Engagement{
		EngagementID:    engagementID,
		Seat:            driver.SeatID(opts.Seat),
		ModelRequested:  opts.ModelRequested,
		Fence:           granted,
		EffortRequested: opts.EffortRequested,
		Turn:            1,
		Workdir:         &workdirCopy,
		BaseCommit:      opts.BaseRef,
	}
	if err := driver.CheckSignIn(ctx, launcher, engagement); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return refuseHireVoice(ctx, opts, events, prep, signInRefusalCode(err), err)
	}

	updated, err := registry.Update(opts.RegistryRoot, row.EngagementID, func(current *registry.Row) error {
		if e := checkHireAuthority(ctx, opts, current); e != nil {
			return e
		}
		if current.State != registry.StateMinting {
			return fmt.Errorf("engage: %s is not minting (state=%s)", current.EngagementID, current.State)
		}
		current.State = registry.StateInvoking
		current.ReadLimit, current.SecretsLimit = row.ReadLimit, row.SecretsLimit
		current.Fence, current.FenceBasis = row.Fence, row.FenceBasis
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("save invoking state: %w", err)
	}
	row = updated
	lease := startProviderLease(AskOptions{
		RepoRoot:     opts.RepoRoot,
		RegistryRoot: opts.RegistryRoot,
		Stderr:       opts.Stderr,
		startLease:   opts.startLease,
		BaseRef:      opts.BaseRef,
	}, row, events, "consultant", launcher)
	defer lease.stop()
	engagement.FirstOutput = lease.firstOutput

	if te, ok := launcher.(interface {
		EnableTelemetry(provstream.Emitter)
	}); ok {
		te.EnableTelemetry(&writerEmitter{w: events, agentID: opts.Seat, roleID: "consultant"})
	}

	env, invokeErr := runChecked(ctx, launcher, opts.Stderr, granted, regrant(launcher, row), engagement, func(ctx context.Context) (*envelope.Envelope, error) {
		return launcher.Invoke(withSearchHome(ctx, AskOptions{RegistryRoot: opts.RegistryRoot, BlobRoot: opts.BlobRoot, EnvelopeRoot: opts.EnvelopeRoot, LogDir: opts.LogDir,
			SessionID: opts.SessionID, RunID: opts.RunID, startLease: opts.startLease}), engagement, effectiveBrief)
	})
	if invokeErr != nil {
		msg := string(driver.RedactVendorLog([]byte(invokeErr.Error())))
		var vendorLog *envelope.VendorLog
		if env != nil {
			vendorLog = env.VendorLog
		}
		env = &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			EngagementID:    engagementID,
			Turn:            1,
			Seat:            opts.Seat,
			DriverTier:      string(launcher.Tier()),
			Status:          envelope.StatusError,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel(opts.ModelRequested),
			Usage:           envelope.CaptureFailedUsage(),
			Fence:           granted,
			FenceBasis:      fence.BasisApplied,
			Error:           &envelope.Error{Code: "driver_contract_violation", Message: msg},
			VendorLog:       vendorLog,
			StartedAt:       time.Now().UTC().Format(time.RFC3339),
			EndedAt:         time.Now().UTC().Format(time.RFC3339),
		}
	}
	recordSeatIdentity(env, launcher)
	if env.Fence == nil {
		env.Fence = granted
	}
	if env.FenceBasis == "" {
		env.FenceBasis = fence.BasisApplied
	}
	announceFenceDowngrade(opts.Stderr, opts.Seat, env, granted, true)

	var parseCoverage map[string]interface{}
	if tc, ok := launcher.(interface{ TelemetryCoverage() provstream.Coverage }); ok {
		parseCoverage = tc.TelemetryCoverage().ToMap()
	}

	var messageBlobSHA256 string
	hireArtifactState := ArtifactContractNotApplied
	writeCapable := seatWriteCapable(launcher)
	artifactFence := artifactFence(row.Fence, env)
	if artifactContractApplies(artifactFence, writeCapable) {
		hireArtifactState = ArtifactContractApplied
		messageBlobSHA256 = enforceAssignedArtifact(opts.BlobRoot, artifactPath(workdir, engagementID), env)
	}

	if e := checkStoredHireAuthority(ctx, opts, row.EngagementID); e != nil {
		return nil, e
	}
	capture, recoveredIndexLock, capErr := captureHireWorktree(ctx, row, env, hireCaptureOptions{
		RepoRoot:          opts.RepoRoot,
		BaseRef:           opts.BaseRef,
		StartedAt:         invokingStartedAt,
		Stderr:            opts.Stderr,
		ProcessTreeExited: providerProcessTreeExited(opts.RegistryRoot, row.EngagementID),
	})

	intentPath := bead.IntentPath(workdir)
	if e := checkStoredHireAuthority(ctx, opts, row.EngagementID); e != nil {
		return nil, e
	}
	var intents []bead.Intent
	var intentErr error
	if !row.SkipsSharedLedger() {
		intents, intentErr = bead.ReadIntents(intentPath)
	}
	var applied []bead.AppliedIntent
	if intentErr != nil {
		if errors.Is(intentErr, bead.ErrIncompleteTail) {
			fmt.Fprintf(opts.Stderr, "peer: warning: hire: %s ends mid-line; kept the %d complete bead change(s) before it\n", intentPath, len(intents))
		} else {
			fmt.Fprintf(opts.Stderr, "peer: warning: hire: could not read all bead changes from %s: %v; applying the %d that parsed\n", intentPath, intentErr, len(intents))
		}
	}
	switch {
	case len(intents) > 0:
		ownBeadID := ""
		if row.BeadID != nil {
			ownBeadID = *row.BeadID
		}
		applied = bead.ApplyIntents(ctx, opts.BeadRunner, ownBeadID, intents)
		appliedCount := 0
		heldCount := 0
		failedCount := 0
		for _, a := range applied {
			if a.Applied {
				appliedCount++
			} else if a.Held {
				heldCount++
				fmt.Fprintf(opts.Stderr, "peer: hire: held for review: bd %s %q: %s\n", a.Intent.Op, a.Intent.ID, a.Error)
			} else {
				failedCount++
				fmt.Fprintf(opts.Stderr, "peer: warning: hire: could not apply bd %s %q: %s\n", a.Intent.Op, a.Intent.ID, a.Error)
			}
		}
		fmt.Fprintf(opts.Stderr, "peer: hire: bead changes: %d of %d applied, %d held for review, %d failed (%s)\n", appliedCount, len(applied), heldCount, failedCount, intentPath)
	}

	askOpts := AskOptions{EnvelopeRoot: opts.EnvelopeRoot, RegistryRoot: opts.RegistryRoot}
	hres, herr := harvest(askOpts, row, events, env, parseCoverage, messageBlobSHA256, hireArtifactState, env.FenceDowngrade, recoveredIndexLock)
	if herr != nil {
		return nil, herr
	}
	return &HireVoice{
		EngagementID:      engagementID,
		BranchName:        branchName,
		Workdir:           workdir,
		Row:               row,
		Envelope:          hres.Envelope,
		Refused:           hres.Refused,
		Failed:            hres.Failed,
		Capture:           capture,
		CaptureError:      capErr,
		LedgerApplied:     applied,
		LedgerIntentError: intentErr,
	}, nil
}

func captureFailureMessage(ctx context.Context, repoRoot, workdir string, capErr error, seatStartedAt time.Time) string {
	base := fmt.Sprintf("hire: could not capture lane work in %s: %v", workdir, capErr)
	lockPath, err := worktree.LinkedWorktreeIndexLockPath(ctx, repoRoot, workdir)
	if err != nil {
		return base
	}
	info, err := os.Lstat(lockPath)
	if err != nil || info.IsDir() {
		return base
	}

	mtime := info.ModTime().UTC().Format(time.RFC3339Nano)
	started := seatStartedAt.UTC().Format(time.RFC3339Nano)
	if info.ModTime().Before(seatStartedAt) {
		return fmt.Sprintf("%s: stale index.lock %s (mtime %s, predates seat start %s); not removed", base, lockPath, mtime, started)
	}
	return fmt.Sprintf("%s: index.lock %s exists (mtime %s, does not predate seat start %s); not removed", base, lockPath, mtime, started)
}

func finishSingleVoiceHire(ctx context.Context, opts HireOptions, result *HireResult) (*HireResult, error) {
	v := result.Voices[0]
	if e := checkStoredHireAuthority(ctx, opts, v.EngagementID); e != nil {
		return result, e
	}
	if v.Failed || v.Refused {
		releaseBead(ctx, opts, result.BeadID, opts.BeadActor,
			fmt.Sprintf("hire: single voice %s did not succeed (refused=%v failed=%v); releasing for re-triage", v.EngagementID, v.Refused, v.Failed))
	} else {
		_ = opts.BeadRunner.Comment(ctx, result.BeadID,
			fmt.Sprintf("hire: voice %s captured successfully; bead stays claimed by %s pending review/promote", v.EngagementID, opts.BeadActor))
	}
	return result, nil
}

func finishCompetingHire(ctx context.Context, opts HireOptions, events *pevent.Writer, result *HireResult) (*HireResult, error) {
	for _, v := range result.Voices {
		if _, mcp := registry.MCPAdmissionOf(v.Row); mcp && opts.binding == nil {
			return result, hireauth.Refuse("hire_authority_invalid")
		}
	}
	candidates := make([]gate.Candidate, len(result.Voices))
	for i, v := range result.Voices {
		status := "error"
		text := ""
		if v.Envelope != nil && opts.binding == nil {
			status = string(v.Envelope.Status)
			if v.Envelope.Status == envelope.StatusSuccess && v.Envelope.Response != nil {
				if data, err := blob.ReadResponse(opts.BlobRoot, v.Envelope.Response.SHA256, v.Envelope.Response.BlobPath); err == nil {
					text = string(data)
				}
			}
		}
		candidates[i] = gate.Candidate{EngagementID: v.EngagementID, Seat: opts.Seat, Status: status, Response: text}
	}

	judge := opts.Judge
	for _, v := range result.Voices {
		if _, ok := registry.MCPAdmissionOf(v.Row); ok {
			if opts.binding == nil || opts.election == nil {
				return result, hireauth.Refuse("hire_authority_invalid")
			}
			rows := make([]*registry.Row, len(result.Voices))
			for i, x := range result.Voices {
				rows[i] = x.Row
			}
			var e error
			candidates, _, e = acquireMCPCandidates(ctx, opts, rows)
			if e != nil {
				return result, e
			}
			judge = &reservedJudge{opts: opts, attempt: opts.election, mechanical: gate.MCPClaudeJudge{}}
			break
		}
	}
	decision, err := gate.Pick(ctx, candidates, judge)
	if err != nil {
		if hireauth.IsRefusal(err) {
			return result, err
		}
		releaseBead(ctx, opts, result.BeadID, opts.BeadActor,
			fmt.Sprintf("hire: gate failed to pick a winner among %d voices: %v", len(result.Voices), err))
		if errors.Is(err, gate.ErrNoneFinished) {
			return result, nil
		}
		return result, fmt.Errorf("engage: hire: gate: %w", noWinner(candidates, nil, err))
	}
	result.GateDecision = &decision

	winner := result.Voices[decision.WinnerIndex]
	_ = opts.BeadRunner.Comment(ctx, result.BeadID,
		fmt.Sprintf("hire: gate picked voice %s as winner (%s: %s); bead stays claimed by %s pending review/promote", winner.EngagementID, decision.Source, decision.Reasoning, opts.BeadActor))

	for i, v := range result.Voices {
		if i == decision.WinnerIndex {
			continue
		}
		if e := archiveLoserAndRecord(ctx, opts, events, result, v.Row, v.Row.Turns, retiredUsage(v), winner.EngagementID, decision.Source); e != nil {
			return result, e
		}
	}

	return result, nil
}

func archiveLoserAndRecord(ctx context.Context, opts HireOptions, events *pevent.Writer, result *HireResult, loserRow *registry.Row, turns int, usage envelope.Usage, winnerID, source string) error {
	if e := checkStoredHireAuthority(ctx, opts, loserRow.EngagementID); e != nil {
		return e
	}
	reason := fmt.Sprintf("competing-hire loser: gate picked voice %s (%s)", winnerID, source)
	archived, aerr := reaper.ArchiveLoserIn(ctx, opts.RepoRoot, opts.RegistryRoot, opts.ArchiveRoot, loserRow, reason)
	if aerr != nil {
		fmt.Fprintf(opts.Stderr, "peer: warning: hire: could not archive %s: %v; its worktree and branch are unchanged\n", loserRow.EngagementID, aerr)
		return nil
	}
	result.ArchivedLosers[loserRow.EngagementID] = archived

	if _, eerr := events.Append(loserRow.EngagementID, pevent.EngagementRetired, "peer", loserRow.Seat, map[string]interface{}{
		"reason":           reason,
		"turns":            turns,
		"usage_cumulative": usage,
		"artifacts":        loserArtifacts(archived.Bundle),
	}); eerr != nil {
		fmt.Fprintf(opts.Stderr, "peer: warning: hire: archived %s but could not log it: %v (bundle %s, tar %s)\n",
			loserRow.EngagementID, eerr, archived.Bundle.BundlePath, archived.Bundle.TarPath)
	}
	return nil
}

func retiredUsage(v *HireVoice) envelope.Usage {
	if v.Envelope == nil {
		return envelope.UnreportedUsage()
	}
	return v.Envelope.Usage
}

func truncateForTitle(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func loserArtifacts(archive worktree.Archive) []map[string]interface{} {
	artifacts := []map[string]interface{}{}
	if archive.BundlePath != "" {
		artifacts = append(artifacts, map[string]interface{}{"kind": "bundle", "path": archive.BundlePath, "sha256": archive.BundleSHA256})
	}
	return append(artifacts, map[string]interface{}{"kind": "tar", "path": archive.TarPath, "sha256": archive.TarSHA256})
}

func releaseBead(ctx context.Context, opts HireOptions, beadID, actor, comment string) {
	if err := opts.BeadRunner.Release(ctx, beadID, actor, comment); err != nil && opts.Stderr != nil {
		why := err.Error()
		var failed *bead.CommandError
		if errors.As(err, &failed) {
			why = failed.Public()
		}
		fmt.Fprintf(opts.Stderr, "peer: warning: hire: could not release bead %s: %s\n", beadID, why)
	}
}
