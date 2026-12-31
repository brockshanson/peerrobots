package engage

import (
	"context"
	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"os"
	"reflect"
	"sync/atomic"
)

type electionAttempt struct {
	parent, claimant string
	used             atomic.Bool
}

// PrepareRecoveredHireOptions is also used by CLI fronts before constructing events/drivers.
func PrepareRecoveredHireOptions(ctx context.Context, row *registry.Row, opts HireOptions) (HireOptions, error) {
	var err error
	opts, err = normalizeHireOptions(opts, false)
	if err != nil {
		return opts, err
	}
	a, ok := registry.MCPAdmissionOf(row)
	cfg := hireauth.Config{RepositoryRoot: opts.RepoRoot, RegistryRoot: opts.RegistryRoot, WorktreeRoot: opts.WorktreeRoot, ArchiveRoot: opts.ArchiveRoot, BlobRoot: opts.BlobRoot, EnvelopeRoot: opts.EnvelopeRoot, LogDir: opts.LogDir}
	if ok {
		cfg.RepositoryRoot = a.Execution.RepositoryRoot
		cfg.ArchiveRoot = a.Execution.ArchiveRoot
	}
	if opts.MCPConfig != nil {
		cfg = *opts.MCPConfig
	}
	if cfg.LogDir == pevent.DefaultLogDir {
		cfg.LogDir = stateroot.Path("events")
	}
	cfg.GeminiWorktrees = outsideTemp(cfg.WorktreeRoot, asIfNotChosen)
	b, err := hireauth.Recover(ctx, cfg, row)
	if err != nil {
		return opts, err
	}
	if b == nil {
		applyStoredLedgerMode(row, &opts)
		return opts, nil
	}
	opts.binding = b
	cfg = b.Runtime().Config()
	opts.MCPConfig = &cfg
	opts.BeadRunner = b.Runtime().Runner()
	if row.BeadActor != "" {
		opts.BeadActor = row.BeadActor
	}
	opts.RepoRoot = cfg.RepositoryRoot
	opts.ArchiveRoot = cfg.ArchiveRoot
	opts.RegistryRoot = cfg.RegistryRoot
	opts.WorktreeRoot = cfg.WorktreeRoot
	opts.BlobRoot = cfg.BlobRoot
	opts.EnvelopeRoot = cfg.EnvelopeRoot
	opts.LogDir = cfg.LogDir
	opts.BaseRef = b.Runtime().Execution().BaseCommit
	applyStoredLedgerMode(row, &opts)
	return opts, nil
}

var outsideTemp = gemini.OutsideTemp

func asIfNotChosen(name string) string {
	if name == "PEERROBOTS_DIR" {
		return ""
	}
	return os.Getenv(name)
}

func applyStoredLedgerMode(row *registry.Row, opts *HireOptions) {
	if row == nil || !row.SkipsSharedLedger() {
		return
	}
	opts.BeadRunner = bead.NoopRunner{}
	opts.BeadActor = ""
}
func checkHireAuthority(ctx context.Context, opts HireOptions, row *registry.Row) error {
	a, ok := registry.MCPAdmissionOf(row)
	_ = a
	if !ok {
		if opts.binding != nil {
			return hireauth.Refuse("hire_authority_invalid")
		}
		if row.ParentEngagementID != nil {
			p, e := registry.Load(opts.RegistryRoot, *row.ParentEngagementID)
			if e != nil {
				return hireauth.Refuse("hire_authority_invalid")
			}
			if _, m := registry.MCPAdmissionOf(p); m {
				return hireauth.Refuse("hire_authority_invalid")
			}
		}
		return nil
	}
	if opts.binding == nil {
		return hireauth.Refuse("hire_authority_invalid")
	}
	return opts.binding.Validate(ctx, row)
}
func checkStoredHireAuthority(ctx context.Context, opts HireOptions, id string) error {
	r, e := registry.Load(opts.RegistryRoot, id)
	if e != nil {
		return hireauth.Refuse("hire_authority_invalid")
	}
	return checkHireAuthority(ctx, opts, r)
}
func acquireMCPCandidates(ctx context.Context, opts HireOptions, rows []*registry.Row) ([]gate.Candidate, []*envelope.Envelope, error) {
	if len(rows) < 1 || len(rows) > 4 {
		return nil, nil, hireauth.Refuse("hire_authority_invalid")
	}
	reader := resultread.Reader{RegistryRoot: opts.RegistryRoot, BlobRoot: opts.BlobRoot, EnvelopeRoot: opts.EnvelopeRoot}
	remaining := gate.MCPJudgeMaxPromptBytes
	cs := make([]gate.Candidate, 0, len(rows))
	envs := make([]*envelope.Envelope, 0, len(rows))
	for _, r := range rows {
		if e := checkHireAuthority(ctx, opts, r); e != nil {
			return nil, nil, e
		}
		c := gate.Candidate{EngagementID: r.EngagementID, Seat: r.Seat, Status: "error"}
		env, e := reader.ReadEnvelopeAt(ctx, r.EngagementID, r.Turns)
		if e != nil {
			return nil, nil, hireauth.Refuse("hire_candidate_unavailable")
		}
		if env.EngagementID != r.EngagementID || env.Turn != r.Turns {
			return nil, nil, hireauth.Refuse("hire_authority_invalid")
		}
		c.Status = string(env.Status)
		if env.Status == envelope.StatusSuccess {
			if env.Response == nil {
				return nil, nil, hireauth.Refuse("hire_candidate_unavailable")
			}
			s, e := reader.ReadBodyLimited(ctx, resultread.Selection{ID: r.EngagementID, Turn: env.Turn}, env.Response.SHA256, remaining)
			if e != nil || !reflect.DeepEqual(safeRow(s), r) {
				return nil, nil, hireauth.Refuse("hire_candidate_unavailable")
			}
			c.Response = string(s.Body)
			remaining -= len(s.Body)
		}
		cs = append(cs, c)
		envs = append(envs, env)
	}
	if e := gate.ValidateMCPJudgeCandidates(cs); e != nil {
		return nil, nil, hireauth.Refuse("hire_candidate_unavailable")
	}
	return cs, envs, nil
}
func safeRow(s *resultread.Snapshot) *registry.Row {
	if s == nil {
		return nil
	}
	return s.Row
}

type reservedJudge struct {
	opts       HireOptions
	attempt    *electionAttempt
	mechanical gate.Judge
}

func (j *reservedJudge) Judge(ctx context.Context, cs []gate.Candidate) (int, string, error) {
	if j.attempt == nil || j.opts.binding == nil {
		return 0, "", hireauth.Refuse("hire_authority_invalid")
	}
	p, e := registry.Load(j.opts.RegistryRoot, j.attempt.parent)
	if e != nil {
		return 0, "", hireauth.Refuse("hire_authority_invalid")
	}
	if e = checkHireAuthority(ctx, j.opts, p); e != nil {
		return 0, "", e
	}
	if p.State != registry.StateInvoking || p.WinnerEngagementID != nil || p.GateClaimedBy == nil || *p.GateClaimedBy != j.attempt.claimant {
		return 0, "", hireauth.Refuse("hire_authority_invalid")
	}
	a := j.opts.binding.Admission()
	judge := false
	voices := []string{}
	for _, slot := range a.Grant.Slots {
		if slot.Role == "judge" {
			judge = true
		} else {
			voices = append(voices, slot.ID)
		}
	}
	if !judge || len(voices) != len(cs) {
		return 0, "", hireauth.Refuse("hire_authority_invalid")
	}
	for i, c := range cs {
		if voices[i] != c.EngagementID {
			return 0, "", hireauth.Refuse("hire_authority_invalid")
		}
	}
	if !j.attempt.used.CompareAndSwap(false, true) {
		return 0, "", hireauth.Refuse("hire_attempt_already_claimed")
	}
	if j.mechanical == nil {
		return 0, "", hireauth.Refuse("hire_authority_invalid")
	}
	return j.mechanical.Judge(ctx, cs)
}
