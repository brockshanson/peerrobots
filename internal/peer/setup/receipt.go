package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

// ReceiptVersion is the receipt artifact's own schema version
// (schemas/setup-receipt.v1.json), independent of the peer release
// version for the same reason PlanVersion is.
const ReceiptVersion = "1.0.0"

var restrictReceiptACL = restrictReceiptToOwner

// ReceiptRelPath is where a receipt lives, relative to the user's home
// directory.
//
// HOME-anchored, not workspace-anchored, and that is the whole point. The
// peer RUNTIME keeps its state under a workspace `.peerrobots/` (registry,
// envelopes, worktrees) because an engagement belongs to a project. A
// receipt describes what is installed into ~/.claude, ~/.codex, and the
// host MCP registration — machine facts that are the same no matter which
// checkout you are standing in. Writing one per workspace would produce N
// disagreeing answers to a question that has one.
const ReceiptRelPath = ".peerrobots/setup-receipt.json"

// Method is how a receipt entry's state was established. It is the
// "provenance" half of the mise-lockfile shape: a receipt records HOW a
// capability was verified, not merely that it was.
//
// The distinction is load-bearing rather than decorative. MethodPresence
// and MethodFunctional can both yield StatePresent, and an operator
// reading a receipt has to be able to tell "we saw a file" from "we called
// it and it answered" — that gap is exactly what OpenClaw's real-call
// capability testing exists to close.
type Method string

const (
	// MethodPresence — a path exists. The weakest claim, and honest about
	// it: it cannot distinguish a working install from a broken one.
	MethodPresence Method = "presence"

	// MethodChecksum — file content was hashed and recorded. Stronger
	// than presence because it detects drift on the next run, but still
	// says nothing about whether the thing works.
	MethodChecksum Method = "checksum"

	// MethodDocument — a bridge capability document was parsed and
	// validated against the contract floor. Structural proof.
	MethodDocument Method = "document"

	// MethodFunctional — the component was actually invoked and its
	// answer inspected. The only method that can produce
	// StateUnauthorized or StateUnhealthy, and the only one that proves
	// the capability rather than its footprint.
	MethodFunctional Method = "functional"

	// MethodNotVerified — nothing established this entry's state. A
	// manual step nobody performed, or a capability verify was not asked
	// to check. Explicit rather than absent, for State.Unknown's reason.
	MethodNotVerified Method = "not-verified"
)

// Valid reports whether m is a defined method, so a receipt written by
// another version is checked rather than trusted.
func (m Method) Valid() bool {
	switch m {
	case MethodPresence, MethodChecksum, MethodDocument, MethodFunctional, MethodNotVerified:
		return true
	}
	return false
}

// ProvesFunction reports whether m established that the capability WORKS,
// as opposed to that it is present. Used to refuse to record
// unauthorized/unhealthy against a method that could not have observed
// them.
func (m Method) ProvesFunction() bool { return m == MethodFunctional }

// Outcome is what apply did to one step. Distinct from State: State is the
// world's condition, Outcome is this run's action. A step can end
// OutcomeUnchanged with StatePresent (nothing to do, all well) or
// OutcomeSkippedManual with StateAbsent (we did not act, and it is still
// missing) — collapsing them would lose which of those an operator has to
// go do something about.
type Outcome string

const (
	OutcomeApplied       Outcome = "applied"
	OutcomeUnchanged     Outcome = "unchanged"
	OutcomeSkippedManual Outcome = "skipped-manual"
	OutcomeUnavailable   Outcome = "unavailable"
	OutcomeFailed        Outcome = "failed"
	OutcomeRolledBack    Outcome = "rolled-back"
)

// Valid reports whether o is a defined outcome.
func (o Outcome) Valid() bool {
	switch o {
	case OutcomeApplied, OutcomeUnchanged, OutcomeSkippedManual,
		OutcomeUnavailable, OutcomeFailed, OutcomeRolledBack:
		return true
	}
	return false
}

// Changed reports whether this outcome mutated the machine. Used by the
// idempotence assertion: a second apply of the same plan must produce zero
// Changed outcomes.
func (o Outcome) Changed() bool { return o == OutcomeApplied }

// Target is one file a step wrote or verified, with its checksum. This is
// the "checksum" half of the mise-lockfile shape: a receipt that recorded
// only paths could not tell a later run that the file had been edited
// underneath it.
type Target struct {
	Path string `json:"path"`
	// SHA256 is over the file's bytes. Empty when the target did not
	// exist at receipt time, which is recorded rather than omitted so
	// "we looked and it was gone" survives into the artifact.
	SHA256 string `json:"sha256,omitempty"`
	Bytes  int64  `json:"bytes"`
	// Missing distinguishes an empty SHA256 that means "absent" from one
	// that means "not hashed". Same discipline as StateUnknown.
	Missing bool `json:"missing,omitempty"`
}

// Provenance records how one entry's state was established.
type Provenance struct {
	Method Method `json:"method"`
	// Detail is a human sentence: what was checked and what came back.
	Detail string `json:"detail,omitempty"`
	At     string `json:"at"`
	// Command is the argv of a functional probe, recorded so the check is
	// reproducible by hand. NEVER contains credential material: probes
	// are version and capability queries against binaries the operator
	// installed, and the acceptance criterion "no credential material is
	// copied" is enforced here by construction — this field is built from
	// a fixed argv, never from an environment or config value.
	Command []string `json:"command,omitempty"`
	// ExitCode is the probe's exit status. A pointer because 0 is
	// meaningful and "no probe ran" must not read as success.
	ExitCode *int `json:"exit_code,omitempty"`
	// Evidence is a bounded excerpt of what the probe returned. Bounded
	// because a receipt is a record, not a log, and unbounded provider
	// output in a committed-adjacent artifact is the exposure shape this
	// bound exists to close off.
	Evidence string `json:"evidence,omitempty"`
}

// EvidenceLimit bounds Provenance.Evidence. Chosen to hold a version
// banner or a short refusal message — enough to recognize what happened,
// not enough to become a transcript.
const EvidenceLimit = 512

func boundEvidence(s string) string {
	if len(s) <= EvidenceLimit {
		return s
	}
	return s[:EvidenceLimit] + "… (truncated)"
}

// Entry is one capability's line in the receipt.
type Entry struct {
	Capability Capability `json:"capability"`
	// StepID ties this entry back to the plan step that produced it, or
	// is empty for an entry verify added without a plan step.
	StepID  string  `json:"step_id,omitempty"`
	Host    string  `json:"host,omitempty"`
	State   State   `json:"state"`
	Outcome Outcome `json:"outcome"`
	// Reversed records that this entry's change was undone during this
	// run, which is how a rollback stays visible in the artifact rather
	// than being erased by the restore it performed.
	Reversed   bool       `json:"reversed,omitempty"`
	Targets    []Target   `json:"targets,omitempty"`
	Provenance Provenance `json:"provenance"`
	Message    string     `json:"message,omitempty"`
}

// Receipt is the artifact apply and verify both write. Like Plan it is
// digest-sealed, for a narrower reason: a receipt is evidence, and
// evidence that can be edited without detection is not evidence.
type Receipt struct {
	SetupReceiptVersion string  `json:"setup_receipt_version"`
	CreatedBy           Creator `json:"created_by"`
	CreatedAt           string  `json:"created_at"`

	// Verb is "apply" or "verify" — which half wrote this. A verify
	// receipt carries functional provenance an apply receipt cannot.
	Verb string `json:"verb"`

	// PlanDigest ties a receipt to the exact artifact that produced it.
	// This is what makes "what did I install" answerable rather than
	// inferable.
	PlanDigest string `json:"plan_digest,omitempty"`
	Preset     Preset `json:"preset,omitempty"`

	Entries []Entry `json:"entries"`

	// Drift is non-empty when apply found the machine had moved since the
	// plan was frozen. Carried in the receipt rather than only printed,
	// because the fact that a plan was applied over a changed world is
	// exactly the thing a later investigation needs.
	Drift []Drift `json:"drift,omitempty"`

	Digest string `json:"digest"`
}

// Drift is one difference between the world a plan was computed against
// and the world apply found.
type Drift struct {
	Field    string `json:"field"`
	Planned  string `json:"planned"`
	Observed string `json:"observed"`
}

func (r Receipt) canonicalBytes() ([]byte, error) {
	c := r
	c.Digest = ""
	return json.Marshal(c)
}

// Freeze computes and sets the receipt's digest.
func (r *Receipt) Freeze() error {
	raw, err := r.canonicalBytes()
	if err != nil {
		return fmt.Errorf("setup: cannot canonicalize receipt: %w", err)
	}
	r.Digest = hashutil.SHA256Hex(raw)
	return nil
}

// ErrReceiptTampered is returned when a receipt's digest does not match
// its content.
var ErrReceiptTampered = errors.New("setup: receipt digest does not match receipt content")

// ErrReceiptVersion is returned for a receipt artifact this build does not
// understand.
var ErrReceiptVersion = errors.New("setup: unsupported receipt artifact version")

// VerifyDigest recomputes and compares.
func (r Receipt) VerifyDigest() error {
	if r.SetupReceiptVersion != ReceiptVersion {
		return fmt.Errorf("%w: artifact is %q, this build understands %q", ErrReceiptVersion, r.SetupReceiptVersion, ReceiptVersion)
	}
	raw, err := r.canonicalBytes()
	if err != nil {
		return fmt.Errorf("setup: cannot canonicalize receipt: %w", err)
	}
	if got := hashutil.SHA256Hex(raw); got != r.Digest {
		return fmt.Errorf("%w: recomputed %s, artifact claims %s", ErrReceiptTampered, got, r.Digest)
	}
	return nil
}

// LoadReceipt parses and verifies a receipt artifact. As with LoadPlan,
// every disk read goes through here so no path trusts an unchecked
// artifact.
func LoadReceipt(raw []byte) (Receipt, error) {
	var r Receipt
	if err := json.Unmarshal(raw, &r); err != nil {
		return Receipt{}, fmt.Errorf("setup: receipt artifact is not valid JSON: %w", err)
	}
	if err := r.VerifyDigest(); err != nil {
		return Receipt{}, err
	}
	return r, nil
}

// ReadReceipt loads the receipt at path. A missing file is reported as
// os.ErrNotExist unwrapped, so a caller can tell "never installed" from
// "installed and the record is corrupt" — two facts a single error string
// would merge.
func ReadReceipt(path string) (Receipt, error) {
	raw, err := fsutil.ReadFile(path)
	if err != nil {
		return Receipt{}, err
	}
	return LoadReceipt(raw)
}

// DefaultReceiptPath resolves ReceiptRelPath against the environment's
// home directory.
func DefaultReceiptPath(env Env) (string, error) {
	env = env.withDefaults()
	home, err := env.HomeDir()
	if err != nil {
		return "", fmt.Errorf("setup: cannot resolve home directory: %w", err)
	}
	return filepath.Join(home, ReceiptRelPath), nil
}

// WriteReceipt writes a receipt atomically, creating its directory.
// Same staging discipline as WritePlanFile: a half-written receipt that still
// parses is the failure a digest cannot catch, because the digest would be
// absent rather than wrong.
func WriteReceipt(path string, r Receipt) error {
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	dir := filepath.Dir(path)
	if err := stateroot.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("setup: create receipt dir %s: %w", dir, err)
	}
	return writeOwnerOnly(path, "receipt", raw)
}

func newReceipt(env Env, verb string, pl *Plan) Receipt {
	env = env.withDefaults()
	r := Receipt{
		SetupReceiptVersion: ReceiptVersion,
		CreatedBy:           creator(),
		CreatedAt:           env.Now().UTC().Format(time.RFC3339),
		Verb:                verb,
	}
	if pl != nil {
		r.PlanDigest = pl.Digest
		r.Preset = pl.Preset
	}
	return r
}

func hashTarget(path string) Target {
	t := Target{Path: path}
	info, err := os.Stat(path)
	if err != nil {
		t.Missing = true
		return t
	}
	if info.IsDir() {
		sum, n, err := hashTree(path)
		if err != nil {
			t.Missing = false
			return t
		}
		t.SHA256 = sum
		t.Bytes = n
		return t
	}
	raw, err := fsutil.ReadFile(path)
	if err != nil {
		t.Missing = true
		return t
	}
	t.SHA256 = hashutil.SHA256Hex(raw)
	t.Bytes = int64(len(raw))
	return t
}

func hashTree(root string) (string, int64, error) {
	type ent struct {
		rel  string
		sum  string
		size int64
	}
	var ents []ent
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		raw, rerr := fsutil.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		ents = append(ents, ent{rel: filepath.ToSlash(rel), sum: hashutil.SHA256Hex(raw), size: int64(len(raw))})
		return nil
	})
	if err != nil {
		return "", 0, err
	}
	sort.Slice(ents, func(i, j int) bool { return ents[i].rel < ents[j].rel })

	var buf []byte
	var total int64
	for _, e := range ents {
		buf = append(buf, e.rel...)
		buf = append(buf, ' ')
		buf = append(buf, e.sum...)
		buf = append(buf, '\n')
		total += e.size
	}
	return hashutil.SHA256Hex(buf), total, nil
}

// ReceiptHealthy reports whether every entry in r describes a capability
// that works here.
//
// StateUnauthorized counts as NOT healthy, deliberately. It is never
// peer's fault — the arrival spec is explicit that provider
// authentication is someone else's to perform — but a script gating on
// this is asking "can I use this capability", and the answer when a host
// refuses for credential reasons is no. Whose fault it is belongs in the
// message, not in the exit code.
//
// StateUnknown also counts as not healthy: "nobody looked" must never be
// readable as "fine", which is the same reason StateUnknown exists at all.
func ReceiptHealthy(r Receipt) bool {
	for _, e := range r.Entries {
		switch e.State {
		case StatePresent:
			continue
		default:
			return false
		}
	}
	return true
}

func marshalReceipt(r Receipt) ([]byte, error) {
	return json.MarshalIndent(r, "", "  ")
}
