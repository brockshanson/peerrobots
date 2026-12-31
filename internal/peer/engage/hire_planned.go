package engage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/standin"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

// PlannedHireContext is trusted server configuration, not caller JSON or a
// restored permit. The actual canonical capability check must be supplied
// before any transport adopts this draft seam. There is deliberately no
// default check.
type PlannedHireContext struct {
	Plan                                                       askbudget.PlanRequest
	Execution                                                  registry.MCPExecution
	Voices                                                     int
	Seat, Model, ParentBeadID                                  string
	RegistryRoot, BlobRoot, EnvelopeRoot, LogDir, WorktreeRoot string
}
type PlannedHireRequest struct {
	Plan           askbudget.PlanRequest
	Service        askbudget.Service
	Policy         askbudget.Policy
	PrepareRuntime func(context.Context, PlannedHireContext) (*hireauth.Runtime, error)
	Now            func() time.Time
	afterAdmission func()
}

type MintFact string

const (
	MintUnattempted MintFact = "not_attempted"
	MintConfirmed   MintFact = "confirmed"
	MintUnknown     MintFact = "attempted_unknown"
	MintNotReserved MintFact = "not_reserved"
)

type PlannedMemberCustody struct {
	ID, Role                    string
	Worktree, Brief, Row, Event MintFact
	Workdir                     string
	FenceRefused                bool
	RowObservation              string
	ObservedState               registry.State
	BriefRef                    *registry.BriefRef
}
type PlannedMintCustody struct {
	Plan                                            askbudget.PlanRequest
	Decision                                        askbudget.PlanDecision
	Grant                                           *admissionrecord.PlanGrant
	Execution                                       registry.MCPExecution
	Reservation                                     MintFact
	BeadID                                          string
	BeadCreate, BeadClaim, BeadRelease, BeadComment MintFact
	ParentRow, ParentEvent, ParentBrief             MintFact
	ParentObservation                               string
	ParentState                                     registry.State
	Members                                         []PlannedMemberCustody
	FailureStage                                    string
	ParentBriefRef                                  *registry.BriefRef
}

// Internal custody contains native execution and immutable grant material.
// A caller must project a separately reviewed safe receipt, never marshal
// this structure.
func (PlannedMintCustody) MarshalJSON() ([]byte, error) {
	return nil, errors.New("planned mint custody requires explicit safe projection")
}

type plannedMint struct {
	c   *PlannedMintCustody
	now func() time.Time
}

var plannedEngID = regexp.MustCompile(`^eng_[0-9abcdefghjkmnpqrstvwxyz]{26}$`)
var plannedCommit = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// MintPlannedHire owns the only fresh plan reservation in this path. It never
// accepts a recovered grant as authority, and never invokes a voice or judge.
func MintPlannedHire(ctx context.Context, opts HireOptions, launcher driver.Launcher, request PlannedHireRequest) (*HireMintResult, error) {
	q := request.Plan
	q.Slots = append([]askbudget.Slot(nil), q.Slots...)
	if request.PrepareRuntime == nil || launcher == nil || opts.Voices < 1 || opts.Voices > 4 || opts.Unfenced || q.Kind != askbudget.KindHire || admissionrecord.ValidateSlots(q.ID, q.Slots) != nil {
		return nil, errors.New("engage: invalid planned hire configuration")
	}
	voices := len(q.Slots)
	if voices > 1 {
		voices--
	}
	if voices != opts.Voices {
		return nil, errors.New("engage: planned voice count mismatch")
	}
	if !plannedEngID.MatchString(q.ID) {
		return nil, errors.New("engage: invalid planned identity")
	}
	for _, slot := range q.Slots {
		if !plannedEngID.MatchString(slot.ID) {
			return nil, errors.New("engage: invalid planned member identity")
		}
	}
	if string(launcher.Seat()) != opts.Seat || (opts.ModelRequested == "" || !safePlannedString(opts.ModelRequested)) || (opts.EffortRequested != "" && !safePlannedString(opts.EffortRequested)) || (opts.ParentBeadID != "" && !bead.ValidID(opts.ParentBeadID)) {
		return nil, errors.New("engage: invalid planned agent, model, effort or parent")
	}
	// Every mutable root is explicitly server-owned; avoid ambient root defaults.
	for _, root := range []string{opts.RepoRoot, opts.WorktreeRoot, opts.ArchiveRoot, opts.RegistryRoot, opts.BlobRoot, opts.EnvelopeRoot, opts.LogDir} {
		if !filepath.IsAbs(root) || !safePlannedString(root) {
			return nil, errors.New("engage: planned roots must be explicit absolute paths")
		}
	}
	if opts.BaseRef == "" || !safePlannedString(opts.BaseRef) {
		return nil, errors.New("engage: planned base is required")
	}
	roots := []*string{&opts.WorktreeRoot, &opts.ArchiveRoot, &opts.RegistryRoot, &opts.BlobRoot, &opts.EnvelopeRoot, &opts.LogDir}
	for _, target := range roots {
		physical, err := physicalPlannedRoot(*target)
		if err != nil {
			return nil, err
		}
		if !safePlannedString(physical) {
			return nil, errors.New("engage: invalid physical planned root")
		}
		*target = physical
	}
	normalized, err := normalizeHireOptions(opts, true)
	if err != nil {
		return nil, err
	}
	opts = normalized
	if opts.rules, err = checkHireLaunch(opts, launcher); err != nil {
		return nil, fmt.Errorf("engage: hire: %w", err)
	}
	repo, err := filepath.EvalSymlinks(opts.RepoRoot)
	if err != nil {
		return nil, fmt.Errorf("engage: planned repository: %w", err)
	}
	if !safePlannedString(repo) {
		return nil, errors.New("engage: invalid physical repository")
	}
	top, err := plannedGit(ctx, repo, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	physicalTop, err := filepath.EvalSymlinks(top)
	if err != nil || physicalTop != repo {
		return nil, errors.New("engage: planned repository must be the physical Git root")
	}
	commit, err := plannedGit(ctx, repo, "rev-parse", "--verify", "--end-of-options", opts.BaseRef+"^{commit}")
	if err != nil || !plannedCommit.MatchString(commit) {
		return nil, errors.New("engage: planned base did not resolve to an immutable commit")
	}
	execution := registry.MCPExecution{RepositoryRoot: repo, BaseRef: opts.BaseRef, BaseCommit: commit, ArchiveRoot: opts.ArchiveRoot}
	trusted := PlannedHireContext{Plan: q, Execution: execution, Voices: voices, Seat: opts.Seat, Model: opts.ModelRequested, ParentBeadID: opts.ParentBeadID}
	trusted.RegistryRoot = opts.RegistryRoot
	trusted.BlobRoot = opts.BlobRoot
	trusted.EnvelopeRoot = opts.EnvelopeRoot
	trusted.LogDir = opts.LogDir
	trusted.WorktreeRoot = opts.WorktreeRoot
	trusted.Plan.Slots = append([]askbudget.Slot(nil), q.Slots...)
	runtime, err := request.PrepareRuntime(ctx, trusted)
	if err != nil {
		return nil, err
	}
	if runtime == nil || runtime.Execution() != execution {
		return nil, hireauth.Refuse("hire_authority_invalid")
	}
	cfg := runtime.Config()
	if cfg.RepositoryRoot != execution.RepositoryRoot || cfg.RegistryRoot != opts.RegistryRoot || cfg.WorktreeRoot != opts.WorktreeRoot || cfg.ArchiveRoot != opts.ArchiveRoot || cfg.BlobRoot != opts.BlobRoot || cfg.EnvelopeRoot != opts.EnvelopeRoot || cfg.LogDir != opts.LogDir {
		return nil, hireauth.Refuse("hire_authority_invalid")
	}
	if err = runtime.Recheck(ctx); err != nil {
		return nil, err
	}
	if err = runtime.CheckParent(ctx, opts.ParentBeadID); err != nil {
		return nil, err
	}
	if opts.BeadActor == "" {
		return nil, hireauth.Refuse(bead.ActorRequiredCode)
	}
	if err = worktree.CheckCaptureGit(ctx, repo); err != nil {
		return nil, hireauth.Refuse("git_unsupported")
	}
	opts.BeadRunner = runtime.Runner()
	opts.MCPConfig = &cfg

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c := &PlannedMintCustody{Plan: q, Execution: execution, Reservation: MintUnknown, BeadCreate: MintUnattempted, BeadClaim: MintUnattempted, BeadRelease: MintUnattempted, BeadComment: MintUnattempted, ParentRow: MintUnattempted, ParentEvent: MintUnattempted, ParentBrief: MintUnattempted, FailureStage: "admission"}
	for _, s := range q.Slots {
		c.Members = append(c.Members, PlannedMemberCustody{ID: s.ID, Role: s.Role, Worktree: MintUnattempted, Brief: MintUnattempted, Row: MintUnattempted, Event: MintUnattempted, RowObservation: "not_observed"})
	}
	d, err := request.Service.AdmitPlan(ctx, opts.RegistryRoot, q, request.Policy)
	c.Decision = d
	result := &HireMintResult{Planned: c}
	if err != nil {
		c.Reservation = plannedAdmissionFailure(err)
		return result, err
	}
	if !d.Admitted || d.PlanID != q.ID || !reflect.DeepEqual(d.Slots, q.Slots) || d.ChargedUnits != len(q.Slots) {
		return result, errors.New("engage: plan was not admitted")
	}
	g := admissionrecord.PlanGrant{GrantVersion: 1, PlanID: q.ID, Kind: q.Kind, AdmittedAt: d.EffectiveNow, Mode: d.Mode, Limit: d.Limit, WindowSeconds: d.WindowSeconds, CountBefore: d.CountBefore, CountAfter: d.CountAfter, CountUnit: d.CountUnit, PoolScope: d.PoolScope, ChargedUnits: len(q.Slots), Slots: append([]admissionrecord.Slot(nil), q.Slots...)}
	if admissionrecord.Validate(g) != nil {
		return result, errors.New("engage: invalid returned original plan custody")
	}
	c.Grant = &g
	c.Reservation = MintConfirmed
	if request.afterAdmission != nil {
		request.afterAdmission()
	}
	c.FailureStage = "event_writer"
	now := request.Now
	if now == nil {
		now = time.Now
	}
	opts.planned = &plannedMint{c: c, now: now}
	opts.BeadRunner = plannedLedger{Runner: opts.BeadRunner, c: c}
	opts.RepoRoot = repo
	opts.BaseRef = commit
	actual, err := MintHire(ctx, opts, launcher)
	if actual != nil {
		result = actual
		result.Planned = c
	}
	observePlannedRows(opts)
	if err == nil {
		c.FailureStage = ""
	}
	return result, err
}

func plannedAdmissionFailure(err error) MintFact {
	var admissionError *askbudget.Error
	if errors.As(err, &admissionError) && !admissionError.Uncertain {
		return MintNotReserved
	}
	return MintUnknown
}

func safePlannedString(s string) bool {
	if !utf8.ValidString(s) || len(s) > 4096 {
		return false
	}
	for _, c := range s {
		if c < 32 || c == 127 {
			return false
		}
	}
	return true
}
func plannedGit(ctx context.Context, repo string, args ...string) (string, error) {
	c := standin.Git(ctx, args...)
	c.Dir = repo
	b, err := c.Output()
	if err != nil {
		return "", fmt.Errorf("engage: planned Git validation: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}
func hireVoiceID(opts HireOptions) (string, error) {
	if opts.planned != nil {
		return opts.planned.c.Plan.Slots[opts.plannedVoice].ID, nil
	}
	return idgen.NewEngagementID()
}
func hireParentID(opts HireOptions) (string, error) {
	if opts.planned != nil {
		return opts.planned.c.Plan.ID, nil
	}
	return idgen.NewEngagementID()
}
func hireCreatedAt(opts HireOptions) string {
	if opts.planned == nil {
		return time.Now().UTC().Format(time.RFC3339)
	}
	now := opts.planned.now().UTC().Truncate(time.Second)
	admitted, _ := time.Parse(time.RFC3339, opts.planned.c.Grant.AdmittedAt)
	if now.Before(admitted) {
		now = admitted
	}
	return now.Format(time.RFC3339)
}
func (p *plannedMint) voiceIDs() []string {
	ids := make([]string, 0)
	for _, s := range p.c.Plan.Slots {
		if s.Role != "judge" {
			ids = append(ids, s.ID)
		}
	}
	return ids
}
func plannedStage(opts HireOptions, stage, id string) {
	if opts.planned == nil {
		return
	}
	c := opts.planned.c
	c.FailureStage = stage
	for i := range c.Members {
		if c.Members[i].ID != id {
			continue
		}
		switch stage {
		case "voice_worktree":
			c.Members[i].Worktree = MintUnknown
		case "voice_brief":
			c.Members[i].Brief = MintUnknown
		case "voice_event":
			c.Members[i].Event = MintUnknown
		}
	}
}

func createHireRow(opts HireOptions, row *registry.Row, parent bool) error {
	if opts.planned == nil {
		return registry.Create(opts.RegistryRoot, row)
	}
	c := opts.planned.c
	role := "voice"
	var index *int
	if parent {
		role = "parent"
	} else {
		i := opts.plannedVoice
		index = &i
	}
	if row.FenceBasis == fence.BasisRefusedCeiling {
		row.State = registry.StateError
	}
	next, err := registry.WithMCPAdmission(row, registry.MCPAdmission{Origin: "mcp_hire", RowRole: role, VoiceIndex: index, Grant: *c.Grant, Execution: c.Execution})
	if err != nil {
		c.FailureStage = role + "_row_validation"
		return err
	}
	*row = *next
	c.FailureStage = role + "_row"
	if parent {
		c.ParentRow = MintUnknown
	} else {
		c.Members[opts.plannedVoice].Row = MintUnknown
	}
	err = registry.Create(opts.RegistryRoot, row)
	if err == nil {
		if parent {
			c.ParentRow = MintConfirmed
		} else {
			c.Members[opts.plannedVoice].Row = MintConfirmed
		}
	}
	return err
}

// saveHireRefusalRow records the replacement terminal row after Create has
// deliberately unlinked an inadmissible child. It is the save-side companion
// to createHireRow: planned custody must not call a raw registry.Save and
// lose the fact that the row now exists under the original MCP admission.
func saveHireRefusalRow(opts HireOptions, row *registry.Row) error {
	if opts.planned == nil {
		return registry.Save(opts.RegistryRoot, row)
	}
	c := opts.planned.c
	c.FailureStage = "voice_refusal_row"
	c.Members[opts.plannedVoice].Row = MintUnknown
	err := registry.Save(opts.RegistryRoot, row)
	if err == nil {
		c.Members[opts.plannedVoice].Row = MintConfirmed
	}
	return err
}

func observePlannedRows(opts HireOptions) {
	c := opts.planned.c
	ids := opts.planned.voiceIDs()
	if len(ids) > 1 {
		ids = append(ids, c.Plan.ID)
	}
	for _, id := range ids {
		row, err := registry.Load(opts.RegistryRoot, id)
		observation := "unavailable"
		var state registry.State
		if err == nil {
			a, ok := registry.MCPAdmissionOf(row)
			if !ok || !reflect.DeepEqual(a.Grant, *c.Grant) || a.Execution != c.Execution {
				observation = "conflicting"
			} else {
				observation = "present"
				state = row.State
			}
		} else if errors.Is(err, os.ErrNotExist) {
			observation = "missing"
		}
		if id == c.Plan.ID && len(c.Plan.Slots) > 1 {
			c.ParentObservation = observation
			c.ParentState = state
		} else {
			for i := range c.Members {
				if c.Members[i].ID == id {
					c.Members[i].RowObservation = observation
					c.Members[i].ObservedState = state
				}
			}
		}
	}
}

type plannedLedger struct {
	bead.Runner
	c *PlannedMintCustody
}

func (p plannedLedger) Create(ctx context.Context, title, brief, parent, actor string) (string, error) {
	p.c.FailureStage = "bead_create"
	p.c.BeadCreate = MintUnknown
	id, err := p.Runner.Create(ctx, title, brief, parent, actor)
	p.c.BeadID = id
	if err == nil {
		p.c.BeadCreate = MintConfirmed
	}
	return id, err
}
func (p plannedLedger) Claim(ctx context.Context, id, actor string) error {
	p.c.FailureStage = "bead_claim"
	p.c.BeadClaim = MintUnknown
	err := p.Runner.Claim(ctx, id, actor)
	if err == nil {
		p.c.BeadClaim = MintConfirmed
	}
	return err
}
func (p plannedLedger) Release(ctx context.Context, id, actor, comment string) error {
	p.c.BeadRelease = MintUnknown
	err := p.Runner.Release(ctx, id, actor, comment)
	if err == nil {
		p.c.BeadRelease = MintConfirmed
	}
	return err
}
func (p plannedLedger) Comment(ctx context.Context, id, comment string) error {
	p.c.BeadComment = MintUnknown
	err := p.Runner.Comment(ctx, id, comment)
	if err == nil {
		p.c.BeadComment = MintConfirmed
	}
	return err
}

// Resolve existing ancestry without creating any directory. A dangling symlink
// or non-directory ancestor is invalid configuration, not a mint attempt.
func physicalPlannedRoot(path string) (string, error) {
	path = filepath.Clean(path)
	at := path
	var tail []string
	for {
		info, err := os.Lstat(at)
		if err == nil {
			resolved, e := filepath.EvalSymlinks(at)
			if e != nil {
				return "", e
			}
			if info.Mode()&os.ModeSymlink != 0 {
				info, e = os.Stat(at)
				if e != nil {
					return "", e
				}
			}
			if !info.IsDir() {
				return "", errors.New("engage: planned root has non-directory ancestry")
			}
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(at)
		if parent == at {
			return "", err
		}
		tail = append(tail, filepath.Base(at))
		at = parent
	}
}
