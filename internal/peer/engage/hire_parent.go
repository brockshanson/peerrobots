// hire_parent.go implements the N-voice detached hire's cross-process
// rendezvous: N detached voice workers coordinate on ONE parent engagement
// row; the last voice to finish wins a last-finisher election on that row
// and runs the gate, the archive, and the bead finish — exactly once, with
// no lock held while it does.
package engage

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/standin"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

var (
	errNotLastFinisher    = errors.New("engage: not the last voice to finish")
	errGateAlreadyClaimed = errors.New("engage: parent gate already claimed")
)

// ErrGateAlreadyClaimed is the exported form of errGateAlreadyClaimed:
// cmd/peer's `hire kill` CLI needs to distinguish "an election is genuinely
// live" from every other kill failure, and it lives outside this package.
// Same error value, just visible — errors.Is against either name succeeds.
var ErrGateAlreadyClaimed = errGateAlreadyClaimed

var errVoiceAlreadyTerminal = errors.New("engage: voice already terminal")

var errParentNotElectable = errors.New("engage: parent is no longer invoking")

func parentElectable(p *registry.Row) error {
	if p.State != registry.StateInvoking {
		return fmt.Errorf("%w (state=%s)", errParentNotElectable, p.State)
	}
	return nil
}

func parentStillClaimedBy(p *registry.Row, claimant string) error {
	if err := parentElectable(p); err != nil {
		return err
	}
	if p.GateClaimedBy == nil || *p.GateClaimedBy != claimant {
		return fmt.Errorf("%w (gate claim moved from %s)", errParentNotElectable, claimant)
	}
	return nil
}

func mintParentHire(ctx context.Context, opts HireOptions, launcher driver.Launcher) (*HireMintResult, error) {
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

	parentID, err := hireParentID(opts)
	if err != nil {
		releaseBead(ctx, opts, beadID, opts.BeadActor, fmt.Sprintf("hire: mint parent id: %v", err))
		return nil, fmt.Errorf("engage: hire: mint parent engagement id: %w", err)
	}
	delegationID, err := idgen.NewDelegationID()
	if err != nil {
		releaseBead(ctx, opts, beadID, opts.BeadActor, fmt.Sprintf("hire: mint delegation id: %v", err))
		return nil, fmt.Errorf("engage: hire: mint delegation id: %w", err)
	}
	opts.delegationID = delegationID
	events.SetWriterDelegationID(delegationID)
	parentName := fmt.Sprintf("hire-%s-%s", strings.ReplaceAll(opts.Seat, ",", "-"), parentID[len(parentID)-6:])

	plannedStage(opts, "parent_brief", "")
	if opts.planned != nil {
		opts.planned.c.ParentBrief = MintUnknown
	}
	parentBriefRef, err := writeSharedBrief(opts, opts.Brief)
	if err != nil {
		releaseBead(ctx, opts, beadID, opts.BeadActor, fmt.Sprintf("hire: write parent brief blob: %v", err))
		return nil, fmt.Errorf("engage: hire: write parent brief blob: %w", err)
	}

	if opts.planned != nil {
		opts.planned.c.ParentBrief = MintConfirmed
		b := parentBriefRef
		opts.planned.c.ParentBriefRef = &b
	}
	beadIDCopy := beadID
	now := hireCreatedAt(opts)
	parentRow := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            parentID,
		DelegationID:            delegationID,
		Name:                    parentName,
		Verb:                    "hire",
		Source:                  opts.Source,
		Seat:                    opts.Seat,
		Role:                    roleRecord(opts.Role),
		CallerEngagementID:      opts.rules.caller.ID,
		ReadLimit:               opts.rules.readLimit("hire"),
		SecretsLimit:            opts.rules.secretsLimit(),
		WebSearch:               opts.rules.role.SearchesWeb(),
		NetSites:                opts.rules.role.Sites(),
		DriverTier:              string(launcher.Tier()),
		ModelRequested:          opts.ModelRequested,
		EffortRequested:         opts.EffortRequested,
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Brief:                   parentBriefRef,
		BaseCommit:              opts.BaseRef,
		BaseBranch:              opts.baseBranch,
		BeadID:                  &beadIDCopy,
		BeadActor:               recordedBeadActor(opts),
		Ledger:                  recordedLedgerMode(opts),
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisNoInvocation,
		Voices:                  opts.Voices,
		Turns:                   0,
		CreatedAt:               now,
	}
	if opts.planned != nil {
		parentRow.VoiceEngagementIDs = opts.planned.voiceIDs()
	}
	if opts.JudgeChoice != nil {
		if err := saveHireJudge(opts.RegistryRoot, parentID, *opts.JudgeChoice); err != nil {
			releaseBead(ctx, opts, beadID, opts.BeadActor, fmt.Sprintf("hire: %v", err))
			return nil, fmt.Errorf("engage: hire: %w", err)
		}
	}
	if err := createHireRow(opts, parentRow, true); err != nil {
		releaseBead(ctx, opts, beadID, opts.BeadActor, fmt.Sprintf("hire: create parent row: %v", err))
		return nil, fmt.Errorf("engage: hire: create parent row: %w", err)
	}

	if opts.planned != nil {
		opts.planned.c.ParentEvent = MintUnknown
	}
	if _, eerr := events.Append(parentID, pevent.EngagementStarted, "peer", opts.Seat, hireStartedData(opts, map[string]interface{}{
		"verb":         "hire",
		"seat":         opts.Seat,
		"driver_tier":  string(launcher.Tier()),
		"fence":        parentRow.Fence,
		"brief_sha256": parentBriefRef.SHA256,
	})); eerr != nil {
		fmt.Fprintf(opts.Stderr, "peer: warning: hire: %s started but could not be logged: %v\n", parentID, eerr)
	} else if opts.planned != nil {
		opts.planned.c.ParentEvent = MintConfirmed
	}

	voiceIDs := make([]string, 0, opts.Voices)
	minted := make([]*HireMintVoice, 0, opts.Voices)
	admitted := make([]*hirePrep, 0, opts.Voices)
	allRefused := true
	for i := 0; i < opts.Voices; i++ {
		voiceOpts, voiceLauncher := opts.forAgent(i, launcher)
		voiceOpts.plannedVoice = i
		prep, refused, verr := prepareHireVoice(ctx, voiceOpts, voiceLauncher, events, beadID, parentID)
		if verr != nil {
			releaseBead(ctx, opts, beadID, opts.BeadActor,
				fmt.Sprintf("hire: parent %s: voice %d/%d failed to mint: %v", parentID, i+1, opts.Voices, verr))
			if _, uerr := registry.Update(opts.RegistryRoot, parentID, func(p *registry.Row) error {
				p.State = registry.StateError
				return nil
			}); uerr != nil {
				fmt.Fprintf(opts.Stderr, "peer: warning: hire: %s: could not record the failure: %v\n", parentID, uerr)
			}
			return nil, fmt.Errorf("engage: hire: parent %s: voice %d/%d: %w", parentID, i+1, opts.Voices, verr)
		}
		if refused != nil {
			voiceIDs = append(voiceIDs, refused.EngagementID)
			minted = append(minted, &HireMintVoice{EngagementID: refused.EngagementID, Refused: true})
			continue
		}
		allRefused = false
		voiceIDs = append(voiceIDs, prep.row.EngagementID)
		minted = append(minted, &HireMintVoice{EngagementID: prep.row.EngagementID, Refused: false})
		admitted = append(admitted, prep)
	}

	_ = opts.BeadRunner.Comment(ctx, beadID,
		fmt.Sprintf("hire: parent %s dispatched %d voice(s): %s", parentID, opts.Voices, strings.Join(voiceIDs, ", ")))

	plannedStage(opts, "parent_membership", "")
	if _, err := registry.Update(opts.RegistryRoot, parentID, func(p *registry.Row) error {
		if opts.planned == nil {
			p.VoiceEngagementIDs = voiceIDs
		}
		return nil
	}); err != nil {
		releaseBead(ctx, opts, beadID, opts.BeadActor, fmt.Sprintf("hire: parent %s: record voice ids: %v", parentID, err))
		return nil, fmt.Errorf("engage: hire: parent %s: record voice ids: %w", parentID, err)
	}

	if allRefused {
		if _, err := registry.Update(opts.RegistryRoot, parentID, func(p *registry.Row) error {
			p.State = registry.StateError
			return nil
		}); err != nil {
			return nil, fmt.Errorf("engage: hire: parent %s: mark all-refused error: %w", parentID, err)
		}
		releaseBead(ctx, opts, beadID, opts.BeadActor,
			fmt.Sprintf("hire: parent %s: all %d voice(s) refused before launch; nothing to run", parentID, opts.Voices))
		return &HireMintResult{EngagementID: parentID, DelegationID: delegationID, BeadID: beadID, Refused: true, Voices: derefVoices(minted)}, nil
	}

	return &HireMintResult{
		EngagementID: parentID,
		DelegationID: delegationID,
		BeadID:       beadID,
		Voices:       derefVoices(minted),
	}, nil
}

func derefVoices(ps []*HireMintVoice) []HireMintVoice {
	out := make([]HireMintVoice, len(ps))
	for i, p := range ps {
		out[i] = *p
	}
	return out
}

func writeSharedBrief(opts HireOptions, text string) (registry.BriefRef, error) {
	ref, err := blob.Write(opts.BlobRoot, []byte(text))
	if err != nil {
		return registry.BriefRef{}, err
	}
	return registry.BriefRef{SHA256: ref.SHA256, Path: ref.Path, Bytes: ref.Bytes}, nil
}

func claimElection(registryRoot, parentID, self string, checks ...func(*registry.Row) error) (*registry.Row, error) {
	nowStr := time.Now().UTC().Format(time.RFC3339)
	selfCopy := self
	return registry.Update(registryRoot, parentID, func(p *registry.Row) error {
		for _, check := range checks {
			if e := check(p); e != nil {
				return e
			}
		}
		if p.GateClaimedBy != nil {
			return errGateAlreadyClaimed
		}
		if err := parentElectable(p); err != nil {
			return err
		}
		for _, id := range p.VoiceEngagementIDs {
			v, err := registry.Load(registryRoot, id)
			if err != nil {
				return fmt.Errorf("engage: election: load sibling %s: %w", id, err)
			}
			if !v.State.Terminal() {
				return errNotLastFinisher
			}
		}
		p.GateClaimedBy = &selfCopy
		nowCopy := nowStr
		p.GateClaimedAt = &nowCopy
		return nil
	})
}

func runElectionAndMaybeFinish(ctx context.Context, opts HireOptions, events *pevent.Writer, result *HireResult, parentID string) (*HireResult, error) {
	self := result.Voices[0].EngagementID
	parent, e := registry.Load(opts.RegistryRoot, parentID)
	if e != nil {
		return result, e
	}
	opts, e = PrepareRecoveredHireOptions(ctx, parent, opts)
	if e != nil {
		return result, e
	}
	if _, err := claimElection(opts.RegistryRoot, parentID, self, func(r *registry.Row) error { return checkHireAuthority(ctx, opts, r) }); err != nil {
		if errors.Is(err, errNotLastFinisher) || errors.Is(err, errGateAlreadyClaimed) || errors.Is(err, errParentNotElectable) {
			return result, nil
		}
		return result, fmt.Errorf("engage: election: %w", err)
	}
	opts.election = &electionAttempt{parent: parentID, claimant: self}
	return finishParentHire(ctx, opts, events, result, parentID)
}

func NoneFinished(ids []string, envs []*envelope.Envelope) error {
	var why strings.Builder
	for i, id := range ids {
		reason := "peer saved no record of it"
		if env := envs[i]; env != nil {
			reason = "ended as " + string(env.Status)
			if env.Error != nil {
				reason = env.Error.Code + ": " + env.Error.Message
			}
		}
		fmt.Fprintf(&why, "\n  %s  %s", id, reason)
	}
	return fmt.Errorf("%w%s", gate.ErrNoneFinished, why.String())
}

func noWinner(candidates []gate.Candidate, envs []*envelope.Envelope, cause error) error {
	if errors.Is(cause, gate.ErrNoneFinished) {
		ids := make([]string, len(candidates))
		for i, c := range candidates {
			ids[i] = c.EngagementID
		}
		return NoneFinished(ids, envs)
	}
	var done []string
	for _, c := range candidates {
		if c.Status == string(envelope.StatusSuccess) {
			done = append(done, c.EngagementID)
		}
	}
	return fmt.Errorf("%v\nNo winner was picked. The finished hires are kept: %s\nCompare them with peer hire harvest <id>, then land one with peer hire land <id> --preview", cause, strings.Join(done, ", "))
}

func finishParentHire(ctx context.Context, opts HireOptions, events *pevent.Writer, result *HireResult, parentID string) (*HireResult, error) {
	parent, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		return result, fmt.Errorf("engage: finish: load parent %s: %w", parentID, err)
	}
	if parent.BeadID == nil {
		return result, fmt.Errorf("engage: finish: parent %s has no bead id", parentID)
	}
	if e := checkHireAuthority(ctx, opts, parent); e != nil {
		return result, e
	}
	beadID := *parent.BeadID

	voices := make([]*registry.Row, 0, len(parent.VoiceEngagementIDs))
	for _, id := range parent.VoiceEngagementIDs {
		v, err := registry.Load(opts.RegistryRoot, id)
		if err != nil {
			return result, fmt.Errorf("engage: finish: load voice %s: %w", id, err)
		}
		voices = append(voices, v)
	}

	candidates := make([]gate.Candidate, len(voices))
	envs := make([]*envelope.Envelope, len(voices))
	for i, v := range voices {
		if opts.binding == nil {
			candidates[i], envs[i] = loadVoiceCandidate(opts.EnvelopeRoot, opts.BlobRoot, v)
		}
	}

	judge := opts.Judge
	if _, mcp := registry.MCPAdmissionOf(parent); mcp {
		if opts.binding == nil || opts.election == nil {
			return result, hireauth.Refuse("hire_authority_invalid")
		}
		candidates, envs, err = acquireMCPCandidates(ctx, opts, voices)
		if err != nil {
			return result, err
		}
		mechanical := opts.mcpJudge
		if mechanical == nil {
			mechanical = gate.MCPClaudeJudge{}
		}
		judge = &reservedJudge{opts: opts, attempt: opts.election, mechanical: mechanical}
	}
	if judge != nil && finishedCount(candidates) > 1 {
		attachChanges(ctx, opts, parent, voices, candidates)
	}
	decision, err := gate.Pick(ctx, candidates, judge)
	if !hireauth.IsRefusal(err) {
		recordVerdict(opts, parentID, decision, err)
	}
	if err != nil {
		if hireauth.IsRefusal(err) {
			return result, err
		}
		if e := checkStoredHireAuthority(ctx, opts, parentID); e != nil {
			return result, e
		}
		releaseBead(ctx, opts, beadID, opts.BeadActor,
			fmt.Sprintf("hire: parent %s: gate failed to pick a winner among %d voices: %v", parentID, len(voices), err))
		if _, uerr := registry.Update(opts.RegistryRoot, parentID, func(p *registry.Row) error {
			if opts.election != nil {
				if e := parentStillClaimedBy(p, opts.election.claimant); e != nil {
					return e
				}
			}
			p.State = registry.StateError
			return nil
		}); uerr != nil {
			fmt.Fprintf(opts.Stderr, "peer: warning: hire: %s: could not record the gate failure: %v\n", parentID, uerr)
		} else {
			logParentFinished(opts, events, parent, voices, nil)
		}
		return result, fmt.Errorf("engage: hire: parent %s: gate: %w", parentID, noWinner(candidates, envs, err))
	}

	if e := checkStoredHireAuthority(ctx, opts, parentID); e != nil {
		return result, e
	}
	winner := voices[decision.WinnerIndex]
	_ = opts.BeadRunner.Comment(ctx, beadID,
		fmt.Sprintf("hire: gate picked voice %s as winner (%s: %s); bead stays claimed by %s pending review/promote", winner.EngagementID, decision.Source, decision.Reasoning, opts.BeadActor))

	for i, v := range voices {
		if i == decision.WinnerIndex {
			continue
		}
		if v.State == registry.StateRetired {
			continue
		}
		if e := archiveLoserAndRecord(ctx, opts, events, result, v, v.Turns, retiredUsageFromEnvelope(envs[i]), winner.EngagementID, decision.Source); e != nil {
			return result, e
		}
	}

	winnerCopy := winner.EngagementID
	sourceCopy := decision.Source
	if _, err := registry.Update(opts.RegistryRoot, parentID, func(p *registry.Row) error {
		if opts.election != nil {
			if e := parentStillClaimedBy(p, opts.election.claimant); e != nil {
				return e
			}
		}
		p.State = registry.StateIdle
		p.WinnerEngagementID = &winnerCopy
		p.GateSource = &sourceCopy
		return nil
	}); err != nil {
		return result, fmt.Errorf("engage: finish: parent %s: terminal write: %w", parentID, err)
	}

	logParentFinished(opts, events, parent, voices, &winner.EngagementID)
	return result, nil
}

func logParentFinished(opts HireOptions, events *pevent.Writer, parent *registry.Row, voices []*registry.Row, winner *string) {
	voiceStates := make(map[string]interface{}, len(voices))
	for _, v := range voices {
		state := string(v.State)
		if reloaded, rerr := registry.Load(opts.RegistryRoot, v.EngagementID); rerr == nil {
			state = string(reloaded.State)
		}
		voiceStates[v.EngagementID] = state
	}
	data := map[string]interface{}{"outcome": "error", "winner_engagement_id": nil, "voice_states": voiceStates}
	if winner != nil {
		data["outcome"], data["winner_engagement_id"] = "idle", *winner
	}
	if _, eerr := events.Append(parent.EngagementID, pevent.EngagementParentFinished, "peer", parent.Seat, data); eerr != nil {
		fmt.Fprintf(opts.Stderr, "peer: warning: hire: %s finished but could not be logged: %v\n", parent.EngagementID, eerr)
	}
}

func retiredUsageFromEnvelope(env *envelope.Envelope) envelope.Usage {
	if env == nil {
		return envelope.UnreportedUsage()
	}
	return env.Usage
}

func loadVoiceCandidate(envelopeRoot, blobRoot string, row *registry.Row) (gate.Candidate, *envelope.Envelope) {
	status := "error"
	text := ""
	env, err := loadLatestEnvelope(envelopeRoot, row.EngagementID)
	if err != nil {
		env = nil
	}
	if env != nil {
		status = string(env.Status)
		if env.Status == envelope.StatusSuccess && env.Response != nil {
			if data, rerr := blob.ReadResponse(blobRoot, env.Response.SHA256, env.Response.BlobPath); rerr == nil {
				text = string(data)
			}
		}
	}
	return gate.Candidate{EngagementID: row.EngagementID, Seat: row.Seat, Status: status, Response: text}, env
}

func loadLatestEnvelope(root, id string) (*envelope.Envelope, error) {
	return envelope.LoadLatest(root, id)
}

// FinishParent is the exported entry point for `peer hire finish <parent>`:
// the same election+finish function a worker's own process calls, run
// instead from the calling process for recovery (a voice worker died
// mid-invoke, or the claimant died mid-gate). It refuses unless the parent
// is invoking, unclaimed, and every voice is terminal — the same mutate as
// claimElection, so the refusal sentinel is exactly errNotLastFinisher /
// errGateAlreadyClaimed / a not-invoking state check, never a second code
// path that could disagree with the worker's.
func FinishParent(ctx context.Context, opts HireOptions, events *pevent.Writer, parentID string) (*HireResult, error) {
	parent, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		return nil, fmt.Errorf("engage: hire finish: load %s: %w", parentID, err)
	}
	opts, err = PrepareRecoveredHireOptions(ctx, parent, opts)
	if err != nil {
		return nil, err
	}
	if parent.State != registry.StateInvoking || parent.FenceBasis != fence.BasisNoInvocation {
		return nil, fmt.Errorf("engage: hire finish: %s is not an electable parent (state=%s fence_basis=%s)", parentID, parent.State, parent.FenceBasis)
	}
	beadID := ""
	if parent.BeadID != nil {
		beadID = *parent.BeadID
	}
	result := &HireResult{BeadID: beadID, DelegationID: parent.DelegationID, ArchivedLosers: map[string]*reaper.ArchiveLoserResult{}}
	claimed, err := claimElection(opts.RegistryRoot, parentID, "peer-hire-finish", func(r *registry.Row) error { return checkHireAuthority(ctx, opts, r) })
	if err != nil {
		if errors.Is(err, errNotLastFinisher) {
			return nil, fmt.Errorf("engage: hire finish: %s: not every voice is terminal yet", parentID)
		}
		if errors.Is(err, errGateAlreadyClaimed) {
			return nil, fmt.Errorf("engage: hire finish: %s: gate already claimed by %s", parentID, valueOrEmpty(claimed))
		}
		if errors.Is(err, errParentNotElectable) {
			return nil, fmt.Errorf("engage: hire finish: %s is not an electable parent: %w", parentID, err)
		}
		return nil, fmt.Errorf("engage: hire finish: %s: %w", parentID, err)
	}
	opts.election = &electionAttempt{parent: parentID, claimant: "peer-hire-finish"}
	return finishParentHire(ctx, opts, events, result, parentID)
}

func valueOrEmpty(row *registry.Row) string {
	if row == nil || row.GateClaimedBy == nil {
		return "unknown"
	}
	return *row.GateClaimedBy
}

const killGraceTerminate = 2 * time.Second

func claimGateForKill(registryRoot, parentID, self string, checks ...func(*registry.Row) error) (*registry.Row, error) {
	nowStr := time.Now().UTC().Format(time.RFC3339)
	selfCopy := self
	return registry.Update(registryRoot, parentID, func(p *registry.Row) error {
		for _, check := range checks {
			if e := check(p); e != nil {
				return e
			}
		}
		if p.GateClaimedBy != nil {
			return errGateAlreadyClaimed
		}
		if err := parentElectable(p); err != nil {
			return err
		}
		p.GateClaimedBy = &selfCopy
		nowCopy := nowStr
		p.GateClaimedAt = &nowCopy
		return nil
	})
}

func terminalizeVoice(opts HireOptions, events *pevent.Writer, voiceID, reason string) error {
	if err := closeVoice(opts, events, voiceID, reason, registry.Update); err != nil {
		return err
	}
	supervisor.ReleaseLease(opts.RegistryRoot, voiceID)
	return nil
}

// stopVoice signals and closes a voice under its row's lock, for the reasons that KillAsk gives.
func stopVoice(opts HireOptions, events *pevent.Writer, voiceID, reason string) (signalled, leasePresent bool, signalErr, closeErr error) {
	closeErr = closeVoice(opts, events, voiceID, reason, func(root, id string, change func(*registry.Row) error) (*registry.Row, error) {
		return updateStartedRow(root, id, func(current *registry.Row, _ *supervisor.Lease) error {
			signalled, leasePresent, signalErr = signalVoiceProcess(root, id, supervisor.DefaultPidProbe, killGraceTerminate)
			return change(current)
		})
	})
	dropStoppedHomes()
	if signalled && signalErr == nil {
		_ = registry.RecordTurnEnded(opts.RegistryRoot, voiceID, 0, time.Now())
	}
	if closeErr == nil {
		supervisor.ReleaseLease(opts.RegistryRoot, voiceID)
	}
	return signalled, leasePresent, signalErr, closeErr
}

func closeVoice(opts HireOptions, events *pevent.Writer, voiceID, reason string, update func(string, string, func(*registry.Row) error) (*registry.Row, error)) error {
	row, err := registry.Load(opts.RegistryRoot, voiceID)
	if err != nil {
		return fmt.Errorf("engage: terminalize voice %s: load: %w", voiceID, err)
	}
	if row.State.Terminal() {
		return nil
	}

	if _, uerr := update(opts.RegistryRoot, voiceID, func(row *registry.Row) error {
		if row.State.Terminal() {
			return errVoiceAlreadyTerminal
		}
		env, _ := loadLatestEnvelope(opts.EnvelopeRoot, voiceID)
		if env == nil {
			fenceProfile := row.Fence
			if fenceProfile == nil {
				fenceProfile = fence.DegenerateProfile()
			}
			now := time.Now().UTC().Format(time.RFC3339Nano)
			stub := &envelope.Envelope{
				EnvelopeVersion: envelope.Version,
				EngagementID:    voiceID,
				Turn:            0,
				Seat:            row.Seat,
				DriverTier:      row.DriverTier,
				Status:          envelope.StatusError,
				Continuation:    envelope.NoneContinuation(),
				Model:           envelope.UnverifiedModel(row.ModelRequested),
				Usage:           envelope.CaptureFailedUsage(),
				Fence:           fenceProfile,
				FenceBasis:      row.FenceBasis,
				Error:           &envelope.Error{Code: "terminalized", Message: reason},
				StartedAt:       now,
				EndedAt:         now,
			}
			path, sha, serr := envelope.Store(opts.EnvelopeRoot, stub)
			if serr != nil {
				return fmt.Errorf("engage: terminalize voice %s: store stub envelope: %w", voiceID, serr)
			}
			if _, eerr := events.Append(voiceID, pevent.EngagementFailed, "peer", row.Seat, map[string]interface{}{
				"turn":         0,
				"status":       string(envelope.StatusError),
				"error":        map[string]interface{}{"code": "terminalized", "message": reason},
				"envelope_ref": pevent.EnvelopeRef{Path: path, SHA256: sha},
			}); eerr != nil {
				return fmt.Errorf("engage: terminalize voice %s: emit engagement_failed: %w", voiceID, eerr)
			}
		}
		row.State = registry.StateError
		return nil
	}); uerr != nil {
		if errors.Is(uerr, errVoiceAlreadyTerminal) {
			return nil
		}
		return fmt.Errorf("engage: terminalize voice %s: registry write: %w", voiceID, uerr)
	}
	return nil
}

// TerminalizeVoiceForSpawnFailure is terminalizeVoice's exported entry point
// for cmd/peer's spawn-failure branch: spawnDetachedHireWorker's error path
// calls this the moment startHireWorkerProcess fails, terminalizing exactly
// the one voice that never got a process — the parent and its siblings are
// never touched by this call.
func TerminalizeVoiceForSpawnFailure(opts HireOptions, events *pevent.Writer, voiceID string, spawnErr error) error {
	return terminalizeVoice(opts, events, voiceID, fmt.Sprintf("spawn failed: %v", spawnErr))
}

// TerminalizeVoiceForWorkerFailure records a worker failure even when the
// failure itself prevented authority recovery. Terminalization only writes the
// durable error envelope, event, registry state, and lease; it must not depend
// on the authority required to resume provider work.
func TerminalizeVoiceForWorkerFailure(opts HireOptions, events *pevent.Writer, voiceID string, workerErr error) error {
	return terminalizeVoice(opts, events, voiceID, fmt.Sprintf("worker failed before hire invocation: %v", workerErr))
}

// KillResult is what `peer hire kill` reports.
type KillResult struct {
	ParentEngagementID string
	BeadID             *string
	// Outcome is "error" (the normal KILL result) or "idle" (KILL discovered
	// every voice already terminal and undecided, and the election it
	// attempted with the marker it already holds succeeded).
	Outcome      string
	NoOp         bool
	VoicesKilled []string
	Voices       []KillVoiceResult
	Warnings     []string
}

type KillVoiceResult struct {
	EngagementID string             `json:"engagement_id"`
	Signalled    bool               `json:"signalled"`
	StateBefore  string             `json:"state_before"`
	StateAfter   string             `json:"state_after"`
	Worktree     KillWorktreeResult `json:"worktree"`
}

type KillWorktreeResult struct {
	Removed        bool    `json:"removed"`
	ArchivedAt     *string `json:"archived_at"`
	PreservedDirty bool    `json:"preserved_dirty"`
	AlreadyGone    bool    `json:"already_gone"`
}

// KillParentHire is `peer hire kill <parent-id>`: terminates the parent and
// every live voice, idempotently, without picking a winner — unless every
// voice is already terminal and undecided, in which case it runs the
// election it already holds the marker for rather than discard a decidable
// result.
func KillParentHire(ctx context.Context, opts HireOptions, events *pevent.Writer, parentID string, removeWorktrees bool) (*KillResult, error) {
	const self = "peer-hire-kill"
	initial, e := registry.Load(opts.RegistryRoot, parentID)
	if e != nil {
		return nil, e
	}
	parent, voices, missing, e := resolveHireFamilyForKill(opts.RegistryRoot, parentID)
	if e != nil {
		return nil, e
	}
	if parent == nil {
		opts, e = PrepareRecoveredHireOptions(ctx, initial, opts)
		if e != nil {
			return nil, e
		}
		return killParentlessHire(ctx, opts, events, initial, removeWorktrees)
	}
	parentID = parent.EngagementID
	if _, mcp := registry.MCPAdmissionOf(parent); mcp {
		opts, e = PrepareRecoveredHireOptions(ctx, parent, opts)
	} else {
		opts, e = normalizeHireOptions(opts, false)
		applyStoredLedgerMode(parent, &opts)
	}
	if e != nil {
		return nil, e
	}
	result := newKillResult(parent)
	if parent.State != registry.StateInvoking {
		result.NoOp = true
		result.Outcome = string(parent.State)
		if err := collectTerminalKillWorktrees(ctx, opts, parent, removeWorktrees, result); err != nil {
			return result, err
		}
		return result, nil
	}
	claimed, err := claimGateForKill(opts.RegistryRoot, parentID, self, func(r *registry.Row) error { return checkHireAuthority(ctx, opts, r) })
	if err != nil {
		if errors.Is(err, errGateAlreadyClaimed) || errors.Is(err, errParentNotElectable) {
			if parent, lerr := registry.Load(opts.RegistryRoot, parentID); lerr == nil && parent.State != registry.StateInvoking {
				result := newKillResult(parent)
				result.NoOp = true
				result.Outcome = string(parent.State)
				freshParent, _, _, rerr := resolveHireFamilyForKill(opts.RegistryRoot, parentID)
				if rerr != nil {
					return result, fmt.Errorf("engage: hire kill: %s: reload terminal family: %w", parentID, rerr)
				}
				if cerr := collectTerminalKillWorktrees(ctx, opts, freshParent, removeWorktrees, result); cerr != nil {
					return result, cerr
				}
				return result, nil
			}
			return nil, fmt.Errorf("engage: hire kill: %s: gate already claimed by %s, an election may be finishing; re-run kill if it does not settle: %w", parentID, valueOrEmpty(claimed), errGateAlreadyClaimed)
		}
		return nil, fmt.Errorf("engage: hire kill: %s: claim gate: %w", parentID, err)
	}

	parent, voices, missing, err = resolveHireFamilyForKill(opts.RegistryRoot, parentID)
	if err != nil {
		return result, fmt.Errorf("engage: hire kill: %s: reload after claim: %w", parentID, err)
	}
	opts.election = &electionAttempt{parent: parentID, claimant: self}
	result = newKillResult(parent)
	appendMissingKillVoices(result, missing)

	allVoicesAlreadyTerminal := len(parent.VoiceEngagementIDs) > 0 && len(missing) == 0
	for _, v := range voices {
		if !v.State.Terminal() {
			allVoicesAlreadyTerminal = false
			break
		}
	}
	if allVoicesAlreadyTerminal {
		hr := &HireResult{DelegationID: parent.DelegationID, ArchivedLosers: map[string]*reaper.ArchiveLoserResult{}}
		if parent.BeadID != nil {
			hr.BeadID = *parent.BeadID
		}
		finishOpts := opts
		finishOpts.BeadRunner = bead.NoopRunner{}
		if _, ferr := finishParentHire(ctx, finishOpts, events, hr, parentID); hireauth.IsRefusal(ferr) {
			return result, ferr
		} else if ferr == nil {
			result.Outcome = "idle"
			settled, lerr := registry.Load(opts.RegistryRoot, parentID)
			if lerr != nil {
				return result, fmt.Errorf("engage: hire kill: %s: reload settled parent: %w", parentID, lerr)
			}
			if err := collectTerminalKillWorktrees(ctx, opts, settled, removeWorktrees, result); err != nil {
				return result, err
			}
			return result, nil
		}
	}
	parentAlreadyTerminalFromFailedFinish := false
	if allVoicesAlreadyTerminal {
		if reloaded, rerr := registry.Load(opts.RegistryRoot, parentID); rerr == nil && reloaded.State != registry.StateInvoking {
			parentAlreadyTerminalFromFailedFinish = true
		}
	}

	if e := checkStoredHireAuthority(ctx, opts, parentID); e != nil {
		return result, e
	}
	warnings := append([]string(nil), result.Warnings...)
	var killedVoices []string
	for _, listed := range voices {
		v, verr := registry.Load(opts.RegistryRoot, listed.EngagementID)
		if verr != nil {
			missing := []killMissingVoice{{EngagementID: listed.EngagementID, Err: verr}}
			appendMissingKillVoices(result, missing)
			continue
		}
		id := v.EngagementID
		voiceResult := KillVoiceResult{EngagementID: id, StateBefore: string(v.State), StateAfter: string(v.State)}
		if v.State.Terminal() {
			if removeWorktrees {
				worktreeResult, werr := removeVoiceWorktree(ctx, opts, id)
				voiceResult.Worktree = worktreeResult
				if werr != nil {
					if hireauth.IsRefusal(werr) {
						return result, werr
					}
					warnings = append(warnings, fmt.Sprintf("voice %s: remove worktree: %v", id, werr))
				} else if worktreeResult.PreservedDirty {
					warnings = append(warnings, fmt.Sprintf("voice %s: worktree is dirty; archived and preserved", id))
				}
			}
			result.Voices = append(result.Voices, voiceResult)
			continue
		}
		if e := checkHireAuthority(ctx, opts, v); e != nil {
			return result, e
		}
		signalled, leasePresent, kerr, terr := stopVoice(opts, events, id, fmt.Sprintf("hire: parent %s killed by operator", parentID))
		if kerr != nil {
			voiceResult.Signalled = signalled
			if errors.Is(kerr, errLeaseNotSignalAuthority) {
				warnings = append(warnings, fmt.Sprintf("voice %s: not signalled (%v); if its worker is still alive on that host, stop it there", id, kerr))
			} else {
				warnings = append(warnings, fmt.Sprintf("voice %s: signal: %v", id, kerr))
			}
		} else {
			voiceResult.Signalled = signalled
		}
		if terr != nil {
			if hireauth.IsRefusal(terr) {
				return result, terr
			}
			warnings = append(warnings, fmt.Sprintf("voice %s: terminalize: %v", id, terr))
			result.Voices = append(result.Voices, voiceResult)
			continue
		}
		killedVoices = append(killedVoices, id)
		if removeWorktrees && (voiceResult.Signalled || !leasePresent) {
			worktreeResult, werr := removeVoiceWorktree(ctx, opts, id)
			voiceResult.Worktree = worktreeResult
			if werr != nil {
				if hireauth.IsRefusal(werr) {
					return result, werr
				}
				warnings = append(warnings, fmt.Sprintf("voice %s: remove worktree: %v", id, werr))
			} else if worktreeResult.PreservedDirty {
				warnings = append(warnings, fmt.Sprintf("voice %s: worktree is dirty; archived and preserved", id))
			}
		} else if removeWorktrees {
			warnings = append(warnings, fmt.Sprintf("voice %s: worktree preserved because its live worker was not confirmed stopped", id))
		}
		if reloaded, rerr := registry.Load(opts.RegistryRoot, id); rerr == nil {
			voiceResult.StateAfter = string(reloaded.State)
		}
		result.Voices = append(result.Voices, voiceResult)
	}

	if !parentAlreadyTerminalFromFailedFinish {
		if _, uerr := registry.Update(opts.RegistryRoot, parentID, func(p *registry.Row) error {
			if e := checkHireAuthority(ctx, opts, p); e != nil {
				return e
			}
			if e := parentStillClaimedBy(p, self); e != nil {
				return e
			}
			p.State = registry.StateError
			return nil
		}); uerr != nil {
			return result, fmt.Errorf("engage: hire kill: %s: terminal write: %w", parentID, uerr)
		}
	}

	if !parentAlreadyTerminalFromFailedFinish {
		if e := checkStoredHireAuthority(ctx, opts, parentID); e != nil {
			return result, e
		}
		voiceStates := make(map[string]interface{}, len(parent.VoiceEngagementIDs))
		for _, id := range parent.VoiceEngagementIDs {
			if v, lerr := registry.Load(opts.RegistryRoot, id); lerr == nil {
				voiceStates[id] = string(v.State)
			}
		}
		if _, eerr := events.Append(parentID, pevent.EngagementParentFinished, "peer", parent.Seat, map[string]interface{}{
			"outcome":              "error",
			"winner_engagement_id": nil,
			"voice_states":         voiceStates,
		}); eerr != nil {
			warnings = append(warnings, fmt.Sprintf("emit engagement_parent_finished: %v", eerr))
		}
	}
	if !parentAlreadyTerminalFromFailedFinish && parent.BeadID != nil {
		if e := checkStoredHireAuthority(ctx, opts, parentID); e != nil {
			return result, e
		}
		reason := fmt.Sprintf("hire: parent %s killed; voice(s) terminalized: %s", parentID, strings.Join(killedVoices, ", "))
		releaseBead(ctx, opts, *parent.BeadID, opts.BeadActor, reason)
	}

	result.Outcome = "error"
	result.VoicesKilled = killedVoices
	result.Warnings = warnings
	return result, nil
}

func trackedBeadID(row *registry.Row) *string {
	if row.SkipsSharedLedger() {
		return nil
	}
	return row.BeadID
}

func newKillResult(parent *registry.Row) *KillResult {
	result := &KillResult{ParentEngagementID: parent.EngagementID}
	if beadID := trackedBeadID(parent); beadID != nil {
		copied := *beadID
		result.BeadID = &copied
	}
	return result
}

func killParentlessHire(ctx context.Context, opts HireOptions, events *pevent.Writer, voice *registry.Row, removeWorktrees bool) (*KillResult, error) {
	result := newKillResult(voice)
	voiceResult := KillVoiceResult{EngagementID: voice.EngagementID, StateBefore: string(voice.State), StateAfter: string(voice.State)}
	if voice.State.Terminal() {
		result.NoOp = true
		result.Outcome = string(voice.State)
		if removeWorktrees {
			worktreeResult, err := removeVoiceWorktree(ctx, opts, voice.EngagementID)
			voiceResult.Worktree = worktreeResult
			if err != nil {
				if hireauth.IsRefusal(err) {
					return result, err
				}
				result.Warnings = append(result.Warnings, fmt.Sprintf("voice %s: remove worktree: %v", voice.EngagementID, err))
			}
			if worktreeResult.PreservedDirty {
				result.Warnings = append(result.Warnings, fmt.Sprintf("voice %s: worktree is dirty; archived and preserved", voice.EngagementID))
			}
		}
		result.Voices = append(result.Voices, voiceResult)
		return result, nil
	}
	if err := checkHireAuthority(ctx, opts, voice); err != nil {
		return result, err
	}
	signalled, leasePresent, signalErr, closeErr := stopVoice(opts, events, voice.EngagementID, fmt.Sprintf("hire: parentless voice %s killed by operator", voice.EngagementID))
	voiceResult.Signalled = signalled
	if signalErr != nil {
		if errors.Is(signalErr, errLeaseNotSignalAuthority) {
			result.Warnings = append(result.Warnings, fmt.Sprintf("voice %s: not signalled (%v); if its worker is still alive on that host, stop it there", voice.EngagementID, signalErr))
		} else {
			result.Warnings = append(result.Warnings, fmt.Sprintf("voice %s: signal: %v", voice.EngagementID, signalErr))
		}
	}
	if closeErr != nil {
		return result, closeErr
	}
	if removeWorktrees && (voiceResult.Signalled || !leasePresent) {
		worktreeResult, err := removeVoiceWorktree(ctx, opts, voice.EngagementID)
		voiceResult.Worktree = worktreeResult
		if err != nil {
			if hireauth.IsRefusal(err) {
				return result, err
			}
			result.Warnings = append(result.Warnings, fmt.Sprintf("voice %s: remove worktree: %v", voice.EngagementID, err))
		}
		if worktreeResult.PreservedDirty {
			result.Warnings = append(result.Warnings, fmt.Sprintf("voice %s: worktree is dirty; archived and preserved", voice.EngagementID))
		}
	} else if removeWorktrees {
		result.Warnings = append(result.Warnings, fmt.Sprintf("voice %s: worktree preserved because its live worker was not confirmed stopped", voice.EngagementID))
	}
	if reloaded, err := registry.Load(opts.RegistryRoot, voice.EngagementID); err == nil {
		voiceResult.StateAfter = string(reloaded.State)
	}
	result.Outcome = voiceResult.StateAfter
	if voiceResult.StateAfter == string(registry.StateError) {
		result.VoicesKilled = []string{voice.EngagementID}
	}
	result.Voices = append(result.Voices, voiceResult)
	return result, nil
}

func collectTerminalKillWorktrees(ctx context.Context, opts HireOptions, parent *registry.Row, removeWorktrees bool, result *KillResult) error {
	if parent == nil {
		return fmt.Errorf("engage: hire kill: collect worktrees without a parent")
	}
	for _, id := range parent.VoiceEngagementIDs {
		voice, loadErr := registry.Load(opts.RegistryRoot, id)
		if loadErr != nil {
			appendMissingKillVoices(result, []killMissingVoice{{EngagementID: id, Err: loadErr}})
			continue
		}
		voiceResult := KillVoiceResult{EngagementID: voice.EngagementID, StateBefore: string(voice.State), StateAfter: string(voice.State)}
		if !voice.State.Terminal() {
			result.Warnings = append(result.Warnings, fmt.Sprintf("voice %s: worktree preserved because voice state is still %s", voice.EngagementID, voice.State))
			result.Voices = append(result.Voices, voiceResult)
			continue
		}
		if removeWorktrees {
			worktreeResult, err := removeVoiceWorktree(ctx, opts, voice.EngagementID)
			voiceResult.Worktree = worktreeResult
			if err != nil {
				if hireauth.IsRefusal(err) {
					return err
				}
				result.Warnings = append(result.Warnings, fmt.Sprintf("voice %s: remove worktree: %v", voice.EngagementID, err))
			} else if worktreeResult.PreservedDirty {
				result.Warnings = append(result.Warnings, fmt.Sprintf("voice %s: worktree is dirty; archived and preserved", voice.EngagementID))
			}
		}
		result.Voices = append(result.Voices, voiceResult)
	}
	return nil
}

type killMissingVoice struct {
	EngagementID string
	Err          error
}

func appendMissingKillVoices(result *KillResult, missing []killMissingVoice) {
	for _, voice := range missing {
		result.Warnings = append(result.Warnings, fmt.Sprintf("voice %s: unavailable: %v", voice.EngagementID, voice.Err))
		result.Voices = append(result.Voices, KillVoiceResult{
			EngagementID: voice.EngagementID,
			StateBefore:  "missing",
			StateAfter:   "missing",
		})
	}
}

func resolveHireFamilyForKill(registryRoot, id string) (*registry.Row, []*registry.Row, []killMissingVoice, error) {
	row, err := registry.Load(registryRoot, id)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("engage: hire family: load %s: %w", id, err)
	}
	if row.Verb != "hire" {
		return nil, nil, nil, fmt.Errorf("engage: hire family: engagement %s has verb %q, not hire", id, row.Verb)
	}
	parent := row
	if row.ParentEngagementID != nil {
		parent, err = registry.Load(registryRoot, *row.ParentEngagementID)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("engage: hire family: load parent %s: %w", *row.ParentEngagementID, err)
		}
	}
	if parent.Verb != "hire" {
		return nil, nil, nil, fmt.Errorf("engage: hire family: parent %s has verb %q, not hire", parent.EngagementID, parent.Verb)
	}
	if row.ParentEngagementID == nil {
		if admission, ok := registry.MCPAdmissionOf(row); !ok || admission.RowRole != "parent" {
			if row.Voices <= 1 && len(row.VoiceEngagementIDs) == 0 {
				return nil, []*registry.Row{row}, nil, nil
			}
		}
	}
	voices := make([]*registry.Row, 0, len(parent.VoiceEngagementIDs))
	missing := make([]killMissingVoice, 0)
	for _, voiceID := range parent.VoiceEngagementIDs {
		voice, loadErr := registry.Load(registryRoot, voiceID)
		var newer *registry.NewerRecordError
		var foreign *registry.ForeignRecordError
		if errors.As(loadErr, &newer) || errors.As(loadErr, &foreign) {
			return nil, nil, nil, fmt.Errorf("engage: hire family: voice %s: %w", voiceID, loadErr)
		}
		if loadErr != nil {
			missing = append(missing, killMissingVoice{EngagementID: voiceID, Err: loadErr})
			continue
		}
		if voice.Verb != "hire" {
			missing = append(missing, killMissingVoice{EngagementID: voiceID, Err: fmt.Errorf("has verb %q, not hire", voice.Verb)})
			continue
		}
		voices = append(voices, voice)
	}
	return parent, voices, missing, nil
}

func dropStoppedHomes() {
	copilot.DropStoppedSignIns(stateroot.Path("copilot-sessions"), nil)
	gemini.DropStoppedHomes()
}

func killVoiceProcess(leaseDir, voiceID string, probe supervisor.PidProbe, grace time.Duration) (signaled bool, err error) {
	defer dropStoppedHomes()
	if signaled, _, err = signalVoiceProcess(leaseDir, voiceID, probe, grace); signaled && err == nil {
		_ = registry.RecordTurnEnded(leaseDir, voiceID, 0, time.Now())
	}
	return signaled, err
}

func signalVoiceProcess(leaseDir, voiceID string, probe supervisor.PidProbe, grace time.Duration) (signaled bool, leasePresent bool, err error) {
	lease, lerr := supervisor.LoadLease(leaseDir, voiceID)
	if lerr != nil {
		return false, false, fmt.Errorf("load lease: %w", lerr)
	}
	if lease == nil {
		return false, false, nil
	}
	leasePresent = true
	if aerr := leaseSignalAuthority(lease, time.Now()); aerr != nil {
		return false, true, aerr
	}
	var pids []int
	defer func() {
		waitPidsDead(pids, probe, time.Second)
	}()
	if lease.Pid > 0 {
		pids = append(pids, lease.Pid)
	}
	// A provider that leads its own process group (gemini on Linux, where
	// the provider is bwrap; claude) is signalled as a group, so agy's
	// children die with it. This must happen while the provider is alive:
	// once it dies, nothing can say whether its pid led a group. Signalling
	// the worker first could end the provider (bwrap's --die-with-parent)
	// before that check, so the group goes first too.
	providerGroup := 0
	if lease.ProviderPid != nil && *lease.ProviderPid > 0 {
		pids = append(pids, *lease.ProviderPid)
		if probe(*lease.ProviderPid) && processGroupLeader(*lease.ProviderPid) {
			providerGroup = *lease.ProviderPid
		}
	}
	// groupSignaled records that the group SIGTERM was delivered. If it ends
	// the whole tree before the probes below run (the caller descheduled
	// under load), every pid reads dead, yet this call did the signalling
	// and must report it.
	groupSignaled := false
	if providerGroup > 0 {
		defer func() { _ = killGroup(providerGroup) }() // stragglers, whatever the path out
		if terr := terminateGroup(providerGroup); terr != nil {
			err = fmt.Errorf("SIGTERM group %d: %w", providerGroup, terr)
		} else {
			groupSignaled = true
		}
	}
	// On windows a detached voice worker runs inside a Job Object named for
	// its engagement, and ending that job ends the worker, the provider,
	// and every grandchild, which per-pid signals cannot reach. A no-op on
	// unix (found is always false there).
	treeSignaled := false
	if found, jerr := terminateEngagementTree(voiceID); jerr != nil {
		err = fmt.Errorf("terminate job for %s: %w", voiceID, jerr)
	} else if found {
		treeSignaled = true
		waitPidsDead(pids, probe, grace)
	}
	live := false
	for _, pid := range pids {
		if probe(pid) {
			live = true
			if terr := sendTerminate(pid); terr != nil && probe(pid) {
				err = fmt.Errorf("SIGTERM pid %d: %w", pid, terr)
			}
		}
	}
	if !live {
		return groupSignaled || treeSignaled, true, err
	}
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		anyAlive := false
		for _, pid := range pids {
			if probe(pid) {
				anyAlive = true
			}
		}
		if !anyAlive {
			return true, true, err
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, pid := range pids {
		if probe(pid) {
			if kerr := sendKill(pid); kerr != nil && probe(pid) {
				err = fmt.Errorf("SIGKILL pid %d: %w", pid, kerr)
			}
		}
	}
	return true, true, err
}

// errLeaseNotSignalAuthority marks a lease whose pids this process may not
// signal: written on another host, unparseable, or expired. An expired or
// foreign lease's pid may already name an unrelated process (pid reuse), so
// signalling it could kill the wrong thing.
var errLeaseNotSignalAuthority = errors.New("lease is not authority to signal")

func leaseSignalAuthority(lease *supervisor.Lease, now time.Time) error {
	host, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("%w: resolve local host: %v", errLeaseNotSignalAuthority, err)
	}
	if lease.Host == "" || lease.Host != host {
		return fmt.Errorf("%w: lease host %q is not this host", errLeaseNotSignalAuthority, lease.Host)
	}
	expiresAt, err := lease.ExpiresAt()
	if err != nil {
		return fmt.Errorf("%w: unreadable lease expiry: %v", errLeaseNotSignalAuthority, err)
	}
	if !now.Before(expiresAt) {
		return fmt.Errorf("%w: lease expired at %s", errLeaseNotSignalAuthority, lease.LeaseExpiresAt)
	}
	return nil
}

func waitPidsDead(pids []int, probe supervisor.PidProbe, grace time.Duration) {
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		alive := false
		for _, pid := range pids {
			if probe(pid) {
				alive = true
			}
		}
		if !alive {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func removeVoiceWorktree(ctx context.Context, opts HireOptions, voiceID string) (KillWorktreeResult, error) {
	if e := checkStoredHireAuthority(ctx, opts, voiceID); e != nil {
		return KillWorktreeResult{}, e
	}
	row, err := registry.Load(opts.RegistryRoot, voiceID)
	if err != nil {
		return KillWorktreeResult{}, fmt.Errorf("load voice %s: %w", voiceID, err)
	}
	if row.Workdir == nil || *row.Workdir == "" {
		return KillWorktreeResult{AlreadyGone: true}, nil
	}
	if _, statErr := os.Stat(*row.Workdir); statErr != nil {
		if os.IsNotExist(statErr) {
			return KillWorktreeResult{AlreadyGone: true}, nil
		}
		return KillWorktreeResult{}, fmt.Errorf("stat worktree %s: %w", *row.Workdir, statErr)
	}
	branch := worktree.BranchName(row.Seat, row.EngagementID)
	archivedAt, found, err := existingKillArchive(ctx, opts, voiceID)
	if err != nil {
		return KillWorktreeResult{}, err
	}
	if !found {
		archive, archiveErr := worktree.DoIn(ctx, opts.RepoRoot, *row.Workdir, branch, opts.ArchiveRoot, row.EngagementID)
		if archiveErr != nil {
			return KillWorktreeResult{}, fmt.Errorf("archive before removal: %w", archiveErr)
		}
		archivedAt, err = archiveTimestamp(archive)
		if err != nil {
			return KillWorktreeResult{}, err
		}
	}
	result := KillWorktreeResult{ArchivedAt: &archivedAt}
	if killRemoveHook != nil {
		killRemoveHook(voiceID)
	}
	if err := worktree.RefuseHiddenOrDirty(ctx, opts.RepoRoot, *row.Workdir); err != nil {
		result.PreservedDirty = true
		return result, nil
	}
	if err := worktree.UnsafeHistory(ctx, opts.RepoRoot); err != nil {
		return result, err
	}
	if err := worktree.Remove(ctx, opts.RepoRoot, *row.Workdir, worktree.RemoveOptions{}); err != nil {
		status, inspectErr := worktree.Inspect(ctx, opts.RepoRoot, *row.Workdir, branch, "HEAD")
		if inspectErr == nil && status.Dirty {
			result.PreservedDirty = true
			return result, nil
		}
		return result, fmt.Errorf("remove worktree %s: %w", *row.Workdir, err)
	}
	result.Removed = true
	return result, nil
}

var killRemoveHook func(voiceID string)

func existingKillArchive(ctx context.Context, opts HireOptions, voiceID string) (string, bool, error) {
	archiveRoot := opts.ArchiveRoot
	if !filepath.IsAbs(archiveRoot) {
		archiveRoot = filepath.Join(opts.RepoRoot, archiveRoot)
	}
	entries, err := os.ReadDir(archiveRoot)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read archive root %s: %w", archiveRoot, err)
	}
	prefix := voiceID + "-"
	var earliest time.Time
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".tar.gz") {
			continue
		}
		stem := strings.TrimSuffix(name, ".tar.gz")
		stamp := strings.TrimPrefix(stem, prefix)
		at, parseErr := time.Parse("20060102T150405Z", stamp)
		if parseErr != nil {
			continue
		}
		manifest := filepath.Join(archiveRoot, stem+".manifest.json")
		if _, statErr := os.Lstat(manifest); statErr == nil {
			if _, verifyErr := worktree.VerifyArchiveManifest(ctx, opts.RepoRoot, manifest); verifyErr != nil {
				continue
			}
		} else if !os.IsNotExist(statErr) || stamp != at.UTC().Format("20060102T150405Z") {
			continue
		} else if _, bundleErr := os.Stat(filepath.Join(archiveRoot, stem+".bundle")); bundleErr != nil {
			continue
		}
		if earliest.IsZero() || at.Before(earliest) {
			earliest = at
		}
	}
	if earliest.IsZero() {
		return "", false, nil
	}
	return earliest.UTC().Format(time.RFC3339), true, nil
}

func archiveTimestamp(archive worktree.Archive) (string, error) {
	base := filepath.Base(archive.TarPath)
	if !strings.HasSuffix(base, ".tar.gz") {
		return "", fmt.Errorf("archive tar path %q has no timestamp", archive.TarPath)
	}
	stamp := strings.TrimSuffix(base, ".tar.gz")
	cut := strings.LastIndex(stamp, "-")
	if cut < 0 {
		return "", fmt.Errorf("archive tar path %q has no timestamp", archive.TarPath)
	}
	at, err := time.Parse("20060102T150405Z", stamp[cut+1:])
	if err != nil {
		return "", fmt.Errorf("archive tar path %q has invalid timestamp: %w", archive.TarPath, err)
	}
	return at.UTC().Format(time.RFC3339), nil
}

// HarvestVoice is one voice's read-only disposition.
type HarvestVoice struct {
	EngagementID       string             `json:"engagement_id"`
	State              string             `json:"state"`
	Terminal           bool               `json:"terminal"`
	Healthy            bool               `json:"healthy"`
	Branch             string             `json:"branch"`
	HeadOID            *string            `json:"head_oid"`
	CommitsAheadOfBase *int               `json:"commits_ahead_of_base"`
	Diffstat           *HarvestDiffstat   `json:"diffstat"`
	WorktreeMissing    bool               `json:"worktree_missing"`
	HasResponse        bool               `json:"has_response"`
	EnvelopeStatus     string             `json:"envelope_status"`
	Error              *HarvestVoiceError `json:"error"`
}

type HarvestDiffstat struct {
	Files      int `json:"files"`
	Insertions int `json:"insertions"`
	Deletions  int `json:"deletions"`
}

type HarvestVoiceError struct {
	Operation string `json:"operation"`
	Message   string `json:"message"`
}

type HarvestDiffPage struct {
	EngagementID  string `json:"engagement_id"`
	BaseOID       string `json:"base_oid"`
	HeadOID       string `json:"head_oid"`
	Offset        int    `json:"offset"`
	MaxBytes      int    `json:"max_bytes"`
	ContentBase64 string `json:"content_base64"`
	Truncated     bool   `json:"truncated"`
	NextOffset    *int   `json:"next_offset"`
}

type HarvestOptions struct {
	DiffVoice string
	MaxBytes  int
	Offset    int
}

// HarvestResult is `peer hire harvest <parent-id>`'s report. Field tags
// match the documented wire shape so `--json` emits that shape rather than
// raw Go field names.
type HarvestResult struct {
	ParentEngagementID string             `json:"parent_engagement_id"`
	FamilyEngagementID string             `json:"family_engagement_id"`
	FamilyKind         string             `json:"family_kind"`
	ParentState        string             `json:"parent_state"`
	WinnerEngagementID *string            `json:"winner_engagement_id"`
	GateSource         *string            `json:"gate_source"`
	BeadID             *string            `json:"bead_id"`
	BaseRef            string             `json:"base_ref"`
	BaseOID            *string            `json:"base_oid"`
	BaseError          *HarvestVoiceError `json:"base_error"`
	BaseSource         string             `json:"base_source"`
	Errors             bool               `json:"errors"`
	Voices             []HarvestVoice     `json:"voices"`
	Diff               *HarvestDiffPage   `json:"diff"`
}

// HarvestParentHire is `peer hire harvest <parent-id>`: read-only, no
// registry write, no signal, no gate claim. Works whether the parent is
// live, stuck, or terminal — this function never mutates anything.
func HarvestParentHire(ctx context.Context, opts HireOptions, parentID string) (*HarvestResult, error) {
	return HarvestParentHireWithOptions(ctx, opts, parentID, HarvestOptions{})
}

func ResolveHireFamily(registryRoot, id string) (*registry.Row, []*registry.Row, error) {
	row, err := registry.LoadForReading(registryRoot, id)
	if err != nil {
		return nil, nil, fmt.Errorf("engage: hire family: load %s: %w", id, err)
	}
	if row.Verb != "hire" {
		return nil, nil, fmt.Errorf("engage: hire family: engagement %s has verb %q, not hire", id, row.Verb)
	}
	if row.ParentEngagementID != nil {
		parent, err := registry.LoadForReading(registryRoot, *row.ParentEngagementID)
		if err != nil {
			return nil, nil, fmt.Errorf("engage: hire family: load parent %s: %w", *row.ParentEngagementID, err)
		}
		return loadHireFamilyVoices(registryRoot, parent)
	}
	if admission, ok := registry.MCPAdmissionOf(row); ok && admission.RowRole == "parent" {
		return loadHireFamilyVoices(registryRoot, row)
	}
	if row.Voices > 1 || len(row.VoiceEngagementIDs) != 0 {
		return loadHireFamilyVoices(registryRoot, row)
	}
	return nil, []*registry.Row{row}, nil
}

func loadHireFamilyVoices(registryRoot string, parent *registry.Row) (*registry.Row, []*registry.Row, error) {
	if parent.Verb != "hire" {
		return nil, nil, fmt.Errorf("engage: hire family: parent %s has verb %q, not hire", parent.EngagementID, parent.Verb)
	}
	voices := make([]*registry.Row, 0, len(parent.VoiceEngagementIDs))
	for _, id := range parent.VoiceEngagementIDs {
		voice, err := registry.LoadForReading(registryRoot, id)
		if err != nil {
			return nil, nil, fmt.Errorf("engage: hire family: load voice %s: %w", id, err)
		}
		if voice.Verb != "hire" {
			return nil, nil, fmt.Errorf("engage: hire family: voice %s has verb %q, not hire", id, voice.Verb)
		}
		voices = append(voices, voice)
	}
	return parent, voices, nil
}

const maxHarvestVoices = 4

func HarvestParentHireWithOptions(ctx context.Context, opts HireOptions, id string, harvestOpts HarvestOptions) (*HarvestResult, error) {
	parent, voices, err := ResolveHireFamily(opts.RegistryRoot, id)
	if err != nil {
		return nil, err
	}
	if parent == nil && len(voices) == 0 {
		return nil, fmt.Errorf("engage: hire harvest: family %s has no voice rows", id)
	}
	if len(voices) > maxHarvestVoices {
		return nil, fmt.Errorf("engage: hire harvest: family %s has %d voices; the harvest contract permits at most %d", id, len(voices), maxHarvestVoices)
	}
	family := parent
	if family == nil {
		family = voices[0]
	}
	base := harvestBase(ctx, opts, family)
	familyKind := "parent"
	if parent == nil {
		familyKind = "single_voice"
	}
	result := &HarvestResult{
		ParentEngagementID: family.EngagementID,
		FamilyEngagementID: family.EngagementID,
		FamilyKind:         familyKind,
		ParentState:        string(family.State),
		WinnerEngagementID: parentString(parent, func(row *registry.Row) *string { return row.WinnerEngagementID }),
		GateSource:         parentString(parent, func(row *registry.Row) *string { return row.GateSource }),
		BeadID:             trackedBeadID(family),
		BaseRef:            base.Ref,
		BaseOID:            base.OID,
		BaseError:          harvestOperationError("base_oid", base.Err),
		BaseSource:         base.Source,
		Errors:             base.Err != nil,
		Voices:             make([]HarvestVoice, 0, len(voices)),
	}
	tips := make(map[string]*string, len(voices))
	for _, v := range voices {
		branch := worktree.BranchName(v.Seat, v.EngagementID)
		headOID, headErr := gitCommitOID(ctx, base.RepoRoot, "refs/heads/"+branch)
		tips[v.EngagementID] = headOID
		commits, commitsErr := commitsAheadOfPinnedBase(ctx, base.RepoRoot, base.OID, base.Err, headOID, headErr)
		diffstat, diffstatErr := diffstatAgainstPinnedBase(ctx, base.RepoRoot, base.OID, base.Err, headOID, headErr)
		worktreeMissing := true
		if v.Workdir != nil && *v.Workdir != "" {
			if _, statErr := os.Stat(*v.Workdir); statErr == nil {
				worktreeMissing = false
			}
		}
		candidate, env := loadVoiceCandidate(opts.EnvelopeRoot, opts.BlobRoot, v)
		hasResponse := env != nil
		envelopeStatus := ""
		if env != nil {
			envelopeStatus = string(env.Status)
		}
		terminal := v.State.Terminal()
		healthy := (terminal && candidate.Status == string(envelope.StatusSuccess)) || (!terminal && isVoiceProcessLive(opts.RegistryRoot, v))
		harvestErr := harvestVoiceError(headErr, commitsErr, diffstatErr)
		if harvestErr != nil {
			result.Errors = true
		}
		result.Voices = append(result.Voices, HarvestVoice{
			EngagementID:       v.EngagementID,
			State:              string(v.State),
			Terminal:           terminal,
			Healthy:            healthy,
			Branch:             branch,
			HeadOID:            headOID,
			CommitsAheadOfBase: commits,
			Diffstat:           diffstat,
			WorktreeMissing:    worktreeMissing,
			HasResponse:        hasResponse,
			EnvelopeStatus:     envelopeStatus,
			Error:              harvestErr,
		})
	}
	if harvestOpts.DiffVoice != "" {
		if harvestOpts.MaxBytes <= 0 || harvestOpts.MaxBytes > maxHarvestDiffBytes || harvestOpts.Offset < 0 || harvestOpts.Offset > maxHarvestDiffOffset || harvestOpts.Offset > maxHarvestDiffOffset-harvestOpts.MaxBytes {
			return nil, fmt.Errorf("engage: hire harvest: diff page bounds are invalid")
		}
		voice := harvestVoiceByID(voices, harvestOpts.DiffVoice)
		if voice == nil {
			return nil, fmt.Errorf("engage: hire harvest: diff voice %s is not a member of %s", harvestOpts.DiffVoice, family.EngagementID)
		}
		if base.OID == nil {
			return nil, fmt.Errorf("engage: hire harvest: cannot page diff without a resolved base: %w", base.Err)
		}
		headOID := tips[voice.EngagementID]
		if headOID == nil {
			return nil, fmt.Errorf("engage: hire harvest: cannot page diff for %s without a resolved head", voice.EngagementID)
		}
		page, pageErr := harvestDiffPage(ctx, base.RepoRoot, *base.OID, *headOID, voice.EngagementID, harvestOpts.Offset, harvestOpts.MaxBytes)
		if pageErr != nil {
			return nil, fmt.Errorf("engage: hire harvest: diff page for %s: %w", voice.EngagementID, pageErr)
		}
		result.Diff = page
	}
	return result, nil
}

func parentString(parent *registry.Row, field func(*registry.Row) *string) *string {
	if parent == nil {
		return nil
	}
	return field(parent)
}

const maxHarvestDiffBytes = 1 << 20
const maxHarvestDiffOffset = 32 << 20

type harvestBaseResult struct {
	Ref      string
	OID      *string
	Source   string
	RepoRoot string
	Err      error
}

func harvestBase(ctx context.Context, opts HireOptions, family *registry.Row) harvestBaseResult {
	repoRoot := opts.RepoRoot
	ref := opts.BaseRef
	admission, hasAdmission := registry.MCPAdmissionOf(family)
	if err := family.RefuseForeign(); err != nil && admission.Execution.RepositoryRoot != "" {
		return harvestBaseResult{Ref: ref, Source: "recorded", RepoRoot: repoRoot, Err: err}
	}
	if hasAdmission {
		// MCP execution custody owns the repository containing both the base
		// and every voice branch, independent of which ref selects the base.
		if admission.Execution.RepositoryRoot != "" {
			repoRoot = admission.Execution.RepositoryRoot
		}
	}

	recordedRef := family.BaseCommit
	if hasAdmission && admission.Execution.BaseRef != "" {
		recordedRef = admission.Execution.BaseRef
	}
	if recordedRef == "" && hasAdmission {
		recordedRef = admission.Execution.BaseCommit
	}
	if recordedRef == "" {
		recordedRef = "HEAD"
	}
	if ref == "" {
		ref = recordedRef
	}

	if family.BaseCommit != "" && !fullCommitOID.MatchString(family.BaseCommit) {
		return harvestBaseResult{Ref: ref, Source: "recorded", RepoRoot: repoRoot, Err: fmt.Errorf("engage: hire harvest: invalid recorded base_commit %q", family.BaseCommit)}
	}
	if hasAdmission && admission.Execution.BaseCommit != "" && !fullCommitOID.MatchString(admission.Execution.BaseCommit) {
		return harvestBaseResult{Ref: ref, Source: "recorded", RepoRoot: repoRoot, Err: fmt.Errorf("engage: hire harvest: invalid MCP recorded base_commit %q", admission.Execution.BaseCommit)}
	}
	if hasAdmission && family.BaseCommit != "" && admission.Execution.BaseCommit != "" && family.BaseCommit != admission.Execution.BaseCommit {
		return harvestBaseResult{Ref: ref, Source: "recorded", RepoRoot: repoRoot, Err: fmt.Errorf("engage: hire harvest: row base_commit %q does not match MCP admission base_commit %q", family.BaseCommit, admission.Execution.BaseCommit)}
	}

	if opts.BaseRef != "" {
		base, err := gitCommitOID(ctx, repoRoot, opts.BaseRef)
		return harvestBaseResult{Ref: opts.BaseRef, OID: base, Source: "caller", RepoRoot: repoRoot, Err: err}
	}
	if family.BaseCommit != "" {
		// Mint records the immutable base for every hire family. Harvest must
		// keep that comparison epoch even when RepoRoot has advanced since the
		// worktree was made.
		base, err := gitCommitOID(ctx, repoRoot, family.BaseCommit)
		return harvestBaseResult{Ref: ref, OID: base, Source: "recorded", RepoRoot: repoRoot, Err: err}
	}
	if hasAdmission && admission.Execution.BaseCommit != "" {
		base, err := gitCommitOID(ctx, repoRoot, admission.Execution.BaseCommit)
		return harvestBaseResult{Ref: ref, OID: base, Source: "recorded", RepoRoot: repoRoot, Err: err}
	}
	ref = "HEAD"
	base, err := gitCommitOID(ctx, repoRoot, ref)
	return harvestBaseResult{Ref: ref, OID: base, Source: "head", RepoRoot: repoRoot, Err: err}
}

func harvestVoiceByID(voices []*registry.Row, id string) *registry.Row {
	for _, voice := range voices {
		if voice.EngagementID == id {
			return voice
		}
	}
	return nil
}

func harvestVoiceError(headErr, commitsErr, diffstatErr error) *HarvestVoiceError {
	var parts []string
	for _, check := range []struct {
		operation string
		err       error
	}{
		{operation: "head_oid", err: headErr},
		{operation: "commits_ahead_of_base", err: commitsErr},
		{operation: "diffstat", err: diffstatErr},
	} {
		if check.err != nil {
			parts = append(parts, check.operation+": "+check.err.Error())
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return &HarvestVoiceError{Operation: "git", Message: strings.Join(parts, "; ")}
}

func harvestOperationError(operation string, err error) *HarvestVoiceError {
	if err == nil {
		return nil
	}
	return &HarvestVoiceError{Operation: operation, Message: err.Error()}
}

func gitCommitOID(ctx context.Context, repoRoot, ref string) (*string, error) {
	cmd := standin.Git(ctx, "-C", repoRoot, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	out, err := cmd.Output()
	if err != nil {
		return nil, gitCommandError(err, "")
	}
	oid := strings.TrimSpace(string(out))
	if oid == "" {
		return nil, errors.New("git rev-parse returned an empty commit id")
	}
	return &oid, nil
}

func gitCommandError(err error, stderr string) error {
	if err == nil {
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && stderr == "" {
		stderr = string(exitErr.Stderr)
	}
	if stderr = strings.TrimSpace(stderr); stderr != "" {
		return fmt.Errorf("%w: %s", err, stderr)
	}
	return err
}

func diffstatAgainstPinnedBase(ctx context.Context, repoRoot string, baseOID *string, baseErr error, headOID *string, headErr error) (*HarvestDiffstat, error) {
	if baseErr != nil {
		return nil, fmt.Errorf("base oid unavailable: %w", baseErr)
	}
	if headErr != nil {
		return nil, fmt.Errorf("head oid unavailable: %w", headErr)
	}
	cmd := standin.Git(ctx, "-C", repoRoot, "diff", "--no-ext-diff", "--no-textconv", "--numstat", *baseOID, *headOID)
	out, err := cmd.Output()
	if err != nil {
		return nil, gitCommandError(err, "")
	}
	stat := &HarvestDiffstat{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 {
			return nil, fmt.Errorf("git diff --numstat returned malformed line %q", line)
		}
		stat.Files++
		if fields[0] != "-" {
			insertions, parseErr := strconv.Atoi(fields[0])
			if parseErr != nil {
				return nil, parseErr
			}
			stat.Insertions += insertions
		}
		if fields[1] != "-" {
			deletions, parseErr := strconv.Atoi(fields[1])
			if parseErr != nil {
				return nil, parseErr
			}
			stat.Deletions += deletions
		}
	}
	return stat, nil
}

func harvestDiffPage(ctx context.Context, repoRoot, baseOID, headOID, id string, offset, maxBytes int) (*HarvestDiffPage, error) {
	page := &HarvestDiffPage{EngagementID: id, BaseOID: baseOID, HeadOID: headOID, Offset: offset, MaxBytes: maxBytes}
	cmd := standin.Git(ctx, "-C", repoRoot, "diff", "--no-ext-diff", "--no-textconv", "--format=", "--unified=3", baseOID, headOID)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return page, err
	}
	if err := cmd.Start(); err != nil {
		return page, err
	}
	if offset > 0 {
		_, discardErr := io.CopyN(io.Discard, stdout, int64(offset))
		if discardErr == io.EOF {
			if waitErr := cmd.Wait(); waitErr != nil {
				return page, gitCommandError(waitErr, stderr.String())
			}
			return page, fmt.Errorf("offset %d is past the end of the pinned diff", offset)
		}
		if discardErr != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return page, discardErr
		}
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, int64(maxBytes)+1))
	if readErr != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return page, readErr
	}
	if len(data) > maxBytes {
		page.ContentBase64 = base64.StdEncoding.EncodeToString(data[:maxBytes])
		page.Truncated = true
		next := offset + maxBytes
		page.NextOffset = &next
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return page, nil
	}
	if err := cmd.Wait(); err != nil {
		return page, gitCommandError(err, stderr.String())
	}
	page.ContentBase64 = base64.StdEncoding.EncodeToString(data)
	return page, nil
}

func commitsAheadOfPinnedBase(ctx context.Context, repoRoot string, baseOID *string, baseErr error, headOID *string, headErr error) (*int, error) {
	if baseErr != nil {
		return nil, fmt.Errorf("base oid unavailable: %w", baseErr)
	}
	if headErr != nil {
		return nil, fmt.Errorf("head oid unavailable: %w", headErr)
	}
	cmd := standin.Git(ctx, "-C", repoRoot, "rev-list", "--count", *baseOID+".."+*headOID)
	out, err := cmd.Output()
	if err != nil {
		return nil, gitCommandError(err, "")
	}
	n, perr := strconv.Atoi(strings.TrimSpace(string(out)))
	if perr != nil {
		return nil, perr
	}
	return &n, nil
}

func isVoiceProcessLive(leaseDir string, row *registry.Row) bool {
	if row.State != registry.StateInvoking {
		return false
	}
	lease, lerr := supervisor.LoadLease(leaseDir, row.EngagementID)
	if lerr != nil || lease == nil {
		return false
	}
	host, herr := os.Hostname()
	if herr != nil {
		return false
	}
	return supervisor.Evaluate(row, lease, time.Now(), supervisor.DefaultPidProbe, host) == supervisor.StateInvoking
}

// ErrRedispatchDecided is returned by RedispatchParentHire when the old
// parent already reached a decision: `peer hire redispatch` on a decided
// parent (idle with a winner) is refused, since redispatch is stuck/
// failed-run recovery only. Checked before any registry write: a refused
// redispatch performs no mutation at all.
var ErrRedispatchDecided = errors.New("engage: redispatch: parent already decided (idle with a winner); redispatch is a stuck/failed-run recovery tool only")

// RedispatchResult is `peer hire redispatch <parent-id>`'s report.
type RedispatchResult struct {
	ParentEngagementID    string
	OldParentEngagementID string
	BeadID                string
	Voices                []HireMintVoice
}

func unresolvedVoices(registryRoot string, voiceIDs []string) ([]*registry.Row, error) {
	var unresolved []*registry.Row
	for _, id := range voiceIDs {
		v, err := registry.Load(registryRoot, id)
		if err != nil {
			return nil, fmt.Errorf("engage: redispatch: load voice %s: %w", id, err)
		}
		if v.State != registry.StateIdle {
			unresolved = append(unresolved, v)
		}
	}
	return unresolved, nil
}

// ErrRedispatchNotTerminal is returned by RedispatchParentHire when the old
// parent is not yet terminal. A parent still `invoking` may have a voice
// genuinely mid-flight; respawning its sibling now and leaving the live
// voice running would be a double-run of the same work, not a recovery.
// Checked before any registry write, same as ErrRedispatchDecided.
var ErrRedispatchNotTerminal = errors.New("engage: redispatch: parent is not terminal yet (still invoking); redispatch is a stuck/failed-run recovery tool only, run after the parent is terminal")

// RedispatchParentHire is `peer hire redispatch <parent-id>`: re-runs the
// same brief for only the voices that produced no usable result, after the
// old parent is terminal. Mints a new parent, linked via RedispatchOf (an
// immediately-prior chain, never flattened to the original), re-claims the
// same bead (KILL released it; the bead itself still exists), and spawns
// exactly one fresh voice per unresolved old voice — always a fresh
// worktree (worktree reuse is broken by branch identity: see
// unresolvedVoices and the per-voice comment below).
func RedispatchParentHire(ctx context.Context, opts HireOptions, launcher driver.Launcher, events *pevent.Writer, oldParentID string) (*RedispatchResult, error) {
	if opts.Source == nil {
		source := registry.CaptureSource(opts.RepoRoot)
		opts.Source = &source
	}
	old, err := registry.Load(opts.RegistryRoot, oldParentID)
	if err != nil {
		return nil, fmt.Errorf("engage: redispatch: load parent %s: %w", oldParentID, err)
	}
	if old.FenceBasis != fence.BasisNoInvocation {
		return nil, fmt.Errorf("engage: redispatch: %s is not a detached-hire parent (fence_basis=%s)", oldParentID, old.FenceBasis)
	}
	applyStoredLedgerMode(old, &opts)
	if e := hireauth.CheckRedispatch(ctx, opts.RegistryRoot, old); e != nil {
		return nil, e
	}
	if !old.State.Terminal() {
		return nil, fmt.Errorf("%w: %s state=%s", ErrRedispatchNotTerminal, oldParentID, old.State)
	}
	for _, id := range old.VoiceEngagementIDs {
		v, verr := registry.Load(opts.RegistryRoot, id)
		if verr != nil {
			return nil, fmt.Errorf("engage: redispatch: load voice %s: %w", id, verr)
		}
		if isVoiceProcessLive(opts.RegistryRoot, v) {
			return nil, fmt.Errorf("%w: %s: voice %s still looks process-live", ErrRedispatchNotTerminal, oldParentID, id)
		}
	}
	if old.State == registry.StateIdle && old.WinnerEngagementID != nil {
		return nil, fmt.Errorf("%w: %s reached idle with winner %s", ErrRedispatchDecided, oldParentID, *old.WinnerEngagementID)
	}
	if old.BeadID == nil {
		return nil, fmt.Errorf("engage: redispatch: %s has no bead id", oldParentID)
	}
	beadID := *old.BeadID

	unresolved, err := unresolvedVoices(opts.RegistryRoot, old.VoiceEngagementIDs)
	if err != nil {
		return nil, err
	}
	if len(unresolved) == 0 {
		return nil, fmt.Errorf("engage: redispatch: %s: every voice already idle; nothing unresolved to redispatch", oldParentID)
	}

	briefBytes, rerr := old.Brief.Read()
	if rerr != nil {
		return nil, fmt.Errorf("engage: redispatch: %s: read brief: %w", oldParentID, rerr)
	}
	redispatchOpts, err := normalizeHireOptions(opts, false)
	if err != nil {
		return nil, err
	}
	if old.BaseCommit == "" {
		return nil, fmt.Errorf("engage: redispatch: parent %s predates base_commit custody; re-hire", oldParentID)
	}
	if !fullCommitOID.MatchString(old.BaseCommit) {
		return nil, fmt.Errorf("engage: redispatch: parent %s has invalid base_commit", oldParentID)
	}
	if err := worktree.CheckCaptureGit(ctx, redispatchOpts.RepoRoot); err != nil {
		return nil, fmt.Errorf("engage: redispatch: nothing was started: %w", err)
	}
	// Redispatch is another attempt in the original family, not a new
	// comparison epoch: every sibling keeps the parent's mint-time base.
	redispatchOpts.BaseRef = old.BaseCommit
	redispatchOpts.baseBranch = old.BaseBranch
	if redispatchOpts.Role, err = recordedRole(old); err != nil {
		return nil, fmt.Errorf("engage: redispatch: %s: %w", oldParentID, err)
	}
	redispatchOpts.Seat = old.Seat
	redispatchOpts.ModelRequested = old.ModelRequested
	redispatchOpts.EffortRequested = old.EffortRequested
	redispatchOpts.Voices = len(unresolved)
	if n := len(opts.Agents); n != 0 && n != len(unresolved) {
		return nil, fmt.Errorf("engage: redispatch: %s changed while it was being read; try again", oldParentID)
	}
	if redispatchOpts, launcher, err = withAgents(redispatchOpts, launcher); err != nil {
		return nil, fmt.Errorf("engage: redispatch: %w", err)
	}
	if redispatchOpts, err = checkAgents(redispatchOpts, launcher); err != nil {
		return nil, fmt.Errorf("engage: redispatch: %w", err)
	}

	if err := opts.BeadRunner.Claim(ctx, beadID, opts.BeadActor); err != nil {
		return nil, fmt.Errorf("engage: redispatch: claim bead %s: %w", beadID, err)
	}

	redispatchOpts.ledgerOverride = old.EffectiveLedgerMode()
	if redispatchOpts.Build != nil {
		build := *redispatchOpts.Build
		build.Ledger = string(old.EffectiveLedgerMode())
		redispatchOpts.Build = &build
	}
	redispatchOpts.Brief = string(briefBytes)

	newParentID, err := idgen.NewEngagementID()
	if err != nil {
		releaseBead(ctx, opts, beadID, opts.BeadActor, fmt.Sprintf("hire: redispatch: mint parent id: %v", err))
		return nil, fmt.Errorf("engage: redispatch: mint parent engagement id: %w", err)
	}
	newDelegationID, err := idgen.NewDelegationID()
	if err != nil {
		releaseBead(ctx, opts, beadID, opts.BeadActor, fmt.Sprintf("hire: redispatch: mint delegation id: %v", err))
		return nil, fmt.Errorf("engage: redispatch: mint delegation id: %w", err)
	}
	redispatchOpts.delegationID = newDelegationID
	events.SetWriterDelegationID(newDelegationID)
	parentName := fmt.Sprintf("hire-%s-%s", strings.ReplaceAll(redispatchOpts.Seat, ",", "-"), newParentID[len(newParentID)-6:])

	parentBriefRef, err := writeSharedBrief(redispatchOpts, redispatchOpts.Brief)
	if err != nil {
		releaseBead(ctx, opts, beadID, opts.BeadActor, fmt.Sprintf("hire: redispatch: write parent brief blob: %v", err))
		return nil, fmt.Errorf("engage: redispatch: write parent brief blob: %w", err)
	}

	oldParentIDCopy := oldParentID
	beadIDCopy := beadID
	now := time.Now().UTC().Format(time.RFC3339)
	newParentRow := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            newParentID,
		DelegationID:            newDelegationID,
		Name:                    parentName,
		Verb:                    "hire",
		Source:                  redispatchOpts.Source,
		Seat:                    redispatchOpts.Seat,
		Role:                    old.Role,
		CallerEngagementID:      redispatchOpts.rules.caller.ID,
		DriverTier:              string(launcher.Tier()),
		ModelRequested:          redispatchOpts.ModelRequested,
		EffortRequested:         redispatchOpts.EffortRequested,
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Brief:                   parentBriefRef,
		BaseCommit:              redispatchOpts.BaseRef,
		BaseBranch:              redispatchOpts.baseBranch,
		BeadID:                  &beadIDCopy,
		BeadActor:               recordedBeadActor(redispatchOpts),
		Ledger:                  old.EffectiveLedgerMode(),
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisNoInvocation,
		Voices:                  len(unresolved),
		RedispatchOf:            &oldParentIDCopy,
		Turns:                   0,
		CreatedAt:               now,
	}
	if old.DelegationID != "" {
		oldDelegationIDCopy := old.DelegationID
		newParentRow.DelegationOf = &oldDelegationIDCopy
	}
	judge, err := LoadHireJudge(opts.RegistryRoot, oldParentID)
	if err == nil {
		err = saveHireJudge(opts.RegistryRoot, newParentID, HireJudge{Seat: judge.Seat, Model: judge.Model})
	}
	if err != nil {
		releaseBead(ctx, opts, beadID, opts.BeadActor, fmt.Sprintf("hire: redispatch: %v", err))
		return nil, fmt.Errorf("engage: redispatch: %w", err)
	}
	if err := registry.Create(opts.RegistryRoot, newParentRow); err != nil {
		releaseBead(ctx, opts, beadID, opts.BeadActor, fmt.Sprintf("hire: redispatch: create parent row: %v", err))
		return nil, fmt.Errorf("engage: redispatch: create parent row: %w", err)
	}

	if _, eerr := events.AppendWithParentIDs(newParentID, []string{oldParentID}, pevent.EngagementStarted, "peer", redispatchOpts.Seat, hireStartedData(redispatchOpts, map[string]interface{}{
		"verb":          "hire",
		"seat":          redispatchOpts.Seat,
		"driver_tier":   string(launcher.Tier()),
		"fence":         newParentRow.Fence,
		"brief_sha256":  parentBriefRef.SHA256,
		"redispatch_of": oldParentID,
	})); eerr != nil {
		fmt.Fprintf(opts.Stderr, "peer: warning: hire: %s started but could not be logged: %v\n", newParentID, eerr)
	}

	voiceIDs := make([]string, 0, len(unresolved))
	minted := make([]HireMintVoice, 0, len(unresolved))
	allRefused := true
	for i := range unresolved {
		voiceOpts, voiceLauncher := redispatchOpts.forAgent(i, launcher)
		prep, refused, perr := prepareHireVoice(ctx, voiceOpts, voiceLauncher, events, beadID, newParentID)
		if perr != nil {
			releaseBead(ctx, opts, beadID, opts.BeadActor,
				fmt.Sprintf("hire: redispatch parent %s: voice %d/%d failed to mint: %v", newParentID, i+1, len(unresolved), perr))
			if _, uerr := registry.Update(opts.RegistryRoot, newParentID, func(p *registry.Row) error {
				p.State = registry.StateError
				return nil
			}); uerr != nil {
				fmt.Fprintf(opts.Stderr, "peer: warning: hire: %s: could not record the failure: %v\n", newParentID, uerr)
			}
			return nil, fmt.Errorf("engage: redispatch: parent %s: voice %d/%d: %w", newParentID, i+1, len(unresolved), perr)
		}
		if refused != nil {
			voiceIDs = append(voiceIDs, refused.EngagementID)
			minted = append(minted, HireMintVoice{EngagementID: refused.EngagementID, Refused: true})
			continue
		}
		allRefused = false
		voiceIDs = append(voiceIDs, prep.row.EngagementID)
		minted = append(minted, HireMintVoice{EngagementID: prep.row.EngagementID, Refused: false})
	}

	if _, err := registry.Update(opts.RegistryRoot, newParentID, func(p *registry.Row) error {
		p.VoiceEngagementIDs = voiceIDs
		return nil
	}); err != nil {
		releaseBead(ctx, opts, beadID, opts.BeadActor, fmt.Sprintf("hire: redispatch parent %s: record voice ids: %v", newParentID, err))
		return nil, fmt.Errorf("engage: redispatch: parent %s: record voice ids: %w", newParentID, err)
	}

	if allRefused {
		if _, err := registry.Update(opts.RegistryRoot, newParentID, func(p *registry.Row) error {
			p.State = registry.StateError
			return nil
		}); err != nil {
			return nil, fmt.Errorf("engage: redispatch: parent %s: mark all-refused error: %w", newParentID, err)
		}
		releaseBead(ctx, opts, beadID, opts.BeadActor,
			fmt.Sprintf("hire: redispatch parent %s: all %d voice(s) refused before launch; nothing to run", newParentID, len(unresolved)))
		return &RedispatchResult{ParentEngagementID: newParentID, OldParentEngagementID: oldParentID, BeadID: beadID, Voices: minted}, nil
	}

	_ = opts.BeadRunner.Comment(ctx, beadID,
		fmt.Sprintf("hire: redispatch parent %s (of %s) dispatched %d voice(s): %s", newParentID, oldParentID, len(unresolved), strings.Join(voiceIDs, ", ")))

	return &RedispatchResult{
		ParentEngagementID:    newParentID,
		OldParentEngagementID: oldParentID,
		BeadID:                beadID,
		Voices:                minted,
	}, nil
}
