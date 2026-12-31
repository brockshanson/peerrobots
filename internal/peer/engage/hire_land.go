// hire_land.go implements `peer hire land`: a receipted, resumable,
// local-only transaction that fast-forwards a hire's chosen voice onto the
// hire's recorded base branch, closes its bead through the bound runner at
// most once, archives every voice's worktree, and by default removes the
// landed voice's checkout and its merged branch; other voices stay for reap. It
// never pushes or fetches; the ref move is a verified git merge --ff-only, and every step
// is journaled under an exclusive lock so a crashed apply resumes instead of
// repeating an effect.
package engage

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/standin"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

// Stable refusal codes for `peer hire land`.
const (
	LandNotTerminal             = "not_terminal"
	LandNotAMember              = "not_a_member"
	LandNoRecordedBase          = "no_recorded_base"
	LandBaseMoved               = "base_moved"
	LandVoiceMoved              = "voice_moved"
	LandNotFastForward          = "not_fast_forward"
	LandTargetDirty             = "target_dirty"
	LandBaseCheckedOutElsewhere = "base_checked_out_elsewhere"
	LandPreviewExpired          = "preview_expired"
	LandPreviewUnknown          = "preview_unknown"
	LandApplyInProgress         = "apply_in_progress"
	LandFamilyClaimed           = "family_claimed"
	LandBaseNotCheckedOut       = "base_not_checked_out"
	LandWrongBranchMoved        = "wrong_branch_moved"
	LandPostRunFenceDowngraded  = "post_run_fence_downgraded"
	LandEnvelopeUnreadable      = "envelope_unreadable"
)

// HireLandPreviewTTL is how long a preview may be applied after it is written.
const HireLandPreviewTTL = 10 * time.Minute

// HireLandActor is the actor recorded on destructive loser removal.
const HireLandActor = "peer-hire-land"

// HireLandRefusal is a refusal with a stable code; every code but
// wrong_branch_moved (a detected sibling fast-forward) means nothing changed.
type HireLandRefusal struct {
	Code        string
	Message     string
	MergeBranch string
}

func (r *HireLandRefusal) Error() string { return r.Code + ": " + r.Message }

func landRefuse(code, format string, args ...interface{}) error {
	return &HireLandRefusal{Code: code, Message: fmt.Sprintf(format, args...)}
}

// AsHireLandRefusal reports whether err carries a land refusal.
func AsHireLandRefusal(err error) (*HireLandRefusal, bool) {
	var r *HireLandRefusal
	if errors.As(err, &r) {
		return r, true
	}
	return nil, false
}

// HireLandRefusalCode returns the stable refusal code err carries, from a land
// precondition or a hire authority check, and false for any other failure.
func HireLandRefusalCode(err error) (string, bool) {
	if r, ok := AsHireLandRefusal(err); ok {
		return r.Code, true
	}
	var authority *hireauth.Refusal
	if errors.As(err, &authority) {
		return authority.Code, true
	}
	return "", false
}

// HireLandOptions are the caller's choices for one preview or apply.
type HireLandOptions struct {
	Voice        string
	KeepWorktree bool
	Now          func() time.Time
	crashAfter   func(step string) error
}

func (o HireLandOptions) now() time.Time {
	if o.Now != nil {
		return o.Now().UTC()
	}
	return time.Now().UTC()
}

func (o HireLandOptions) crash(step string) error {
	if o.crashAfter == nil {
		return nil
	}
	return o.crashAfter(step)
}

// HireLandEffect is one planned effect of an apply.
type HireLandEffect struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Detail string `json:"detail"`
}

// HireLandWorktree is one voice's planned worktree disposition.
type HireLandWorktree struct {
	EngagementID string `json:"engagement_id"`
	Branch       string `json:"branch"`
	Path         string `json:"path"`
	Disposition  string `json:"disposition"`
}

// HireLandPreview is the read-only plan an apply executes.
type HireLandPreview struct {
	Kind               string             `json:"kind"`
	PreviewID          string             `json:"preview_id"`
	FamilyEngagementID string             `json:"family_engagement_id"`
	VoiceEngagementID  string             `json:"voice_engagement_id"`
	VoiceSource        string             `json:"voice_source"`
	RecordedWinner     *string            `json:"recorded_winner_engagement_id"`
	RepositoryRoot     string             `json:"repository_root"`
	BaseRef            string             `json:"base_ref"`
	RecordedBaseOID    string             `json:"recorded_base_oid"`
	BaseOID            string             `json:"base_oid"`
	VoiceOID           string             `json:"voice_oid"`
	Diffstat           HarvestDiffstat    `json:"diffstat"`
	RefMove            string             `json:"ref_move"`
	BeadID             *string            `json:"bead_id"`
	BeadAction         string             `json:"bead_action"`
	Worktrees          []HireLandWorktree `json:"worktrees"`
	Effects            []HireLandEffect   `json:"effects"`
	EffectsDigest      string             `json:"effects_digest"`
	CreatedAt          string             `json:"created_at"`
	ExpiresAt          string             `json:"expires_at"`
}

// HireLandArchive is the custody record of one archived worktree.
type HireLandArchive struct {
	BundlePath     string `json:"bundle_path,omitempty"`
	BundleSHA256   string `json:"bundle_sha256,omitempty"`
	ContainedIn    string `json:"contained_in,omitempty"`
	ContainedInOID string `json:"contained_in_oid,omitempty"`
	TarPath        string `json:"tar_path"`
	TarSHA256      string `json:"tar_sha256"`
}

// HireLandWorktreeResult is one voice's worktree outcome.
type HireLandWorktreeResult struct {
	EngagementID string           `json:"engagement_id"`
	Status       string           `json:"status"`
	Proof        string           `json:"proof"`
	Branch       string           `json:"branch"`
	Reason       *string          `json:"reason"`
	Archive      *HireLandArchive `json:"archive"`
}

// HireLandBead is the bead outcome of an apply.
type HireLandBead struct {
	ID     *string `json:"id"`
	Status string  `json:"status"`
	Error  *string `json:"error"`
}

// HireLandReceipt is the completed apply's record; a replay returns it unchanged.
type HireLandReceipt struct {
	Kind               string                   `json:"kind"`
	Outcome            string                   `json:"outcome"`
	PreviewID          string                   `json:"preview_id"`
	FamilyEngagementID string                   `json:"family_engagement_id"`
	VoiceEngagementID  string                   `json:"voice_engagement_id"`
	VoiceSource        string                   `json:"voice_source"`
	BaseRef            string                   `json:"base_ref"`
	BaseOIDBefore      string                   `json:"base_oid_before"`
	BaseOIDAfter       string                   `json:"base_oid_after"`
	RefMove            string                   `json:"ref_move"`
	Bead               HireLandBead             `json:"bead"`
	Worktrees          []HireLandWorktreeResult `json:"worktrees"`
	EffectsDigest      string                   `json:"effects_digest"`
	LandedAt           string                   `json:"landed_at"`
}

// HireLandBinding is the value a confirmation seam binds: the preview id
// plus the digest of exactly the effects that preview promised.
func HireLandBinding(p *HireLandPreview) string {
	if p == nil {
		return ""
	}
	return p.PreviewID + ":" + p.EffectsDigest
}

var landGitCommand = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := standin.Git(ctx, append([]string{"--no-optional-locks", "--no-replace-objects", "-c", seatfile.NoHooks, "-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE="+os.DevNull)
	return cmd
}

var landGit = func(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := landGitCommand(ctx, dir, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

func landIsAncestor(ctx context.Context, dir, ancestor, descendant string) (bool, error) {
	_, err := landGit(ctx, dir, "merge-base", "--is-ancestor", ancestor, descendant)
	if err == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

type landPlan struct {
	family, parent *registry.Row
	voices         []*registry.Row
	voice          *registry.Row
	voiceSource    string
	repoRoot       string
	baseRef        string
	recordedBase   string
	baseTip        string
	voiceOID       string
	refMove        string
	landed         bool
}

func landStateDir(opts HireOptions) string {
	return filepath.Join(filepath.Dir(filepath.Clean(opts.RegistryRoot)), "hire-land")
}

func resolveLandFamily(ctx context.Context, opts HireOptions, id string) (*registry.Row, *registry.Row, []*registry.Row, HireOptions, error) {
	parent, voices, err := ResolveHireFamily(opts.RegistryRoot, id)
	if err != nil {
		return nil, nil, nil, opts, err
	}
	if len(voices) == 0 {
		return nil, nil, nil, opts, fmt.Errorf("engage: hire land: family %s has no voice rows", id)
	}
	family := parent
	if family == nil {
		family = voices[0]
	}
	for _, row := range append([]*registry.Row{family}, voices...) {
		if err := row.RefuseChange(); err != nil {
			return nil, nil, nil, opts, fmt.Errorf("engage: hire land: %w", err)
		}
	}
	opts, err = PrepareRecoveredHireOptions(ctx, family, opts)
	if err != nil {
		return nil, nil, nil, opts, err
	}
	for _, row := range append([]*registry.Row{family}, voices...) {
		if err := checkHireAuthority(ctx, opts, row); err != nil {
			return nil, nil, nil, opts, err
		}
	}
	return family, parent, voices, opts, nil
}

// A plain row names no repository; the preflight refuses a caller's repo that lacks the voice branch.
func landRecordedBase(opts HireOptions, family *registry.Row) (registry.MCPExecution, error) {
	if admission, ok := registry.MCPAdmissionOf(family); ok {
		if admission.Execution.BaseCommit == "" || admission.Execution.RepositoryRoot == "" {
			return registry.MCPExecution{}, landRefuse(LandNoRecordedBase, "hire %s recorded no base commit; land only fast-forwards onto a recorded base", family.EngagementID)
		}
		return admission.Execution, nil
	}
	if !fullCommitOID.MatchString(family.BaseCommit) {
		return registry.MCPExecution{}, landRefuse(LandNoRecordedBase, "hire %s recorded no base commit; land only fast-forwards onto a recorded base", family.EngagementID)
	}
	if !strings.HasPrefix(family.BaseBranch, "refs/heads/") {
		return registry.MCPExecution{}, landRefuse(LandNoRecordedBase, "hire %s recorded no base branch, so land has none to move; merge the hire branch yourself, or hire from a branch next time", family.EngagementID)
	}
	return registry.MCPExecution{RepositoryRoot: opts.RepoRoot, BaseRef: family.BaseBranch, BaseCommit: family.BaseCommit}, nil
}

func landPreflight(ctx context.Context, opts HireOptions, family, parent *registry.Row, voices []*registry.Row, voiceOverride string, prior *HireLandPreview) (*landPlan, error) {
	if !family.State.Terminal() {
		return nil, landRefuse(LandNotTerminal, "hire %s is %s", family.EngagementID, family.State)
	}
	for _, v := range voices {
		if !v.State.Terminal() {
			return nil, landRefuse(LandNotTerminal, "voice %s is %s", v.EngagementID, v.State)
		}
	}
	base, err := landRecordedBase(opts, family)
	if err != nil {
		return nil, err
	}
	plan := &landPlan{family: family, parent: parent, voices: voices, repoRoot: base.RepositoryRoot, recordedBase: base.BaseCommit}

	var winner *string
	if parent != nil {
		winner = parent.WinnerEngagementID
	}
	chosen := ""
	switch {
	case voiceOverride != "":
		chosen = voiceOverride
		plan.voiceSource = "override"
		if winner != nil && *winner == chosen {
			plan.voiceSource = "winner"
		}
	case winner != nil:
		chosen, plan.voiceSource = *winner, "winner"
	case len(voices) == 1:
		chosen, plan.voiceSource = voices[0].EngagementID, "sole_voice"
	default:
		return nil, landRefuse(LandNotAMember, "hire %s has no recorded winner; name a voice with --voice", family.EngagementID)
	}
	for _, v := range voices {
		if v.EngagementID == chosen {
			plan.voice = v
		}
	}
	if plan.voice == nil {
		return nil, landRefuse(LandNotAMember, "%s is not a voice of hire %s", chosen, family.EngagementID)
	}
	if postRunHashMismatchRow(plan.voice) {
		return nil, landRefuse(LandPostRunFenceDowngraded, "voice %s is tainted by a prior provider binary identity change", plan.voice.EngagementID)
	}
	env, err := loadLatestEnvelope(opts.EnvelopeRoot, plan.voice.EngagementID)
	if err != nil {
		return nil, landRefuse(LandEnvelopeUnreadable, "cannot verify voice %s receipt before land: %v", plan.voice.EngagementID, err)
	}
	if postRunHashMismatch(env) {
		return nil, landRefuse(LandPostRunFenceDowngraded, "voice %s ended after its provider binary identity changed", plan.voice.EngagementID)
	}
	if prior != nil && prior.VoiceEngagementID != chosen {
		return nil, landRefuse(LandPreviewUnknown, "preview %s is for voice %s", prior.PreviewID, prior.VoiceEngagementID)
	}

	if prior != nil {
		plan.baseRef = prior.BaseRef
	} else {
		name, err := landGit(ctx, plan.repoRoot, "rev-parse", "--symbolic-full-name", "--verify", "--end-of-options", base.BaseRef)
		if err != nil || !strings.HasPrefix(name, "refs/heads/") {
			return nil, landRefuse(LandNoRecordedBase, "recorded base ref %q does not name a local branch", base.BaseRef)
		}
		plan.baseRef = name
	}

	branchRef := "refs/heads/" + worktree.BranchName(plan.voice.Seat, plan.voice.EngagementID)
	voiceOID, err := landGit(ctx, plan.repoRoot, "rev-parse", "--verify", branchRef+"^{commit}")
	if err != nil {
		return nil, landRefuse(LandVoiceMoved, "voice branch %s is unreadable: %v", branchRef, err)
	}
	plan.voiceOID = voiceOID
	if prior != nil && prior.VoiceOID != voiceOID {
		return nil, landRefuse(LandVoiceMoved, "voice %s moved from %s to %s since the preview", chosen, prior.VoiceOID, voiceOID)
	}
	if path := landWorkdir(plan.voice); path != "" {
		lane, err := worktree.OpenLane(ctx, path, plan.repoRoot)
		if err != nil {
			return nil, landRefuse(LandVoiceMoved, "%v", err)
		}
		head, herr := lane.Output(ctx, "rev-parse", "--verify", "HEAD")
		sym, serr := lane.Output(ctx, "symbolic-ref", "-q", "HEAD")
		status, sterr := lane.Status(ctx)
		status = strings.TrimSpace(status)
		if herr != nil || serr != nil || sterr != nil || head != voiceOID || sym != branchRef {
			return nil, landRefuse(LandVoiceMoved, "voice worktree %s no longer matches its captured tip %s", path, voiceOID)
		}
		if status != "" {
			marker := filepath.Base(artifactPath(path, plan.voice.EngagementID))
			if status != "?? "+marker {
				return nil, landRefuse(LandVoiceMoved, "voice worktree %s has changes beyond its captured tip %s and its response marker: %s", path, voiceOID, status)
			}
			if err := landMarkerStored(opts, plan.voice.EngagementID, artifactPath(path, plan.voice.EngagementID)); err != nil {
				return nil, landRefuse(LandVoiceMoved, "%v", err)
			}
		}
	}

	ff, err := landIsAncestor(ctx, plan.repoRoot, plan.recordedBase, voiceOID)
	if err != nil {
		return nil, err
	}
	if !ff {
		return nil, landRefuse(LandNotFastForward, "voice tip %s does not descend from recorded base %s", voiceOID, plan.recordedBase)
	}

	tip, err := landGit(ctx, plan.repoRoot, "rev-parse", "--verify", plan.baseRef+"^{commit}")
	if err != nil {
		return nil, landRefuse(LandBaseMoved, "base branch %s is unreadable: %v", plan.baseRef, err)
	}
	plan.baseTip = tip
	if tip == voiceOID && landProved(ctx, plan) {
		plan.landed = true
	} else if prior != nil {
		if tip != prior.BaseOID {
			return nil, landRefuse(LandBaseMoved, "%s moved from %s to %s since the preview", plan.baseRef, prior.BaseOID, tip)
		}
	} else if tip != plan.recordedBase {
		fromBase, err := landIsAncestor(ctx, plan.repoRoot, plan.recordedBase, tip)
		if err != nil {
			return nil, err
		}
		toVoice, err := landIsAncestor(ctx, plan.repoRoot, tip, voiceOID)
		if err != nil {
			return nil, err
		}
		if !fromBase || !toVoice {
			return nil, &HireLandRefusal{Code: LandBaseMoved, MergeBranch: worktree.BranchName(plan.voice.Seat, plan.voice.EngagementID),
				Message: fmt.Sprintf("%s is at %s, not the recorded base %s or an ancestor of the voice", plan.baseRef, tip, plan.recordedBase)}
		}
	}

	plan.refMove = "merge_ff_only"
	if plan.landed {
		return plan, nil
	}
	if _, err := landCheckoutMode(ctx, plan.repoRoot, plan.baseRef, plan.baseTip, plan.voiceOID); err != nil {
		return nil, err
	}
	return plan, nil
}

func landProved(ctx context.Context, plan *landPlan) bool {
	path := landWorkdir(plan.voice)
	if path == "" {
		return true
	}
	_, err := worktree.ProveLanded(ctx, plan.repoRoot, path, worktree.BranchName(plan.voice.Seat, plan.voice.EngagementID), plan.baseRef)
	return err == nil
}

func landWorkdir(row *registry.Row) string {
	if row.Workdir == nil || *row.Workdir == "" {
		return ""
	}
	if _, err := os.Stat(*row.Workdir); err != nil {
		return ""
	}
	return *row.Workdir
}

func landCheckoutMode(ctx context.Context, repoRoot, baseRef, baseOID, voiceOID string) (string, error) {
	out, err := landGit(ctx, repoRoot, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return "", err
	}
	mode := ""
	path := ""
	for _, line := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			path = p
			if resolved, rerr := filepath.EvalSymlinks(p); rerr == nil {
				path = resolved
			}
			continue
		}
		if line != "branch "+baseRef {
			continue
		}
		if path != root {
			return "", landRefuse(LandBaseCheckedOutElsewhere, "%s is checked out in %s", baseRef, path)
		}
		if err := landTargetClean(ctx, repoRoot, baseOID, voiceOID); err != nil {
			return "", err
		}
		mode = "merge_ff_only"
	}
	if mode == "" {
		return "", landRefuse(LandBaseNotCheckedOut, "%s is not checked out in %s; land only fast-forwards a clean checkout of the base there", baseRef, root)
	}
	return mode, nil
}

func landTargetClean(ctx context.Context, repoRoot, baseOID, voiceOID string) error {
	status, err := landGit(ctx, repoRoot, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return err
	}
	if status != "" {
		return landRefuse(LandTargetDirty, "%s has uncommitted tracked changes", repoRoot)
	}
	added, err := landGit(ctx, repoRoot, "diff", "--name-only", "--no-renames", "--diff-filter=A", "-z", baseOID, voiceOID)
	if err != nil {
		return err
	}
	for _, path := range strings.Split(added, "\x00") {
		if path == "" {
			continue
		}
		if _, err := os.Lstat(filepath.Join(repoRoot, filepath.FromSlash(path))); !os.IsNotExist(err) {
			return landRefuse(LandTargetDirty, "%s already has an untracked or ignored %q that the fast-forward would add", repoRoot, path)
		}
	}
	return nil
}

func landEffects(plan *landPlan, keep bool) ([]HireLandWorktree, []HireLandEffect, *string, string) {
	effects := []HireLandEffect{{Kind: "move_ref", Target: plan.baseRef, Detail: plan.baseTip + ".." + plan.voiceOID + " via " + plan.refMove}}
	beadID, beadAction := plan.family.BeadID, "close"
	if beadID == nil || plan.family.SkipsSharedLedger() {
		beadID, beadAction = nil, "none"
	} else {
		effects = append(effects, HireLandEffect{Kind: "close_bead", Target: *beadID, Detail: "through the bound bead runner"})
	}
	trees := make([]HireLandWorktree, 0, len(plan.voices))
	for _, v := range plan.voices {
		tree := HireLandWorktree{EngagementID: v.EngagementID, Branch: worktree.BranchName(v.Seat, v.EngagementID), Path: landWorkdir(v)}
		kind := "archive_worktree"
		switch {
		case tree.Path == "":
			tree.Disposition = "absent"
		case v.EngagementID == plan.voice.EngagementID && !keep:
			tree.Disposition = "archive_and_remove"
			kind = "remove_worktree"
		default:
			tree.Disposition = "archive_and_keep"
		}
		trees = append(trees, tree)
		effects = append(effects, HireLandEffect{Kind: kind, Target: v.EngagementID, Detail: tree.Disposition})
	}
	return trees, effects, beadID, beadAction
}

func landDigest(p *HireLandPreview) string {
	data, _ := json.Marshal(struct {
		Family, Voice, BaseRef, BaseOID, VoiceOID, RefMove, BeadAction string
		BeadID                                                         *string
		Diffstat                                                       HarvestDiffstat
		Worktrees                                                      []HireLandWorktree
		Effects                                                        []HireLandEffect
	}{p.FamilyEngagementID, p.VoiceEngagementID, p.BaseRef, p.BaseOID, p.VoiceOID, p.RefMove, p.BeadAction, p.BeadID, p.Diffstat, p.Worktrees, p.Effects})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

var landPreviewIDPattern = regexp.MustCompile(`^lnd_[0-9a-f]{32}$`)

// PreviewHireLand checks every land precondition without changing anything
// but its own preview record, and returns the plan an apply would execute.
func PreviewHireLand(ctx context.Context, opts HireOptions, id string, lo HireLandOptions) (*HireLandPreview, error) {
	family, parent, voices, opts, err := resolveLandFamily(ctx, opts, id)
	if err != nil {
		return nil, err
	}
	if owner, err := landReadClaim(landStateDir(opts), family.EngagementID); err != nil {
		return nil, err
	} else if owner != "" {
		return nil, landRefuse(LandFamilyClaimed, "hire %s is already claimed by land preview %s", family.EngagementID, owner)
	}
	plan, err := landPreflight(ctx, opts, family, parent, voices, lo.Voice, nil)
	if err != nil {
		return nil, err
	}
	baseOID, voiceOID := plan.baseTip, plan.voiceOID
	diffstat, err := diffstatAgainstPinnedBase(ctx, plan.repoRoot, &baseOID, nil, &voiceOID, nil)
	if err != nil {
		return nil, fmt.Errorf("engage: hire land: diffstat for %s..%s: %w", baseOID, voiceOID, err)
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	now := lo.now()
	trees, effects, beadID, beadAction := landEffects(plan, lo.KeepWorktree)
	p := &HireLandPreview{
		Kind:               "hire_land_preview",
		PreviewID:          "lnd_" + hex.EncodeToString(raw[:]),
		FamilyEngagementID: family.EngagementID,
		VoiceEngagementID:  plan.voice.EngagementID,
		VoiceSource:        plan.voiceSource,
		RepositoryRoot:     plan.repoRoot,
		BaseRef:            plan.baseRef,
		RecordedBaseOID:    plan.recordedBase,
		BaseOID:            plan.baseTip,
		VoiceOID:           plan.voiceOID,
		Diffstat:           *diffstat,
		RefMove:            plan.refMove,
		BeadID:             beadID,
		BeadAction:         beadAction,
		Worktrees:          trees,
		Effects:            effects,
		CreatedAt:          now.Format(time.RFC3339),
		ExpiresAt:          now.Add(HireLandPreviewTTL).Format(time.RFC3339),
	}
	if parent != nil {
		p.RecordedWinner = parent.WinnerEngagementID
	}
	p.EffectsDigest = landDigest(p)
	data, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	dir := landStateDir(opts)
	if err := stateroot.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if err := landWriteFile(filepath.Join(dir, p.PreviewID+".preview.json"), data); err != nil {
		return nil, err
	}
	return p, nil
}

const HireLandDiffMaxBytes = 1 << 20

func HireLandDiff(ctx context.Context, p *HireLandPreview) (diff []byte, truncated bool, err error) {
	return readDiff(ctx, p.RepositoryRoot, p.BaseOID, p.VoiceOID, HireLandDiffMaxBytes)
}

func readDiff(ctx context.Context, repoRoot, from, to string, limit int) (diff []byte, truncated bool, err error) {
	cmd := landGitCommand(ctx, repoRoot, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--ignore-submodules=none", "--unified=3", from, to, "--")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	diff, readErr := io.ReadAll(io.LimitReader(out, int64(limit)+1))
	if readErr == nil && len(diff) > limit {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return diff[:limit], true, nil
	}
	if err := errors.Join(readErr, cmd.Wait()); err != nil {
		return nil, false, gitCommandError(err, stderr.String())
	}
	return diff, false, nil
}

func ClaimedHireLand(opts HireOptions, id string) (previewID string, finished bool, err error) {
	parent, voices, err := ResolveHireFamily(opts.RegistryRoot, id)
	if err != nil {
		return "", false, err
	}
	family := parent
	if family == nil {
		family = voices[0]
	}
	if err := family.RefuseChange(); err != nil {
		return "", false, fmt.Errorf("engage: hire land: %w", err)
	}
	dir := landStateDir(opts)
	previewID, err = landReadClaim(dir, family.EngagementID)
	if err != nil || previewID == "" {
		return "", false, err
	}
	_, statErr := os.Stat(filepath.Join(dir, previewID+".receipt.json"))
	if statErr != nil && !os.IsNotExist(statErr) {
		return "", false, statErr
	}
	return previewID, statErr == nil, nil
}

func LoadHireLandPreview(opts HireOptions, previewID string) (*HireLandPreview, error) {
	data, err := fsutil.ReadFile(filepath.Join(landStateDir(opts), previewID+".preview.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, landRefuse(LandPreviewUnknown, "no preview %s", previewID)
	}
	if err != nil {
		return nil, err
	}
	var preview HireLandPreview
	if err := json.Unmarshal(data, &preview); err != nil || preview.PreviewID != previewID || preview.EffectsDigest != landDigest(&preview) {
		return nil, landRefuse(LandPreviewUnknown, "preview %s is unreadable or altered", previewID)
	}
	return &preview, nil
}

func landWriteFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := stateroot.RefuseLinks(tmp); err != nil {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := fsutil.RenameReplace(tmp, path); err != nil {
		return err
	}
	return landSyncDir(filepath.Dir(path))
}

var landSyncDir = landSyncDirOS

func landFamilyKey(familyID string) string { return "family-" + familyID }

func landClaimPath(dir, familyID string) string {
	return filepath.Join(dir, landFamilyKey(familyID)+".claim")
}

func landReadClaim(dir, familyID string) (string, error) {
	data, err := fsutil.ReadFile(landClaimPath(dir, familyID))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func landDropClaim(dir, familyID string) error {
	if err := os.Remove(landClaimPath(dir, familyID)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return landSyncDir(dir)
}

func landAcquire(dir, key string) (func(), error) {
	path := filepath.Join(dir, key+".lock")
	if err := stateroot.RefuseLinks(path); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	ok, err := landTryLock(f)
	if err != nil || !ok {
		f.Close()
		if err != nil {
			return nil, err
		}
		return nil, landRefuse(LandApplyInProgress, "another apply holds %s", key)
	}
	return func() {
		landUnlock(f)
		f.Close()
	}, nil
}

type landJournalEntry struct {
	Step         string           `json:"step"`
	At           string           `json:"at"`
	Detail       string           `json:"detail,omitempty"`
	Message      string           `json:"message,omitempty"`
	HeadOID      string           `json:"head_oid,omitempty"`
	Branch       string           `json:"branch,omitempty"`
	EngagementID string           `json:"engagement_id,omitempty"`
	Archive      *HireLandArchive `json:"archive,omitempty"`
}

type landJournal struct {
	path    string
	entries []landJournalEntry
	now     func() time.Time
}

func readLandJournal(path string, now func() time.Time) (*landJournal, error) {
	j := &landJournal{path: path, now: now}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return j, nil
	}
	if err != nil {
		return nil, err
	}
	if end := bytes.LastIndexByte(data, '\n') + 1; end != len(data) {
		if err := os.Truncate(path, int64(end)); err != nil {
			return nil, err
		}
		data = data[:end]
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e landJournalEntry
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("engage: hire land: journal %s is unreadable: %w", path, err)
		}
		j.entries = append(j.entries, e)
	}
	return j, nil
}

func (j *landJournal) has(step string) bool {
	return j.find(step) != nil
}

func (j *landJournal) find(step string) *landJournalEntry {
	for i := range j.entries {
		if j.entries[i].Step == step {
			return &j.entries[i]
		}
	}
	return nil
}

func (j *landJournal) count(step string) int {
	n := 0
	for _, e := range j.entries {
		if e.Step == step {
			n++
		}
	}
	return n
}

func (j *landJournal) append(e landJournalEntry) error {
	e.At = j.now().UTC().Format(time.RFC3339)
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, statErr := os.Stat(j.path)
	created := os.IsNotExist(statErr)
	if err := stateroot.RefuseLinks(j.path); err != nil {
		return err
	}
	f, err := os.OpenFile(j.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if created {
		if err := landSyncDir(filepath.Dir(j.path)); err != nil {
			return err
		}
	}
	j.entries = append(j.entries, e)
	return nil
}

// ApplyHireLand executes a preview under an exclusive per-preview lock: it
// re-runs every preflight, moves the base ref by compare-and-swap, closes the
// bead at most once, archives every voice worktree, then (unless the preview
// kept it) removes the landed voice's checkout with a non-forced git worktree
// remove and deletes its branch with git branch -d once it is contained in the
// base; a git refusal keeps it and the receipt says why. Other voices stay for
// reap. The base must be checked out, clean, in the
// recorded repository root: land only runs git merge --ff-only there, then
// verifies the base itself moved before it journals the move or touches the
// bead. It detects, and does not prevent, another git process switching that
// root's branch during the apply: wrong_branch_moved, until an operator acts.
// Re-running after a crash resumes from the journal; re-running after
// completion replays the receipt.
func ApplyHireLand(ctx context.Context, opts HireOptions, id, previewID string, lo HireLandOptions) (*HireLandReceipt, error) {
	if !landPreviewIDPattern.MatchString(previewID) {
		return nil, landRefuse(LandPreviewUnknown, "%q is not a land preview id", previewID)
	}
	family, parent, voices, opts, err := resolveLandFamily(ctx, opts, id)
	if err != nil {
		return nil, err
	}
	dir := landStateDir(opts)
	base := filepath.Join(dir, previewID)
	saved, err := LoadHireLandPreview(opts, previewID)
	if err != nil {
		return nil, err
	}
	preview := *saved
	if preview.FamilyEngagementID != family.EngagementID {
		return nil, landRefuse(LandPreviewUnknown, "preview %s belongs to hire %s", previewID, preview.FamilyEngagementID)
	}
	release, err := landAcquire(dir, landFamilyKey(family.EngagementID))
	if err != nil {
		return nil, err
	}
	defer release()
	if receipt, err := os.ReadFile(base + ".receipt.json"); err == nil {
		var r HireLandReceipt
		if err := json.Unmarshal(receipt, &r); err != nil {
			return nil, err
		}
		return &r, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	owner, err := landReadClaim(dir, family.EngagementID)
	if err != nil {
		return nil, err
	}
	if owner != "" && owner != previewID {
		return nil, landRefuse(LandFamilyClaimed, "hire %s is already claimed by land preview %s", family.EngagementID, owner)
	}
	journal, err := readLandJournal(base+".journal.jsonl", lo.now)
	if err != nil {
		return nil, err
	}

	if e := journal.find("move_unverified"); e != nil {
		return nil, landRefuse(LandWrongBranchMoved, "an earlier apply's fast-forward moved %s, not %s; an operator must decide (%s)", e.Detail, preview.BaseRef, e.Message)
	}
	if !journal.has("started") {
		expires, err := time.Parse(time.RFC3339, preview.ExpiresAt)
		if err != nil || !lo.now().Before(expires) {
			if owner == previewID {
				if err := landDropClaim(dir, family.EngagementID); err != nil {
					return nil, err
				}
			}
			return nil, landRefuse(LandPreviewExpired, "preview %s expired at %s", previewID, preview.ExpiresAt)
		}
	}
	if !journal.has("ref_moved") {
		plan, err := landPreflight(ctx, opts, family, parent, voices, preview.VoiceEngagementID, &preview)
		if err != nil {
			return nil, err
		}
		if !plan.landed && plan.refMove != preview.RefMove {
			return nil, landRefuse(LandBaseCheckedOutElsewhere, "%s checkout changed since the preview (%s, now %s)", preview.BaseRef, preview.RefMove, plan.refMove)
		}
		if !journal.has("started") {
			if err := landWriteFile(landClaimPath(dir, family.EngagementID), []byte(previewID)); err != nil {
				return nil, err
			}
			if err := journal.append(landJournalEntry{Step: "started"}); err != nil {
				return nil, err
			}
			if err := lo.crash("started"); err != nil {
				return nil, err
			}
		}
		if !plan.landed {
			if err := lo.crash("pre_move"); err != nil {
				return nil, err
			}
			if err := landMoveRef(ctx, plan, preview); err != nil {
				return nil, err
			}
			if err := landVerifyMoved(ctx, plan, preview, journal); err != nil {
				return nil, err
			}
			if err := lo.crash("ref_move"); err != nil {
				return nil, err
			}
		}
		if err := journal.append(landJournalEntry{Step: "ref_moved", Detail: preview.VoiceOID}); err != nil {
			return nil, err
		}
		if err := lo.crash("ref_moved"); err != nil {
			return nil, err
		}
	}

	if !journal.has("bead_closed") {
		closed := landJournalEntry{Step: "bead_closed", Detail: "none"}
		if preview.BeadID != nil {
			closed.Detail = "close_unconfirmed"
			closed.Message = "an earlier apply attempted the close and recorded no outcome; it is not retried"
			if !journal.has("bead_close_attempted") {
				if err := journal.append(landJournalEntry{Step: "bead_close_attempted"}); err != nil {
					return nil, err
				}
				reason := fmt.Sprintf("hire %s landed: voice %s fast-forwarded %s to %s (peer hire land %s)", family.EngagementID, preview.VoiceEngagementID, preview.BaseRef, preview.VoiceOID, previewID)
				if err := opts.BeadRunner.Close(ctx, *preview.BeadID, reason); err != nil {
					closed.Message = "the bead runner reported an error, so the close may or may not have committed; it is not retried: " + err.Error()
				} else {
					closed.Detail, closed.Message = "closed", ""
					if err := lo.crash("bead_close"); err != nil {
						return nil, err
					}
				}
			}
		}
		if err := journal.append(closed); err != nil {
			return nil, err
		}
		if err := lo.crash("bead_closed"); err != nil {
			return nil, err
		}
	}

	if !journal.has("worktrees_archived") {
		for _, tree := range preview.Worktrees {
			if journal.findVoice(tree.EngagementID) != nil {
				continue
			}
			entry, err := landDisposeWorktree(ctx, opts, preview, tree, journal, lo)
			if err != nil {
				return nil, err
			}
			if err := journal.append(entry); err != nil {
				return nil, err
			}
		}
		if err := journal.append(landJournalEntry{Step: "worktrees_archived"}); err != nil {
			return nil, err
		}
		if err := lo.crash("worktrees_archived"); err != nil {
			return nil, err
		}
	}

	landMarkSeen(opts.RegistryRoot, family, voices, lo.now())
	receipt := landReceipt(preview, journal)
	out, err := json.Marshal(receipt)
	if err != nil {
		return nil, err
	}
	if err := landWriteFile(base+".receipt.json", out); err != nil {
		return nil, err
	}
	return receipt, nil
}

func landMarkSeen(root string, family *registry.Row, voices []*registry.Row, now time.Time) {
	stamp := now.UTC().Format(time.RFC3339)
	for _, row := range append([]*registry.Row{family}, voices...) {
		_, _ = registry.Update(root, row.EngagementID, func(r *registry.Row) error {
			if !r.State.Terminal() || (r.HarvestedAt != nil && *r.HarvestedAt != "") {
				return errors.New("nothing to mark")
			}
			r.HarvestedAt = &stamp
			return nil
		})
	}
}

func (j *landJournal) findVoice(id string) *landJournalEntry {
	return j.findLast("worktree_archived", id)
}

func (j *landJournal) findLast(step, id string) *landJournalEntry {
	for i := len(j.entries) - 1; i >= 0; i-- {
		if j.entries[i].Step == step && j.entries[i].EngagementID == id {
			return &j.entries[i]
		}
	}
	return nil
}

func landMoveRef(ctx context.Context, plan *landPlan, preview HireLandPreview) error {
	if err := landVerifyCheckedOutBase(ctx, plan, preview); err != nil {
		return err
	}
	if _, err := landGit(ctx, plan.repoRoot, "merge", "--ff-only", "--no-edit", preview.VoiceOID); err != nil {
		if race := landVerifyCheckedOutBase(ctx, plan, preview); race != nil {
			return race
		}
		return fmt.Errorf("engage: hire land: fast-forward %s: %w", plan.baseRef, err)
	}
	return nil
}

func landVerifyMoved(ctx context.Context, plan *landPlan, preview HireLandPreview, journal *landJournal) error {
	sym, symErr := landGit(ctx, plan.repoRoot, "symbolic-ref", "-q", "HEAD")
	tip, tipErr := landGit(ctx, plan.repoRoot, "rev-parse", "--verify", plan.baseRef+"^{commit}")
	if symErr == nil && tipErr == nil && sym == plan.baseRef && tip == preview.VoiceOID {
		return nil
	}
	if sym == "" {
		sym = "(detached or unreadable HEAD)"
	}
	message := fmt.Sprintf("after git merge --ff-only, HEAD of %s names %s and %s is at %s, not %s", plan.repoRoot, sym, plan.baseRef, tip, preview.VoiceOID)
	if err := journal.append(landJournalEntry{Step: "move_unverified", Detail: sym, Message: message}); err != nil {
		return err
	}
	return landRefuse(LandWrongBranchMoved, "%s; the bead was not closed and every later apply of this hire refuses until an operator decides", message)
}

func landVerifyCheckedOutBase(ctx context.Context, plan *landPlan, preview HireLandPreview) error {
	sym, err := landGit(ctx, plan.repoRoot, "symbolic-ref", "-q", "HEAD")
	if err != nil || sym != plan.baseRef {
		return landRefuse(LandBaseCheckedOutElsewhere, "HEAD of %s no longer names %s", plan.repoRoot, plan.baseRef)
	}
	head, err := landGit(ctx, plan.repoRoot, "rev-parse", "--verify", "HEAD")
	if err != nil || head != preview.BaseOID {
		return landRefuse(LandBaseMoved, "HEAD of %s is no longer %s", plan.repoRoot, preview.BaseOID)
	}
	return landTargetClean(ctx, plan.repoRoot, preview.BaseOID, preview.VoiceOID)
}

func landDisposeWorktree(ctx context.Context, opts HireOptions, preview HireLandPreview, tree HireLandWorktree, journal *landJournal, lo HireLandOptions) (landJournalEntry, error) {
	entry := landJournalEntry{Step: "worktree_archived", EngagementID: tree.EngagementID, Detail: "absent"}
	if tree.Path == "" {
		return entry, nil
	}
	if _, err := os.Stat(tree.Path); os.IsNotExist(err) {
		prior := journal.findLast("archive_completed", tree.EngagementID)
		if prior == nil {
			return entry, nil
		}
		if err := landVerifyArchive(ctx, preview.RepositoryRoot, tree.Branch, prior); err != nil {
			return entry, err
		}
		entry.Detail, entry.Archive = "absent_archived", prior.Archive
		if tree.Disposition == "archive_and_remove" {
			return entry, landRemoveLanded(ctx, opts, preview, tree, journal, lo, &entry)
		}
		return entry, nil
	}
	if err := checkStoredHireAuthority(ctx, opts, tree.EngagementID); err != nil {
		return entry, err
	}
	head, err := landGit(ctx, preview.RepositoryRoot, "rev-parse", "--verify", "refs/heads/"+tree.Branch+"^{commit}")
	if err != nil {
		return entry, fmt.Errorf("engage: hire land: read %s before archiving: %w", tree.Branch, err)
	}
	archive, err := worktree.DoIn(ctx, preview.RepositoryRoot, tree.Path, tree.Branch, opts.ArchiveRoot, tree.EngagementID)
	if err != nil {
		return entry, fmt.Errorf("engage: hire land: archive %s: %w", tree.EngagementID, err)
	}
	for _, path := range []string{archive.BundlePath, archive.TarPath, archive.ManifestPath} {
		if path == "" {
			continue
		}
		if err := landSyncFile(path); err != nil {
			return entry, fmt.Errorf("engage: hire land: sync archive %s: %w", path, err)
		}
	}
	if err := landSyncDir(filepath.Dir(archive.TarPath)); err != nil {
		return entry, err
	}
	entry.Archive = &HireLandArchive{BundlePath: archive.BundlePath, BundleSHA256: archive.BundleSHA256, ContainedIn: archive.ContainedIn, ContainedInOID: archive.ContainedInOID, TarPath: archive.TarPath, TarSHA256: archive.TarSHA256}
	entry.Detail = "archived_kept"
	if err := journal.append(landJournalEntry{Step: "archive_completed", EngagementID: tree.EngagementID, Detail: entry.Detail, Archive: entry.Archive, HeadOID: head}); err != nil {
		return entry, err
	}
	if err := lo.crash("archive_completed"); err != nil {
		return entry, err
	}
	if tree.Disposition == "archive_and_remove" {
		return entry, landRemoveLanded(ctx, opts, preview, tree, journal, lo, &entry)
	}
	return entry, nil
}

func landRemoveLanded(ctx context.Context, opts HireOptions, preview HireLandPreview, tree HireLandWorktree, journal *landJournal, lo HireLandOptions, entry *landJournalEntry) error {
	entry.Branch = "branch_kept"
	if err := worktree.UnsafeHistory(ctx, preview.RepositoryRoot); err != nil {
		entry.Message = "kept: " + err.Error()
		return nil
	}
	if _, err := os.Stat(tree.Path); err == nil {
		marker := artifactPath(tree.Path, tree.EngagementID)
		lane, err := worktree.OpenLane(ctx, tree.Path, preview.RepositoryRoot)
		if err != nil {
			entry.Message = "kept: " + err.Error()
			return nil
		}
		tracked, err := lane.Output(ctx, "ls-files", "--", filepath.Base(marker))
		if err != nil {
			return err
		}
		if _, err := os.Lstat(marker); err == nil && tracked == "" {
			if err := landMarkerStored(opts, tree.EngagementID, marker); err != nil {
				entry.Message = "kept: the response marker is not the stored response: " + err.Error()
				return nil
			}
			if err := os.Remove(marker); err != nil {
				return err
			}
			if err := journal.append(landJournalEntry{Step: "marker_removed", EngagementID: tree.EngagementID, Detail: marker}); err != nil {
				return err
			}
			if err := lo.crash("marker_removed"); err != nil {
				return err
			}
		}
		if prior := journal.findLast("archive_completed", tree.EngagementID); prior == nil {
			entry.Message = "kept: no recorded archive for this worktree"
			return nil
		} else if err := landVerifyArchive(ctx, preview.RepositoryRoot, tree.Branch, prior); err != nil {
			entry.Message = "kept: " + err.Error()
			return nil
		}
		if err := worktree.RefuseHiddenOrDirty(ctx, preview.RepositoryRoot, tree.Path); err != nil {
			entry.Message = "kept: changed after archiving: " + err.Error()
			return nil
		}
		if err := worktree.Remove(ctx, preview.RepositoryRoot, tree.Path, worktree.RemoveOptions{}); err != nil {
			entry.Message = "kept: git refused to remove the worktree: " + err.Error()
			return nil
		}
	} else if err := worktree.Remove(ctx, preview.RepositoryRoot, tree.Path, worktree.RemoveOptions{}); err != nil {
		return fmt.Errorf("engage: hire land: reconcile removed checkout %s: %w", tree.Path, err)
	}
	entry.Detail = "removed"
	entry.Message = "removed"
	if prior := journal.findLast("archive_completed", tree.EngagementID); prior != nil && prior.Archive != nil {
		entry.Message = "removed; its files, ignored files included, are in " + prior.Archive.TarPath
	}
	if !journal.hasVoice("landed_worktree_removed", tree.EngagementID) {
		if err := journal.append(landJournalEntry{Step: "landed_worktree_removed", EngagementID: tree.EngagementID}); err != nil {
			return err
		}
		if err := lo.crash("landed_worktree_removed"); err != nil {
			return err
		}
	}
	ref := "refs/heads/" + tree.Branch
	current, err := landGit(ctx, preview.RepositoryRoot, "for-each-ref", "--format=%(objectname)", ref)
	if err != nil {
		return err
	}
	if current == "" {
		entry.Branch = "branch_deleted"
		return nil
	}
	baseOID, err := landGit(ctx, preview.RepositoryRoot, "rev-parse", "--verify", preview.BaseRef+"^{commit}")
	if err != nil {
		return err
	}
	contained, err := landIsAncestor(ctx, preview.RepositoryRoot, current, baseOID)
	if err != nil {
		return err
	}
	if !contained {
		entry.Message += fmt.Sprintf("; branch kept: %s is not contained in %s", current, preview.BaseRef)
		return nil
	}
	if list, err := landGit(ctx, preview.RepositoryRoot, "worktree", "list", "--porcelain"); err != nil || strings.Contains(list+"\n", "branch "+ref+"\n") {
		entry.Message += "; branch kept: it is still checked out"
		return nil
	}
	if err := lo.crash("pre_branch_delete"); err != nil {
		return err
	}
	if err := landDeleteContained(ctx, preview.RepositoryRoot, ref, current, preview.BaseRef, baseOID); err != nil {
		entry.Message += "; branch kept: " + err.Error()
		return nil
	}
	if err := journal.append(landJournalEntry{Step: "branch_deleted", EngagementID: tree.EngagementID}); err != nil {
		return err
	}
	entry.Branch = "branch_deleted"
	return nil
}

func (j *landJournal) hasVoice(step, id string) bool {
	return j.findLast(step, id) != nil
}

var landSyncFile = func(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func landMarkerStored(opts HireOptions, voiceID, marker string) error {
	info, err := os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("response marker %s is not a regular file", marker)
	}
	sum, err := landFileSHA256(marker)
	if err != nil {
		return err
	}
	env, err := envelope.LoadLatest(opts.EnvelopeRoot, voiceID)
	if err != nil || env.Response == nil || env.Response.SHA256 != sum {
		return fmt.Errorf("response marker %s is not the stored response of %s", marker, voiceID)
	}
	if _, err := blob.ReadResponse(opts.BlobRoot, sum, env.Response.BlobPath); err != nil {
		return fmt.Errorf("stored response of %s is unreadable: %v", voiceID, err)
	}
	if err := landSyncFile(filepath.Join(opts.BlobRoot, "sha256", sum+".raw")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func landFileSHA256(path string) (string, error) {
	data, err := seatfile.Read(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func landVerifyArchive(ctx context.Context, repoRoot, branch string, prior *landJournalEntry) error {
	if prior.Archive == nil || prior.HeadOID == "" {
		return fmt.Errorf("engage: hire land: archive record for %s is incomplete; refusing to accept custody", prior.EngagementID)
	}
	files := []struct{ path, sha string }{{prior.Archive.TarPath, prior.Archive.TarSHA256}}
	if prior.Archive.BundlePath != "" {
		files = append(files, struct{ path, sha string }{prior.Archive.BundlePath, prior.Archive.BundleSHA256})
	}
	for _, f := range files {
		got, err := landFileSHA256(f.path)
		if err != nil || got != f.sha {
			return fmt.Errorf("engage: hire land: archive %s no longer matches its recorded sha256; refusing to accept custody of a removed worktree", f.path)
		}
	}
	if prior.Archive.BundlePath == "" {
		if prior.Archive.ContainedIn == "" {
			return fmt.Errorf("engage: hire land: archive for %s has neither a bundle nor a containing branch", prior.EngagementID)
		}
		if contained, err := landIsAncestor(ctx, repoRoot, prior.HeadOID, prior.Archive.ContainedIn); err != nil || !contained {
			return fmt.Errorf("engage: hire land: %s no longer contains %s, which the archive relied on instead of a bundle", prior.Archive.ContainedIn, prior.HeadOID)
		}
		return nil
	}
	heads, err := landGit(ctx, repoRoot, "bundle", "list-heads", prior.Archive.BundlePath, "refs/heads/"+branch)
	if err != nil || heads != prior.HeadOID+" refs/heads/"+branch {
		return fmt.Errorf("engage: hire land: archive bundle %s does not hold %s at %s", prior.Archive.BundlePath, branch, prior.HeadOID)
	}
	return nil
}

func landReceipt(preview HireLandPreview, journal *landJournal) *HireLandReceipt {
	r := &HireLandReceipt{
		Kind:               "hire_land_receipt",
		Outcome:            "landed",
		PreviewID:          preview.PreviewID,
		FamilyEngagementID: preview.FamilyEngagementID,
		VoiceEngagementID:  preview.VoiceEngagementID,
		VoiceSource:        preview.VoiceSource,
		BaseRef:            preview.BaseRef,
		BaseOIDBefore:      preview.BaseOID,
		BaseOIDAfter:       preview.VoiceOID,
		RefMove:            preview.RefMove,
		Bead:               HireLandBead{ID: preview.BeadID, Status: "none"},
		Worktrees:          make([]HireLandWorktreeResult, 0, len(preview.Worktrees)),
		EffectsDigest:      preview.EffectsDigest,
	}
	if e := journal.find("bead_closed"); e != nil {
		r.Bead.Status = e.Detail
		if e.Message != "" {
			message := e.Message
			r.Bead.Error = &message
		}
	}
	for _, tree := range preview.Worktrees {
		result := HireLandWorktreeResult{EngagementID: tree.EngagementID, Status: "absent", Proof: "none", Branch: "branch_kept"}
		if e := journal.findVoice(tree.EngagementID); e != nil {
			result.Archive = e.Archive
			if e.Branch != "" {
				result.Branch = e.Branch
			}
			if e.Message != "" {
				reason := e.Message
				result.Reason = &reason
			}
			switch e.Detail {
			case "removed":
				result.Status, result.Proof = "removed", "archived"
			case "absent_archived":
				result.Status, result.Proof = "absent", "archived"
			case "archived_kept":
				result.Status, result.Proof = "kept", "archived"
			}
		}
		r.Worktrees = append(r.Worktrees, result)
	}
	if e := journal.find("worktrees_archived"); e != nil {
		r.LandedAt = e.At
	}
	return r
}

func landDeleteContained(ctx context.Context, repoRoot, ref, tip, baseRef, baseOID string) error {
	cmd := standin.Git(ctx, "--no-optional-locks", "-c", seatfile.NoHooks, "-C", repoRoot, "update-ref", "--stdin")
	cmd.Stdin = strings.NewReader("option no-deref\n" + fmt.Sprintf("verify %s %s\n", baseRef, baseOID) + fmt.Sprintf("delete %s %s\n", ref, tip))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("the containing branch or the lane moved, so git refused to delete it: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
