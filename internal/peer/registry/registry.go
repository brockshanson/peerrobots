// Package registry implements the engagement registry row — the durable
// record that makes launch and reconcile idempotent. The registry row is
// the idempotency mechanism: engagement_id uniqueness is enforced by an
// atomic create keyed on that id, so a second create loses the race and
// fails rather than overwriting.
package registry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/failpoint"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

// DefaultRoot is where registry rows live, one JSON file per engagement,
// named by engagement_id — filename collision IS the atomic-create
// mechanism (hard-link publication below), and the directory listing sorts
// chronologically for free because engagement_id is a ULID.
const DefaultRoot = ".peerrobots/registry"

type State string

const (
	StateMinting  State = "minting"
	StateInvoking State = "invoking"
	StateIdle     State = "idle"
	StateError    State = "error"
	StateRetired  State = "retired"
)

// Terminal classifies the stored row. Idle can precede the first invocation,
// and a worker may still be finishing its receipt after a terminal write.
func (s State) Terminal() bool {
	return s == StateIdle || s == StateError || s == StateRetired
}

// LedgerMode records whether an engagement may make shared Beads writes.
// It is durable because later lifecycle commands can run under a different
// binary build and cannot safely infer this from their own flags or process
// environment.
type LedgerMode string

const (
	LedgerSharedBeads           LedgerMode = "shared-beads"
	LedgerSkippedDevBuild       LedgerMode = "skipped-dev-build"
	LedgerSkippedInternalNoBead LedgerMode = "skipped-internal-no-bead"
)

type BriefRef struct {
	SHA256 string `json:"sha256"`
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
}

func (b BriefRef) Read() ([]byte, error) {
	data, err := fsutil.ReadLimited(b.Path, fsutil.MaxSaved)
	if err == nil && (int64(len(data)) != b.Bytes || hashutil.SHA256Hex(data) != b.SHA256) {
		err = fmt.Errorf("%s is not the request that was saved for this job", b.Path)
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Source is the caller tree evidence captured when an engagement is minted.
// Head is nil when the caller directory is not in a Git repository.
type Source struct {
	Head       *string `json:"head"`
	Dirty      bool    `json:"dirty"`
	DiffSHA256 string  `json:"diff_sha256,omitempty"`
}

// CaptureSource returns a best-effort, read-only snapshot of dir's Git tree.
// Git absence or a non-repository directory is represented by a nil Head.
func CaptureSource(dir string) Source {
	if dir == "" {
		dir = "."
	}
	git := func(args ...string) ([]byte, error) {
		cmd := worktree.CallerGit(context.Background(), dir, args...)
		cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
		return cmd.Output()
	}
	head, err := git("rev-parse", "--verify", "--end-of-options", "HEAD^{commit}")
	if err != nil {
		return Source{}
	}
	headText := strings.TrimSpace(string(head))
	if len(headText) != 40 {
		return Source{}
	}
	diff, err := git("diff", "--binary", "HEAD")
	if err != nil || len(diff) == 0 {
		return Source{Head: &headText}
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(diff))
	return Source{Head: &headText, Dirty: true, DiffSHA256: digest}
}

// Validate reports whether source is a representable caller tree snapshot.
func (s Source) Validate() error {
	if s.Head != nil && (len(*s.Head) != 40 || !hexLower(*s.Head)) {
		return fmt.Errorf("registry: source head %q is not a full commit", *s.Head)
	}
	if !s.Dirty && s.DiffSHA256 != "" {
		return fmt.Errorf("registry: clean source must not carry diff_sha256")
	}
	if s.Dirty && !hashutil.ValidSHA256Hex(s.DiffSHA256) {
		return fmt.Errorf("registry: dirty source diff_sha256 is malformed")
	}
	return nil
}

func hexLower(value string) bool {
	for _, c := range value {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

type ContinuationRef struct {
	Kind  string                     `json:"kind"`
	ID    *string                    `json:"id"`
	Scope envelope.ContinuationScope `json:"scope"`
}

func (c *ContinuationRef) Usable() bool {
	return c != nil && c.ID != nil && *c.ID != "" && !strings.HasPrefix(*c.ID, "-")
}

type PanelVoiceProvenance struct {
	EngagementID            string `json:"engagement_id,omitempty"`
	Seat                    string `json:"seat"`
	ObservedModel           string `json:"observed_model,omitempty"`
	Origin                  string `json:"origin"`
	AnswerSHA256            string `json:"answer_sha256"`
	SameFamilyAsSynthesizer *bool  `json:"same_family_as_synthesizer"`
}

type PanelSynthesis struct {
	EngagementID      string                 `json:"engagement_id,omitempty"`
	PanelEngagementID string                 `json:"panel_engagement_id"`
	Seat              string                 `json:"seat"`
	ObservedModel     string                 `json:"observed_model,omitempty"`
	Origin            string                 `json:"origin"`
	Status            string                 `json:"status"`
	Error             string                 `json:"error,omitempty"`
	Voices            []PanelVoiceProvenance `json:"voices"`
}

// RoleRecord is the role a run was started with. Text is the whole role file,
// so a later change to the file does not change the run.
type RoleRecord struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Text   string `json:"text"`
	// DefinedBy is "caller" for a role written for this launch by whoever
	// started it, and empty for one the operator keeps.
	DefinedBy string `json:"defined_by,omitempty"`
}

// Widest covers every turn. Grant stays the first turn's, because it caps what the run may pass on.
type Widest struct {
	Grant     map[string]string `json:"grant"`
	NotHeld   []string          `json:"not_held,omitempty"`
	HireReads []string          `json:"hire_reads,omitempty"`
}

// Row mirrors schemas/engagement.v1.json's required shape (the subset this
// slice needs to write and reconcile; optional promote/parentage fields are
// carried as pointers so a zero Row omits them rather than emitting nulls
// the schema does not expect).
type Row struct {
	Role         *RoleRecord       `json:"role,omitempty"`
	ReadLimit    string            `json:"read_limit,omitempty"`
	SecretsLimit string            `json:"secrets_limit,omitempty"`
	Project      *project.Place    `json:"project,omitempty"`
	WebSearch    bool              `json:"web_search,omitempty"`
	NetSites     []string          `json:"net_sites,omitempty"`
	HireReads    []string          `json:"hire_reads,omitempty"`
	Grant        map[string]string `json:"grant,omitempty"`
	Widest       *Widest           `json:"widest,omitempty"`
	// CallerEngagementID names the run whose peer started this one. It is not
	// parent_engagement_id, which binds a panel or hire voice to its plan.
	CallerEngagementID      string                     `json:"caller_engagement_id,omitempty"`
	ParentKind              string                     `json:"parent_kind,omitempty"`
	Attachments             []envelope.Attachment      `json:"attachments,omitempty"`
	Source                  *Source                    `json:"source,omitempty"`
	AskPlanGrant            *admissionrecord.PlanGrant `json:"ask_plan_grant,omitempty"`
	AskPlanRole             string                     `json:"ask_plan_role,omitempty"`
	PanelSynthesis          *PanelSynthesis            `json:"-"`
	mcpAdmission            *MCPAdmission
	mcpExtras               map[string]json.RawMessage
	newerVersion            string
	foreign                 bool
	EngagementSchemaVersion string        `json:"engagement_schema_version"`
	EngagementID            string        `json:"engagement_id"`
	Name                    string        `json:"name"`
	Verb                    string        `json:"verb"`
	Seat                    string        `json:"seat"`
	DriverTier              string        `json:"driver_tier"`
	Tenure                  string        `json:"tenure"`
	Integration             string        `json:"integration"`
	State                   State         `json:"state"`
	Brief                   BriefRef      `json:"brief"`
	Fence                   fence.Profile `json:"fence"`
	FenceBasis              fence.Basis   `json:"fence_basis"`
	// PostRunFenceDowngrade taints this engagement after an attested binary
	// changed during a provider turn. It is never a preflight claim: harvest
	// writes it only alongside a complete downgraded result fence, so a later
	// clean nudge cannot launder the earlier unmeasured work.
	PostRunFenceDowngrade *envelope.FenceDowngrade `json:"post_run_fence_downgrade,omitempty"`
	FenceRequest          fence.Request            `json:"fence_request,omitempty"`
	Continuation          *ContinuationRef         `json:"continuation,omitempty"`
	BeadID                *string                  `json:"bead_id,omitempty"`
	Workdir               *string                  `json:"workdir,omitempty"`
	// BaseCommit is the immutable commit a hire worktree was minted from.
	// It lets a detached worker retain the same comparison base after the
	// worktree's own HEAD has advanced before ResumeHire runs.
	BaseCommit string `json:"base_commit,omitempty"`
	// BaseBranch is the local branch (refs/heads/...) BaseCommit was resolved
	// from, the only ref land may advance. Empty when it named no branch.
	BaseBranch         string  `json:"base_branch,omitempty"`
	ParentEngagementID *string `json:"parent_engagement_id,omitempty"`
	Turns              int     `json:"turns"`
	ModelRequested     string  `json:"model_requested,omitempty"`
	ModelObserved      *string `json:"model_observed,omitempty"`
	// EffortRequested is the codex seat's resolved reasoning-effort override
	// (askseat.ResolveEffort), persisted so a detached worker or nudge
	// resume reconstructing this row's Launcher carries the originally
	// requested effort forward instead of silently reverting to default —
	// the same reason ModelRequested is stored rather than re-derived.
	// Empty for every seat but codex.
	EffortRequested string `json:"effort_requested,omitempty"`
	CreatedAt       string `json:"created_at"`
	// MintPID and MintHost record the process that made the first durable
	// minting row. They are optional: a row with no evidence here must
	// remain non-destructive when it has no lease.
	MintPID    *int    `json:"mint_pid,omitempty"`
	MintHost   string  `json:"mint_host,omitempty"`
	LastTurnAt *string `json:"last_turn_at,omitempty"`
	// Timing is the most recent turn whose provider was seen to start.
	Timing       *TurnTiming `json:"timing,omitempty"`
	RetiredAt    *string     `json:"retired_at,omitempty"`
	RetireReason *string     `json:"retire_reason,omitempty"`

	// HarvestedAt is the RFC3339 UTC instant at which a human acknowledged
	// this row — both "I took the result" and "I saw the failure",
	// deliberately one concept and field rather than two verbs that would
	// drift apart.
	//
	// It is a nullable timestamp rather than a sixth State because the
	// five states describe what the ENGAGEMENT did, and an acknowledgement
	// is something a HUMAN did. Folding it into the enum would make
	// "finished successfully" and "finished successfully and somebody
	// looked" mutually exclusive values of one field, which is wrong: they
	// are independent facts, and the second is about the reader.
	//
	// INVARIANT, enforced by the only writer (cmd/peer/ack_cmd.go) and
	// relied on by status.deriveDisposition: this is set ONLY on a terminal
	// row (idle/error/retired). A run still in flight has no result to take
	// and no failure to have seen, and acking one would hide live work —
	// the single way this feature could lose the thing it exists to
	// surface. Nothing here can enforce that (Row is a struct), which is
	// why the precondition lives in the verb and is pinned by a test.
	HarvestedAt *string `json:"harvested_at,omitempty"`

	// Voices, VoiceEngagementIDs, GateClaimedBy, GateClaimedAt,
	// WinnerEngagementID, and GateSource are additive and optional, so
	// every 3.1.0 row still validates unchanged. They are meaningful only
	// on a PARENT row minted for a detached `--voices N>1` hire
	// (fence_basis: no_invocation) — see fence.BasisNoInvocation's doc
	// comment.
	Voices             int      `json:"voices,omitempty"`
	VoiceEngagementIDs []string `json:"voice_engagement_ids,omitempty"`
	// GateClaimedBy is the claim marker: the last voice to observe every
	// sibling terminal writes its own engagement id here, under the
	// registry lock, in the SAME short Update that checks nobody claimed
	// first. It is never re-checked after that write — the gate, archive,
	// and follow-on work run with no lock held.
	GateClaimedBy *string `json:"gate_claimed_by,omitempty"`
	GateClaimedAt *string `json:"gate_claimed_at,omitempty"`
	// WinnerEngagementID and GateSource are written once, by the claimant,
	// when the parent goes idle.
	WinnerEngagementID *string `json:"winner_engagement_id,omitempty"`
	GateSource         *string `json:"gate_source,omitempty"`

	// RedispatchOf is, on a PARENT row minted by `peer hire redispatch`,
	// the engagement id of the IMMEDIATELY PRIOR parent this one
	// redispatched from — a CHAIN, not flattened to the original: cheaper
	// to write, and harvest can walk the chain for full lineage when asked
	// rather than baking "find the true original" into the mint path for
	// no consumer that needs it yet. Additive and optional: absence means
	// "not a redispatch."
	RedispatchOf *string `json:"redispatch_of,omitempty"`

	// DelegationID is the dlg_ handle for the delegation this engagement
	// belongs to: every ask or hire mints one, shared by its parent row
	// (if any) and every voice minted under it — one dlg_, N eng_. A row
	// written before this field existed carries "", the same shape
	// omitempty gives an empty string, so an old row and an unharvested
	// dlg_-less row are indistinguishable, which is correct: neither has
	// one.
	DelegationID string `json:"delegation_id,omitempty"`
	// DelegationOf names, in the same chain-not-flattened shape as
	// RedispatchOf above, the delegation_id of the immediately prior
	// delegation a resume or redispatch AFTER that delegation ended
	// superseded. Nil means this delegation was not minted to replace an
	// ended one.
	DelegationOf *string `json:"delegation_of,omitempty"`
	// BeadActor is the launcher-supplied tracker identity this hire's bead
	// writes carry; later kill/redispatch/finish writes reuse it.
	BeadActor string `json:"bead_actor,omitempty"`
	// Ledger records whether this engagement owns a shared Beads row or is a
	// local-only hire. Lifecycle commands must obey this stored mode rather
	// than a later caller's --dev-build flag or PEER_HIRE_NO_BEAD setting.
	Ledger LedgerMode `json:"ledger,omitempty"`
}

// EffectiveLedgerMode treats rows from before ledger provenance was added as
// shared-ledger rows. That conservative default prevents a later dev flag
// from orphaning their real bead. The synthetic id preserves compatibility
// with local-only rows written by the first dev-build implementation.
func (r *Row) EffectiveLedgerMode() LedgerMode {
	if r == nil || r.Ledger == "" {
		if r != nil && r.BeadID != nil && *r.BeadID == "noop-bead" {
			return LedgerSkippedInternalNoBead
		}
		return LedgerSharedBeads
	}
	return r.Ledger
}

// SkipsSharedLedger reports whether lifecycle work for this engagement must
// remain local-only.
func (r *Row) SkipsSharedLedger() bool {
	switch r.EffectiveLedgerMode() {
	case LedgerSkippedDevBuild, LedgerSkippedInternalNoBead:
		return true
	default:
		return false
	}
}

// SchemaVersion is the engagement_schema_version this package writes.
//
// 2.0.0: MAJOR bump for the new required `fence_basis` field — see
// envelope.Version's doc comment for the parallel reasoning.
//
// 3.0.0: MAJOR bump, same migration as envelope.Version 3.0.0 — see its
// doc comment.
//
// 3.1.0: MINOR bump for the new OPTIONAL `harvested_at` field. Minor is
// the honest number: the field is additive and nullable, every 3.0.0 row
// validates unchanged against 3.1.0, and a reader that has never heard of
// the field sees exactly what it saw before — an unharvested row and a
// row written by an older binary are the same shape, which is correct,
// because neither has been acknowledged.
//
// 3.2.0: MINOR bump for six additive optional fields (voices,
// voice_engagement_ids, gate_claimed_by, gate_claimed_at,
// winner_engagement_id, gate_source) and one new fence_basis enum value
// (no_invocation) that no archived row carries — every 3.1.0 row validates
// unchanged.
//
// 3.3.0: MINOR bump for one additive optional field, redispatch_of — see
// its own doc comment on Row. Every 3.2.0 row validates unchanged.
//
// 3.4.0: MINOR bump for the additive optional MintPID and MintHost
// provenance fields. Old rows decode unchanged; without this pair,
// lease-less mint recovery intentionally remains non-destructive.
//
// 3.5.0: MINOR bump for two additive optional fields, delegation_id and
// delegation_of. Every 3.4.0 row validates unchanged; a row with no
// delegation_id is simply one minted before dlg_ existed, resolved by
// eng_ as it always was.
//
// 3.6.0: MINOR bump for the additive optional bead_actor, the launcher-supplied tracker identity a hire's bead writes carried; every 3.5.0 row validates unchanged.
//
// 3.7.0: MINOR bump for the additive optional source snapshot: the caller's
// Git head, dirty flag, and dirty diff digest where applicable.
//
// 3.8.0: MINOR bump for the additive optional ledger mode. A lifecycle
// command consults this durable launch fact before deciding whether it may
// write Beads.
//
// 3.9.0: MINOR bump for the additive optional base_commit. Detached hires
// retain their mint-time comparison commit rather than deriving a later lane
// HEAD when their worker resumes.
//
// 3.10.0: MINOR bump for the additive optional post_run_fence_downgrade.
// It preserves binary-identity drift across terminal state and resume.
//
// 3.11.0: MINOR bump for the additive optional base_branch.
//
// 3.12.0: MINOR bump for the additive optional role record.
//
// 3.13.0 adds optional timestamps for the latest observed turn.
// 3.14.0 adds the grant, caller_engagement_id, role.defined_by and agent-judge.
// An older row moves to this version once it holds one of these fields. v1.0.1
// reads a newer row, but takes unknown fields in its own version for damage.
const SchemaVersion = "3.14.0"

// ErrExists is returned by Create when the engagement_id already has a row —
// the atomic-create-keyed-on-engagement_id guarantee is the uniqueness
// authority.
var ErrExists = errors.New("registry: engagement already exists")

// ErrParentMissing is returned by Create when row.ParentEngagementID names an
// id with no row on disk: a reference to an id with no row is refused. The
// child row that failed this validation is unlinked before this error
// returns — see Create's doc comment for why the row briefly existed on
// disk at all.
var ErrParentMissing = errors.New("registry: parent engagement has no row")

// ErrParentUnreadable is returned by Create when row.ParentEngagementID names
// a parent row that could not be read or decoded. Admissibility was not
// established, and the child was rolled back for that reason — this is NOT a
// claim that the parent is absent.
var ErrParentUnreadable = errors.New("registry: parent engagement could not be read")

// ErrParentNotSpawnable is returned by Create when the parent row exists but
// its State is not StateInvoking or StateIdle. The child row is unlinked
// before this error returns.
type ErrParentNotSpawnable struct {
	ParentEngagementID string
	ParentState        State
}

func (e *ErrParentNotSpawnable) Error() string {
	return fmt.Sprintf("registry: parent %s is not spawnable (state=%s, need invoking or idle)", e.ParentEngagementID, e.ParentState)
}

func spawnable(s State) bool {
	return s == StateInvoking || s == StateIdle
}

func rowPath(root, engagementID string) string {
	return filepath.Join(root, engagementID+".json")
}

func lockPath(root, engagementID string) string {
	return filepath.Join(root, engagementID+".lock")
}

var tmpNonce int64

// tmpPath returns a per-writer temporary path for path. It MUST keep the
// literal ".tmp" substring — status/query.go:206 filters engagement
// listings on exactly that substring. A "cleaner" name would silently
// surface temp files as engagements.
func tmpPath(path string) string {
	n := atomic.AddInt64(&tmpNonce, 1)
	return fmt.Sprintf("%s.tmp.%d.%d", path, os.Getpid(), n)
}

const staleLockAfter = 60 * time.Second

const (
	lockRetryAttempts = 10
	lockRetryDelay    = 50 * time.Millisecond
)

// ErrLocked is returned by Update when a contending writer holds
// <id>.lock, it is not yet stale, and lockRetryAttempts is exhausted.
var ErrLocked = errors.New("registry: engagement is locked by another writer")

var errOldLock = errors.New("registry: the lock is older than any save should take")

func acquireLock(root, engagementID string) (func(), error) {
	return acquireLockAttempts(root, engagementID, lockRetryAttempts)
}

func acquireLockAttempts(root, engagementID string, attempts int) (func(), error) {
	return acquireLockContext(context.Background(), root, engagementID, attempts)
}
func acquireLockContext(ctx context.Context, root, engagementID string, attempts int) (func(), error) {
	if err := stateroot.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("registry: mkdir %s: %w", root, err)
	}
	return acquireLockPath(ctx, lockPath(root, engagementID), attempts, pathLockOps)
}

func acquireLockPath(ctx context.Context, path string, attempts int, ops registryLockOps) (func(), error) {
	token := newLockToken()
	var retryErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f, err := ops.openFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			if _, err := fmt.Fprintf(f, "%s\n", token); err != nil {
				_ = f.Close()
				_ = ops.remove(path)
				return nil, fmt.Errorf("registry: lock %s: write token: %w", path, err)
			}
			_, _ = ops.hold(f)
			acquired := time.Now()
			return func() {
				_ = f.Close()
				releaseLockWith(path, token, acquired, ops)
			}, nil
		}
		exists := errors.Is(err, os.ErrExist)
		retryOpen := !exists && lockfile.RetryExclusiveOpen(err)
		if !exists && !retryOpen {
			return nil, fmt.Errorf("registry: lock %s: %w", path, err)
		}
		if retryOpen {
			retryErr = err
		} else if ops.staleTakeover {
			retryErr = nil
			info, err := ops.stat(path)
			if err != nil {
				switch {
				case lockfile.RetryLockObservation(err):
					retryErr = fmt.Errorf("stat: %w", err)
				case errors.Is(err, os.ErrNotExist):
					continue
				default:
					return nil, fmt.Errorf("registry: lock %s: stat: %w", path, err)
				}
			} else {
				broke, err := breakStaleLockInfoWith(path, info, ops)
				if err != nil {
					return nil, err
				}
				if broke {
					continue
				}
			}
		} else {
			retryErr = nil
			// Only writers perform canonical stale takeover. No reader rename/link fallback.
			info, err := ops.stat(path)
			if err == nil && time.Since(info.ModTime()) > staleLockAfter {
				return nil, errOldLock
			}
			if err != nil {
				switch {
				case lockfile.RetryLockObservation(err):
					retryErr = fmt.Errorf("stat: %w", err)
				case errors.Is(err, os.ErrNotExist):
					continue
				default:
					return nil, err
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(lockRetryDelay):
		}
	}
	if retryErr != nil {
		return nil, fmt.Errorf("registry: lock %s: %w", path, retryErr)
	}
	return nil, fmt.Errorf("%w: %s", ErrLocked, path)
}

func newLockToken() string {
	return fmt.Sprintf("%d.%d", os.Getpid(), atomic.AddInt64(&tmpNonce, 1))
}

func releaseLock(path, token string, acquired time.Time) {
	releaseLockWith(path, token, acquired, pathLockOps)
}
func releaseLockWith(path, token string, acquired time.Time, ops registryLockOps) {
	held := time.Since(acquired)
	data, err := ops.readFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "registry: lock %s already gone at release (held %s, threshold %s): a contender broke it as stale while this writer was still inside its critical section\n", path, held.Round(time.Millisecond), staleLockAfter)
			return
		}
		fmt.Fprintf(os.Stderr, "registry: lock %s unreadable at release, not removing: %v\n", path, err)
		return
	}
	if string(bytes.TrimSpace(data)) != token {
		fmt.Fprintf(os.Stderr, "registry: lock %s no longer ours at release (held %s, threshold %s): a contender broke it as stale and re-acquired; leaving its lock in place\n", path, held.Round(time.Millisecond), staleLockAfter)
		return
	}
	if held > staleLockAfter {
		fmt.Fprintf(os.Stderr, "registry: lock %s held %s, past the %s stale threshold: an older version of peer was free to break it\n", path, held.Round(time.Second), staleLockAfter)
	}
	_ = ops.remove(path)
}

var beforeStaleRenameHook func()

func breakStaleLock(path string) (bool, error) {
	return breakStaleLockWith(path, pathLockOps)
}
func breakStaleLockWith(path string, ops registryLockOps) (bool, error) {
	info, err := ops.stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		return false, fmt.Errorf("registry: lock %s: stat: %w", path, err)
	}
	return breakStaleLockInfoWith(path, info, ops)
}

// writerAlive reports whether the process that made an old lock still runs. A
// slow writer keeps its lock, because it would save over a second one's change.
// Older versions of peer don't hold their locks, so theirs still end by age.
func writerAlive(path string, info os.FileInfo, ops registryLockOps) bool {
	if !info.Mode().IsRegular() {
		return false
	}
	f, err := fsutil.OpenShared(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if current, err := f.Stat(); err != nil || !os.SameFile(info, current) {
		return true
	}
	free, err := ops.hold(f)
	return err == nil && !free
}

func breakStaleLockInfoWith(path string, info os.FileInfo, ops registryLockOps) (bool, error) {
	age := time.Since(info.ModTime())
	if age <= staleLockAfter || writerAlive(path, info, ops) {
		return false, nil
	}
	if beforeStaleRenameHook != nil {
		beforeStaleRenameHook()
	}
	tomb := fmt.Sprintf("%s.stale.%d.%d", path, os.Getpid(), atomic.AddInt64(&tmpNonce, 1))
	if err := ops.rename(path, tomb); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		return false, fmt.Errorf("registry: lock %s: break stale: %w", path, err)
	}
	moved, err := ops.stat(tomb)
	if err != nil {
		return false, fmt.Errorf("registry: lock %s: stat tombstone %s: %w", path, tomb, err)
	}
	if movedAge := time.Since(moved.ModTime()); movedAge <= staleLockAfter {
		// We displaced a live lock that replaced the stale one between
		// our stat and our rename. Put it back.
		if linkErr := ops.link(tomb, path); linkErr != nil {
			fmt.Fprintf(os.Stderr, "registry: stale-break of %s displaced a live lock (age %s) and could not restore it: %v; that holder no longer has exclusivity\n", path, movedAge.Round(time.Millisecond), linkErr)
		}
		_ = ops.remove(tomb)
		return false, nil
	}
	fmt.Fprintf(os.Stderr, "registry: breaking stale lock %s (held %s, threshold %s)\n", path, age.Round(time.Second), staleLockAfter)
	_ = ops.remove(tomb)
	return true, nil
}

func scavengeStaleTemp(root, engagementID string) error {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", root, err)
	}
	prefix := engagementID + ".json.tmp."
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		path := filepath.Join(root, entry.Name())
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("stat %s: %w", path, err)
		}
		age := time.Since(info.ModTime())
		if age <= staleLockAfter {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", path, err)
		}
		fmt.Fprintf(os.Stderr, "registry: removing stale temporary row %s (age %s, threshold %s)\n", path, age.Round(time.Second), staleLockAfter)
	}
	return nil
}

var afterLoadHook func()

var beforeCreatePublishHook func()

func defaultWriteCreateFile(f *os.File, data []byte) error {
	n, err := f.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

var writeCreateFile = defaultWriteCreateFile

var removeCreateTemp = os.Remove

var syncCreateDir = syncRegistryDir

func syncRegistryDir(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func supportedDirSyncError(err error) error {
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP) {
		return nil
	}
	return err
}

func rollback(path string, cause error) error {
	if rmErr := os.Remove(path); rmErr != nil {
		return errors.Join(cause, fmt.Errorf("registry: ROLLBACK FAILED, child row remains at %s: %w", path, rmErr))
	}
	if syncErr := supportedDirSyncError(syncRegistryDir(filepath.Dir(path))); syncErr != nil {
		return errors.Join(cause, fmt.Errorf("registry: ROLLBACK FAILED, child row removal at %s is not durable: %w", path, syncErr))
	}
	return cause
}

// Create atomically creates the row file for row.EngagementID, then — when
// row.ParentEngagementID is set — validates the parent and unlinks (deletes)
// the child row if that validation fails. This is the
// CREATE-THEN-VALIDATE-THEN-UNLINK protocol:
//
//  1. Write and sync a uniquely named temporary row, then hard-link it to the
//     final name. This wins the engagement_id (or fails with ErrExists)
//     without exposing a partial row.
//  2. THEN, only if a parent is named, read the parent row and check it
//     exists and its State is spawnable (invoking or idle).
//  3. If either check fails, unlink (os.Remove) the child row just created
//     and return a typed error (ErrParentMissing / ErrParentUnreadable /
//     ErrParentNotSpawnable). No row is left on disk for a child whose parent
//     precondition failed — and if the unlink itself fails, that failure is
//     joined into the returned error rather than discarded, because the
//     residue is a minting row that would otherwise be relaunched.
//
// This is strictly stronger than check-then-create, not merely the same
// race relocated. A naive "read the parent, then create the child" has an
// unrecoverable window: between the read and the create, nothing on disk
// says a child is being minted, so a concurrent parent-terminator (retire,
// reaper) cannot see it and has no reason to wait. It writes `retired` (or
// `error`), the create then proceeds anyway, and the result is a live child
// under a dead parent that nobody refused — exactly the TOCTOU
// scripts/spawn-teammate.sh:117-129 is built to avoid. CREATE-THEN-VALIDATE
// inverts the order so the child row IS ON DISK during the window between
// create and validate: a concurrent parent-terminator can observe it (it is
// a real file, in the registry, holding this ParentEngagementID) and — if
// the reaper or `peer retire` is taught to check for non-terminal children
// before writing `retired` — refuse to terminate the parent out from under
// it, or at worst the validate step here catches the now-terminal parent
// and unlinks the child before any provider call was ever made. Either way
// there is no silent window: the failure is either prevented (parent sees
// the child and waits) or caught and rolled back (child never launches).
// The two protocols look like the same race from a distance; the
// difference is entirely in which state the filesystem is willing to show
// a concurrent observer during the gap.
//
// What this does NOT roll back: a parent that goes terminal AFTER this
// function returns nil. Termination never cascades — an already-admitted
// child stays live under a since-terminated parent, reported as the
// orphan-live class, not killed. Only a parent that is ALREADY terminal (or
// missing) at THIS validation moment is a rollback condition.
func Create(root string, row *Row) error {
	if row == nil {
		return ErrStorageInvalid
	}
	if row.EngagementID == "" {
		return fmt.Errorf("registry: row has no engagement_id")
	}
	stampMintOrigin(row)
	release, err := acquireLockAttempts(root, row.EngagementID, 100)
	if err != nil {
		return err
	}
	defer release()
	if err := stateroot.MkdirAll(root, 0o755); err != nil {
		return fmt.Errorf("registry: mkdir %s: %w", root, err)
	}
	if err := scavengeStaleTemp(root, row.EngagementID); err != nil {
		return fmt.Errorf("registry: scavenge temporary row %s: %w", row.EngagementID, err)
	}
	data, err := EncodeStoredRow(row)
	if err != nil {
		return fmt.Errorf("registry: marshal: %w", err)
	}
	path := rowPath(root, row.EngagementID)
	tmp := tmpPath(path)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("registry: create temporary row %s: %w", tmp, err)
	}
	tmpExists := true
	defer func() {
		if tmpExists {
			_ = os.Remove(tmp)
		}
	}()
	failpoint.Hit(failpoint.RegistryCreateAfterOpen)
	if err := writeCreateFile(f, data); err != nil {
		_ = f.Close()
		return fmt.Errorf("registry: write %s: %w", tmp, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("registry: sync %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("registry: close %s: %w", tmp, err)
	}
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		if err := markOwn(root, row.EngagementID, asLoaded(row, data)); err != nil {
			return err
		}
	}
	if beforeCreatePublishHook != nil {
		beforeCreatePublishHook()
	}
	if err := os.Link(tmp, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return ErrExists
		}
		return fmt.Errorf("registry: publish %s: %w", path, err)
	}
	if err := removeCreateTemp(tmp); err == nil || errors.Is(err, fs.ErrNotExist) {
		tmpExists = false
	}
	if err := supportedDirSyncError(syncCreateDir(root)); err != nil {
		return rollback(path, fmt.Errorf("registry: sync directory %s after publishing %s: %w", root, path, err))
	}

	if row.ParentEngagementID == nil {
		return nil
	}

	parent, err := Load(root, *row.ParentEngagementID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return rollback(path, ErrParentMissing)
		}
		return rollback(path, fmt.Errorf("%w: %v", ErrParentUnreadable, err))
	}
	if !spawnable(parent.State) {
		return rollback(path, &ErrParentNotSpawnable{ParentEngagementID: *row.ParentEngagementID, ParentState: parent.State})
	}
	return nil
}

func stampMintOrigin(row *Row) {
	if row.State != StateMinting {
		return
	}
	if row.MintPID == nil {
		pid := os.Getpid()
		row.MintPID = &pid
	}
	if row.MintHost == "" {
		if host, err := os.Hostname(); err == nil && host != "" {
			row.MintHost = host
		}
	}
}

// Load reads the row for engagementID. It refuses a row that a later peer
// or someone else saved, so a command that changes a job stops before it does anything.
func Load(root, engagementID string) (*Row, error) {
	row, err := loadRow(root, engagementID, DecodeStoredRow)
	if err != nil {
		return nil, err
	}
	if err := row.RefuseChange(); err != nil {
		return nil, fmt.Errorf("registry: %s: %w", engagementID, err)
	}
	return row, nil
}

// LoadForReading is Load for a command that only shows the job.
func LoadForReading(root, engagementID string) (*Row, error) {
	return loadRow(root, engagementID, DecodeStoredRowForReading)
}

func loadRow(root, engagementID string, decode func([]byte) (*Row, error)) (*Row, error) {
	data, err := fsutil.ReadFile(rowPath(root, engagementID))
	if err != nil {
		return nil, fmt.Errorf("registry: read %s: %w", engagementID, err)
	}
	row, err := decode(data)
	if err != nil {
		return nil, fmt.Errorf("registry: unmarshal %s: %w", engagementID, err)
	}
	if (row.mcpAdmission != nil || row.AskPlanGrant != nil) && row.EngagementID != engagementID {
		return nil, ErrStorageImmutable
	}
	row.foreign = !isOwn(root, engagementID, row)
	return row, nil
}

func DecodeForReading(root, id string, data []byte) (*Row, error) {
	row, err := DecodeStoredRowForReading(data)
	if err == nil {
		row.foreign = !isOwn(root, id, row)
	}
	return row, err
}

// IsRowFileName reports whether name can identify a registry row. Registry
// directories also contain lease sidecars and atomic-write temporary files.
func IsRowFileName(name string) bool {
	return strings.HasSuffix(name, ".json") && !strings.HasSuffix(name, ".lease.json") && !strings.HasSuffix(name, PanelSynthesisSuffix) && !strings.Contains(name, ".tmp")
}

// FindByDelegationID lists, in sorted order, the engagement_ids of every
// row directly under root whose delegation_id equals id. The directory
// filter (skip dirs, non-.json names, .lease.json, any ".tmp" name)
// mirrors status/query.go's listEngagementIDs: a registry row's filename
// IS its engagement_id, so a lock or temp file surfacing here would
// misreport one. Call sites use this to resolve a dlg_ CLI/MCP argument
// (cmd/peer's delegation resolver); a row that fails to load is skipped,
// not fatal to the scan.
func FindByDelegationID(root, id string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("registry: find delegation %s: %w", id, err)
	}
	var matches []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !IsRowFileName(name) {
			continue
		}
		row, err := LoadForReading(root, strings.TrimSuffix(name, ".json"))
		if err != nil || row.DelegationID != id {
			continue
		}
		matches = append(matches, row.EngagementID)
	}
	sort.Strings(matches)
	return matches, nil
}

// FindByShortID lists, in sorted order, the engagement_ids ending in the
// six-character suffix that peer status prints. It reads file names only, so
// an unreadable row still resolves and the caller reports why it cannot load.
func FindByShortID(root, short string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("registry: find %s: %w", short, err)
	}
	var matches []string
	for _, e := range entries {
		id := strings.TrimSuffix(e.Name(), ".json")
		if e.IsDir() || !IsRowFileName(e.Name()) || !strings.HasPrefix(id, "eng_") || len(id) != 30 {
			continue
		}
		if strings.HasSuffix(id, short) {
			matches = append(matches, id)
		}
	}
	sort.Strings(matches)
	return matches, nil
}

// Save atomically replaces a whole row under the same per-ID exclusion as
// Create and Update. The lock covers kind/provenance checks and the final
// replacement, preventing a racing writer from downgrading MCP custody.
// Save replaces the caller's whole snapshot, so a stale snapshot can
// overwrite newer mutable fields — use Update for read-modify-write deltas.
func Save(root string, row *Row) error {
	if row == nil {
		return ErrStorageInvalid
	}
	release, err := acquireLockAttempts(root, row.EngagementID, 100)
	if err != nil {
		return err
	}
	defer release()
	if err := scavengeStaleTemp(root, row.EngagementID); err != nil {
		return fmt.Errorf("registry: scavenge temporary row %s: %w", row.EngagementID, err)
	}
	return replaceStoredRow(root, row.EngagementID, row, "registry:", nil, nil)
}

func replaceStoredRow(root, engagementID string, row *Row, operation string, afterWrite, afterRename func()) error {
	if err := checkStoredReplacement(root, engagementID, row); err != nil {
		return err
	}
	row.raiseVersion()
	data, err := EncodeStoredRow(row)
	if err != nil {
		return fmt.Errorf("%s marshal: %w", operation, err)
	}
	if err := claim(root, engagementID, asLoaded(row, data)); err != nil {
		return err
	}
	path := rowPath(root, engagementID)
	tmp := tmpPath(path)
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("%s write %s: %w", operation, tmp, err)
	}
	if afterWrite != nil {
		afterWrite()
	}
	if err := fsutil.RenameReplace(tmp, path); err != nil {
		return fmt.Errorf("%s rename %s -> %s: %w", operation, tmp, path, err)
	}
	if afterRename != nil {
		afterRename()
	}
	return nil
}

// Update applies mutate to the CURRENT on-disk row for engagementID under
// an exclusive cross-process lock: acquire <id>.lock, Load fresh, run
// mutate against that fresh row, marshal, write to a per-writer tmp,
// rename, release. The caller never supplies a Row — only a delta — so
// there is nothing for a concurrent writer's change to be clobbered by:
// the row Update writes back is always the one it just read inside its
// own lock.
//
// The read happens INSIDE the lock, so nothing can change the on-disk row
// between Update's Load and its write. It does not, by itself, protect a
// row against a caller that still writes via Save while Update holds the
// lock for a DIFFERENT engagement_id — locking is per-id — nor against a
// caller that writes via Save for the SAME id without going through Update
// at all: the lock is advisory, honored only by callers that use it. A
// caller that still writes via Save for an id Update also touches is
// unprotected, and so is anything racing it.
//
// If mutate returns an error, Update returns that error UNWRAPPED (not
// folded into a "registry: ..." fmt.Errorf) and writes nothing — callers
// (e.g. engage.Promote's ErrNotBounded / ErrNoContinuation family) compare
// mutate's sentinel errors with == today, not errors.Is, and unwrapping
// preserves that identity rather than forcing every caller to switch
// comparison styles.
func Update(root, engagementID string, mutate func(*Row) error) (*Row, error) {
	release, err := acquireLock(root, engagementID)
	if err != nil {
		return nil, fmt.Errorf("registry: update %s: %w", engagementID, err)
	}
	defer release()
	failpoint.Hit(failpoint.RegistryUpdateAfterLock)
	if err := scavengeStaleTemp(root, engagementID); err != nil {
		return nil, fmt.Errorf("registry: update %s: scavenge temporary row: %w", engagementID, err)
	}

	row, err := Load(root, engagementID)
	if err != nil {
		return nil, fmt.Errorf("registry: update %s: %w", engagementID, err)
	}

	if afterLoadHook != nil {
		afterLoadHook()
	}

	original := cloneStorageIdentity(row)
	if err := mutate(row); err != nil {
		return nil, err
	}

	if !sameStorageAdmission(original, row) {
		return nil, ErrStorageImmutable
	}
	operation := fmt.Sprintf("registry: update %s:", engagementID)
	afterWrite := func() { failpoint.Hit(failpoint.RegistryUpdateAfterTempWrite) }
	afterRename := func() { failpoint.Hit(failpoint.RegistryUpdateAfterRename) }
	if err := replaceStoredRow(root, engagementID, row, operation, afterWrite, afterRename); err != nil {
		return nil, err
	}
	return row, nil
}

func (r *Row) raiseVersion() {
	if r.Timing != nil || r.Grant != nil || r.CallerEngagementID != "" || (r.Role != nil && r.Role.DefinedBy != "") || (r.GateSource != nil && *r.GateSource == "agent-judge") {
		r.EngagementSchemaVersion = SchemaVersion
	}
}

// PlannedVoiceIDs preserves admission order, including reservations with no
// child row, without reading the brief or any answer blob.
func (parent *Row) PlannedVoiceIDs() ([]string, map[string]string) {
	roles := map[string]string{}
	if parent.AskPlanGrant == nil || parent.ParentEngagementID != nil {
		return append([]string(nil), parent.VoiceEngagementIDs...), roles
	}
	ids := make([]string, 0, len(parent.AskPlanGrant.Slots)+len(parent.VoiceEngagementIDs))
	present := make(map[string]bool, cap(ids))
	for _, requested := range parent.AskPlanGrant.Slots {
		roles[requested.ID] = requested.Role
		ids = append(ids, requested.ID)
		present[requested.ID] = true
	}
	for _, id := range parent.VoiceEngagementIDs {
		if !present[id] {
			ids = append(ids, id)
			present[id] = true
		}
	}
	return ids, roles
}
