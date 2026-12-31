package engage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

const DefaultHireJudge = "claude"

const hireJudgeTextLimit = 2000

// HireJudge says who compares a hire's attempts and what came of it. It has
// its own file because a judge's prose stays out of registry rows.
type HireJudge struct {
	Seat      string `json:"seat"`
	Model     string `json:"model,omitempty"`
	Read      string `json:"read,omitempty"`
	Reasoning string `json:"reasoning,omitempty"`
	Error     string `json:"error,omitempty"`
}

func hireJudgePath(registryRoot, parentID string) string {
	return filepath.Join(filepath.Dir(filepath.Clean(registryRoot)), "hire-judge", parentID+".json")
}

// LoadHireJudge returns the default judge for a family that saved none.
func LoadHireJudge(registryRoot, parentID string) (*HireJudge, error) {
	data, err := fsutil.ReadFile(hireJudgePath(registryRoot, parentID))
	if errors.Is(err, os.ErrNotExist) {
		return &HireJudge{Seat: DefaultHireJudge}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the saved judge: %w", err)
	}
	var j HireJudge
	if err := json.Unmarshal(data, &j); err != nil || j.Seat == "" {
		return nil, fmt.Errorf("the saved judge in %s is damaged", hireJudgePath(registryRoot, parentID))
	}
	return &j, nil
}

func saveHireJudge(registryRoot, parentID string, j HireJudge) error {
	path := hireJudgePath(registryRoot, parentID)
	if err := stateroot.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("save the judge: %w", err)
	}
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	if err := fsutil.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("save the judge: %w", err)
	}
	return nil
}

func recordVerdict(opts HireOptions, parentID string, decision gate.Decision, cause error) {
	j, err := LoadHireJudge(opts.RegistryRoot, parentID)
	if err == nil {
		j.Read, j.Reasoning, j.Error = decision.Read, clip(decision.Reasoning), ""
		if cause != nil {
			j.Error = clip(cause.Error())
		}
		err = saveHireJudge(opts.RegistryRoot, parentID, *j)
	}
	if err != nil {
		fmt.Fprintf(opts.Stderr, "peer: warning: hire: %s: %v\n", parentID, err)
	}
}

func finishedCount(candidates []gate.Candidate) int {
	n := 0
	for _, c := range candidates {
		if c.Status == string(envelope.StatusSuccess) {
			n++
		}
	}
	return n
}

func clip(text string) string {
	if runes := []rune(text); len(runes) > hireJudgeTextLimit {
		return string(runes[:hireJudgeTextLimit]) + "..."
	}
	return text
}

func attachChanges(ctx context.Context, opts HireOptions, parent *registry.Row, voices []*registry.Row, candidates []gate.Candidate) {
	brief, err := parent.Brief.Read()
	if err != nil {
		fmt.Fprintf(opts.Stderr, "peer: warning: hire: the judge won't see the brief: %v\n", err)
	}
	for i, v := range voices {
		if candidates[i].Status != string(envelope.StatusSuccess) {
			continue
		}
		candidates[i].Brief = string(brief)
		diff, cut, err := attemptDiff(ctx, opts, parent, v)
		if err != nil {
			fmt.Fprintf(opts.Stderr, "peer: warning: hire: the judge won't see the changes of %s: %v\n", v.EngagementID, err)
			continue
		}
		candidates[i].Changes, candidates[i].ChangesRead, candidates[i].ChangesCut = string(diff), true, cut
	}
}

func attemptDiff(ctx context.Context, opts HireOptions, parent, voice *registry.Row) ([]byte, bool, error) {
	if !fullCommitOID.MatchString(parent.BaseCommit) {
		return nil, false, errors.New("the hire recorded no base commit")
	}
	tip, err := gitCommitOID(ctx, opts.RepoRoot, "refs/heads/"+worktree.BranchName(voice.Seat, voice.EngagementID))
	if err != nil {
		return nil, false, err
	}
	return readDiff(ctx, opts.RepoRoot, parent.BaseCommit, *tip, gate.MaxChangesBytes)
}

// LoadParentHire rebuilds the outcome of an ended family from its records.
func LoadParentHire(opts HireOptions, parentID string) (*HireResult, error) {
	opts, err := normalizeHireOptions(opts, false)
	if err != nil {
		return nil, err
	}
	parent, voices, err := ResolveHireFamily(opts.RegistryRoot, parentID)
	if err != nil {
		return nil, err
	}
	if parent == nil || !parent.State.Terminal() {
		return nil, fmt.Errorf("engage: hire: %s hasn't ended", parentID)
	}
	judge, err := LoadHireJudge(opts.RegistryRoot, parent.EngagementID)
	if err != nil {
		return nil, err
	}
	result := &HireResult{ParentID: parent.EngagementID, DelegationID: parent.DelegationID, ArchivedLosers: map[string]*reaper.ArchiveLoserResult{}}
	if parent.BeadID != nil {
		result.BeadID = *parent.BeadID
	}
	candidates, envs, finished := make([]gate.Candidate, len(voices)), make([]*envelope.Envelope, len(voices)), false
	for i, v := range voices {
		candidates[i], envs[i] = loadVoiceCandidate(opts.EnvelopeRoot, opts.BlobRoot, v)
		succeeded := candidates[i].Status == string(envelope.StatusSuccess)
		finished = finished || succeeded
		voice := &HireVoice{EngagementID: v.EngagementID, BranchName: worktree.BranchName(v.Seat, v.EngagementID), Row: v, Envelope: envs[i], Failed: !succeeded}
		voice.Refused = envs[i] != nil && envs[i].Status == envelope.StatusRefused
		if resultread.CaptureFailed(envs[i]) {
			voice.CaptureError = errors.New(envs[i].Error.Message)
		}
		if v.Workdir != nil {
			voice.Workdir = *v.Workdir
		}
		result.Voices = append(result.Voices, voice)
		if v.State == registry.StateRetired {
			if archive, ok := savedArchive(opts, v.EngagementID); ok {
				result.ArchivedLosers[v.EngagementID] = &reaper.ArchiveLoserResult{Bundle: archive}
			}
		}
		if parent.WinnerEngagementID != nil && *parent.WinnerEngagementID == v.EngagementID {
			result.GateDecision = &gate.Decision{WinnerIndex: i, Reasoning: judge.Reasoning, Read: judge.Read}
			if parent.GateSource != nil {
				result.GateDecision.Source = *parent.GateSource
			}
		}
	}
	if result.GateDecision == nil && finished {
		cause := judge.Error
		if cause == "" {
			cause = "the hire was stopped before a winner was picked"
		}
		return result, fmt.Errorf("engage: hire: gate: %w", noWinner(candidates, envs, errors.New(cause)))
	}
	return result, nil
}

func savedArchive(opts HireOptions, id string) (worktree.Archive, bool) {
	root := opts.ArchiveRoot
	if !filepath.IsAbs(root) {
		root = filepath.Join(opts.RepoRoot, root)
	}
	tars, err := filepath.Glob(filepath.Join(root, id+"-*.tar.gz"))
	if err != nil || len(tars) == 0 {
		return worktree.Archive{}, false
	}
	archive := worktree.Archive{TarPath: tars[len(tars)-1]}
	bundle := strings.TrimSuffix(archive.TarPath, ".tar.gz") + ".bundle"
	if _, err := os.Stat(bundle); err == nil {
		archive.BundlePath = bundle
	}
	return archive, true
}
