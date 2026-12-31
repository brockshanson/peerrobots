// Package hireauth binds the existing hire capability to MCP custody; it grants no admission.
package hireauth

import (
	"bytes"
	"context"
	"errors"
	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/buildinfo"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/standin"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

type Refusal struct{ Code string }

func (e *Refusal) Error() string { return e.Code }
func IsRefusal(err error) bool   { var e *Refusal; return errors.As(err, &e) }
func Refuse(code string) error   { return &Refusal{Code: code} }

type Dependencies struct {
	CleanRelease func() bool
	LookPath     func(string) (string, error)
	Runner       func(string, string) (bead.Runner, error)
}
type Config struct {
	RepositoryRoot, RegistryRoot, WorktreeRoot, ArchiveRoot, BlobRoot, EnvelopeRoot, LogDir string
	GeminiWorktrees                                                                         string
	Dependencies                                                                            *Dependencies
}
type Runtime struct {
	cfg        Config
	execution  registry.MCPExecution
	runner     bead.Runner
	executable string
}
type Binding struct {
	runtime   *Runtime
	admission registry.MCPAdmission
	family    map[string]registry.MCPAdmission
	beadID    string
}

func deps(c Config) Dependencies {
	d := Dependencies{CleanRelease: buildinfo.CleanRelease, LookPath: standin.Find, Runner: bead.NewBoundCLIRunner}
	if c.Dependencies != nil {
		if c.Dependencies.CleanRelease != nil {
			d.CleanRelease = c.Dependencies.CleanRelease
		}
		if c.Dependencies.LookPath != nil {
			d.LookPath = c.Dependencies.LookPath
		}
		if c.Dependencies.Runner != nil {
			d.Runner = c.Dependencies.Runner
		}
	}
	return d
}

// CheckLedgerCapability is the one release/build/ledger predicate. CLI owns its no-bead bypass.
func CheckLedgerCapability(ctx context.Context, clean bool, executable string) error {
	if ctx.Err() != nil {
		return Refuse("hire_capability_unavailable")
	}
	if !clean {
		return Refuse("hire_release_unavailable")
	}
	if !filepath.IsAbs(executable) {
		return Refuse("hire_ledger_unavailable")
	}
	if _, e := exec.LookPath(executable); e != nil {
		return Refuse("hire_ledger_unavailable")
	}
	st, e := os.Stat(executable)
	if e != nil || !st.Mode().IsRegular() {
		return Refuse("hire_capability_unavailable")
	}
	return nil
}
func physical(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", Refuse("hire_authority_invalid")
	}
	path = filepath.Clean(path)
	var suffix []string
	cur := path
	for {
		r, e := filepath.EvalSymlinks(cur)
		if e == nil {
			st, err := os.Stat(r)
			if err != nil || !st.IsDir() {
				return "", Refuse("hire_authority_invalid")
			}
			for i := len(suffix) - 1; i >= 0; i-- {
				r = filepath.Join(r, suffix[i])
			}
			return r, nil
		}
		if st, le := os.Lstat(cur); le == nil && st.Mode()&os.ModeSymlink != 0 {
			return "", Refuse("hire_authority_invalid")
		}
		if !os.IsNotExist(e) || filepath.Dir(cur) == cur {
			return "", Refuse("hire_authority_invalid")
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = filepath.Dir(cur)
	}
}

// Physical is the path resolution Prepare canonicalizes authority roots with:
// symlinks resolved through the nearest existing ancestor, so a root that
// does not exist yet still compares equal to its later physical form.
func Physical(path string) (string, error) { return physical(path) }

func canonical(c Config) (Config, error) {
	for _, p := range []*string{&c.RepositoryRoot, &c.RegistryRoot, &c.WorktreeRoot, &c.ArchiveRoot, &c.BlobRoot, &c.EnvelopeRoot, &c.LogDir} {
		v, e := physical(*p)
		if e != nil {
			return Config{}, e
		}
		*p = v
	}
	if c.GeminiWorktrees != "" {
		v, e := physical(c.GeminiWorktrees)
		if e != nil {
			return Config{}, e
		}
		c.GeminiWorktrees = v
	}
	return c, nil
}
func Prepare(ctx context.Context, c Config, x registry.MCPExecution) (*Runtime, error) {
	c, e := canonical(c)
	if e != nil {
		return nil, e
	}
	if c.RepositoryRoot != x.RepositoryRoot || c.ArchiveRoot != x.ArchiveRoot || x.BaseRef == "" || len(x.BaseCommit) < 40 {
		return nil, Refuse("hire_authority_invalid")
	}
	d := deps(c)
	exe, e := localLedgerExecutable(ctx, c)
	if e != nil {
		return nil, e
	}
	b, e := readOnlyGit(ctx, c.RepositoryRoot, "rev-parse", "--show-toplevel")
	if e != nil {
		return nil, e
	}
	root, e := physical(strings.TrimSpace(string(b)))
	if e != nil || root != c.RepositoryRoot {
		return nil, Refuse("hire_authority_invalid")
	}
	if _, e = readOnlyGit(ctx, c.RepositoryRoot, "cat-file", "-e", x.BaseCommit+"^{commit}"); e != nil {
		return nil, e
	}

	runner, e := d.Runner(exe, c.RepositoryRoot)
	if e != nil || runner == nil {
		return nil, Refuse("hire_capability_unavailable")
	}
	return &Runtime{c, x, runner, exe}, nil
}
func (r *Runtime) Config() Config {
	if r == nil {
		return Config{}
	}
	return r.cfg
}
func (r *Runtime) Execution() registry.MCPExecution {
	if r == nil {
		return registry.MCPExecution{}
	}
	return r.execution
}
func (r *Runtime) Runner() bead.Runner {
	if r == nil {
		return nil
	}
	return r.runner
}
func (r *Runtime) Recheck(ctx context.Context) error {
	if r == nil {
		return Refuse("hire_authority_invalid")
	}
	c, e := canonical(r.cfg)
	if e != nil || c.RepositoryRoot != r.cfg.RepositoryRoot || c.RegistryRoot != r.cfg.RegistryRoot || c.WorktreeRoot != r.cfg.WorktreeRoot || c.GeminiWorktrees != r.cfg.GeminiWorktrees || c.ArchiveRoot != r.cfg.ArchiveRoot || c.BlobRoot != r.cfg.BlobRoot || c.EnvelopeRoot != r.cfg.EnvelopeRoot || c.LogDir != r.cfg.LogDir {
		return Refuse("hire_authority_invalid")
	}
	return CheckLedgerCapability(ctx, deps(c).CleanRelease(), r.executable)
}

// CheckStart is the start-capability preflight: what a hire needs after
// admission that can be checked, read-only, before it. A
// failure here is a refusal with zero units charged; before it existed, a
// repo with no beads ledger was admitted, charged a unit, and then failed
// opaquely. Prepare has already pinned the repository and base commit.
func (r *Runtime) CheckStart(ctx context.Context) error {
	if err := r.Recheck(ctx); err != nil {
		return err
	}
	if !nearestDirWritable(r.cfg.WorktreeRoot) {
		return Refuse("hire_worktree_root_unavailable")
	}
	prober, ok := r.runner.(bead.LedgerProber)
	if !ok {
		return Refuse("hire_ledger_unavailable")
	}
	if err := prober.ProbeLedger(ctx); err != nil {
		var untrusted *bead.UntrustedError
		if errors.As(err, &untrusted) {
			return Refuse("hire_beads_untrusted")
		}
		return Refuse("hire_ledger_unavailable")
	}
	return nil
}

func nearestDirWritable(root string) bool {
	for cur := filepath.Clean(root); ; cur = filepath.Dir(cur) {
		if st, err := os.Stat(cur); err == nil {
			return st.IsDir() && stateroot.DirWritable(cur)
		} else if !os.IsNotExist(err) || filepath.Dir(cur) == cur {
			return false
		}
	}
}

// CheckParent runs only for an explicitly supplied parent, before admission.
func (r *Runtime) CheckParent(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}
	if !bead.ValidID(id) {
		return Refuse("hire_parent_unavailable")
	}
	if err := r.Recheck(ctx); err != nil {
		return err
	}
	reader, ok := r.runner.(bead.ParentReader)
	if !ok || reader.CheckParent(ctx, id) != nil {
		return Refuse("hire_parent_unavailable")
	}
	return nil
}
func (b *Binding) Runtime() *Runtime {
	if b == nil {
		return nil
	}
	return b.runtime
}
func (b *Binding) Admission() registry.MCPAdmission {
	if b == nil {
		return registry.MCPAdmission{}
	}
	a := b.admission
	a.Grant.Slots = append([]admissionrecord.Slot(nil), a.Grant.Slots...)
	if a.VoiceIndex != nil {
		i := *a.VoiceIndex
		a.VoiceIndex = &i
	}
	return a
}
func (b *Binding) Validate(ctx context.Context, row *registry.Row) error {
	if b == nil || row == nil {
		return Refuse("hire_authority_invalid")
	}
	if e := b.runtime.Recheck(ctx); e != nil {
		return e
	}
	a, ok := registry.MCPAdmissionOf(row)
	expected, member := b.family[row.EngagementID]
	if !ok || !member || !reflect.DeepEqual(a, expected) || row.Verb != "hire" || row.BeadID == nil || !bead.ValidID(*row.BeadID) || *row.BeadID != b.beadID {
		return Refuse("hire_authority_invalid")
	}
	if row.Workdir != nil {
		p, e := physical(*row.Workdir)
		moved := b.runtime.cfg.GeminiWorktrees
		if e != nil || !Within(b.runtime.cfg.WorktreeRoot, p) && !(row.Seat == "gemini" && moved != "" && Within(moved, p)) {
			return Refuse("hire_authority_invalid")
		}
	}
	return nil
}
func Within(root, path string) bool {
	rel, e := filepath.Rel(root, path)
	return e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "."
}
func Recover(ctx context.Context, c Config, row *registry.Row) (*Binding, error) {
	if row == nil {
		return nil, Refuse("hire_authority_invalid")
	}
	a, ok := registry.MCPAdmissionOf(row)
	if !ok {
		if row.ParentEngagementID != nil {
			if !resultread.ValidID(*row.ParentEngagementID) {
				return nil, Refuse("hire_authority_invalid")
			}
			parent, e := registry.Load(c.RegistryRoot, *row.ParentEngagementID)
			if e != nil {
				return nil, Refuse("hire_authority_invalid")
			}
			if _, yes := registry.MCPAdmissionOf(parent); yes {
				return nil, Refuse("hire_authority_invalid")
			}
		}
		// Supported codec writes cannot strip origin. Healthy retained evidence still detects identity collision.
		// Lookup errors alone never gate an all-plain CLI family; erased origin plus corrupt quota history
		// requires arbitrary unsupported record rewriting and lies outside this trusted-state guarantee.
		for _, id := range row.VoiceEngagementIDs {
			if !resultread.ValidID(id) {
				return nil, Refuse("hire_authority_invalid")
			}
			child, e := registry.Load(c.RegistryRoot, id)
			if e != nil || child.EngagementID != id {
				return nil, Refuse("hire_authority_invalid")
			}
			if _, mcp := registry.MCPAdmissionOf(child); mcp {
				return nil, Refuse("hire_authority_invalid")
			}
		}
		s := askbudget.Service{}
		if rec, e := s.Lookup(ctx, c.RegistryRoot, row.EngagementID); e == nil && rec != nil && rec.Ticket.Kind == askbudget.KindHire {
			return nil, Refuse("hire_authority_invalid")
		}
		if rec, e := s.LookupPlan(ctx, c.RegistryRoot, row.EngagementID); e == nil && rec != nil {
			return nil, Refuse("hire_authority_invalid")
		}
		return nil, nil
	}
	if a.Origin != "mcp_hire" || admissionrecord.Validate(a.Grant) != nil {
		return nil, Refuse("hire_authority_invalid")
	}
	r, e := Prepare(ctx, c, a.Execution)
	if e != nil {
		return nil, e
	}
	b := &Binding{runtime: r, admission: a, family: map[string]registry.MCPAdmission{}}
	if row.BeadID == nil {
		return nil, Refuse("hire_authority_invalid")
	}
	b.beadID = *row.BeadID
	var parent *registry.Row
	if len(a.Grant.Slots) > 1 {
		parent, e = (resultread.Reader{RegistryRoot: c.RegistryRoot}).SecureRow(a.Grant.PlanID)
		if e != nil || parent.RefuseChange() != nil {
			return nil, Refuse("hire_authority_invalid")
		}
		pa, yes := registry.MCPAdmissionOf(parent)
		if !yes || pa.RowRole != "parent" || !reflect.DeepEqual(pa.Grant, a.Grant) || pa.Execution != a.Execution {
			return nil, Refuse("hire_authority_invalid")
		}
		b.family[parent.EngagementID] = pa
	}
	var voices []string
	for _, slot := range a.Grant.Slots {
		if slot.Role == "judge" {
			continue
		}
		v, e := (resultread.Reader{RegistryRoot: c.RegistryRoot}).SecureRow(slot.ID)
		if e != nil || v.RefuseChange() != nil {
			return nil, Refuse("hire_authority_invalid")
		}
		va, yes := registry.MCPAdmissionOf(v)
		if !yes || va.RowRole != "voice" || !reflect.DeepEqual(va.Grant, a.Grant) || va.Execution != a.Execution {
			return nil, Refuse("hire_authority_invalid")
		}
		b.family[slot.ID] = va
		voices = append(voices, slot.ID)
		if e = b.Validate(ctx, v); e != nil {
			return nil, e
		}
	}
	if parent != nil {
		if !reflect.DeepEqual(parent.VoiceEngagementIDs, voices) {
			return nil, Refuse("hire_authority_invalid")
		}
		if e = b.Validate(ctx, parent); e != nil {
			return nil, e
		}
	}
	if e = b.Validate(ctx, row); e != nil {
		return nil, e
	}
	return b, nil
}

type gitCapture struct{ bytes.Buffer }

func (w *gitCapture) Write(p []byte) (int, error) {
	if len(p) > 8192-w.Len() {
		return 0, Refuse("hire_authority_invalid")
	}
	return w.Buffer.Write(p)
}
func readOnlyGit(parent context.Context, repo string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return nil, Refuse("hire_authority_invalid")
	}
	cmd := standin.Git(ctx, args...)
	cmd.Dir = repo
	cmd.WaitDelay = 100 * time.Millisecond
	out, diagnostic := &gitCapture{}, &gitCapture{}
	cmd.Stdout = out
	cmd.Stderr = diagnostic
	if cmd.Run() != nil || ctx.Err() != nil {
		return nil, Refuse("hire_authority_invalid")
	}
	return out.Bytes(), nil
}

// CheckRedispatch refuses any known MCP custody before driver/event construction; no runtime or new permit.
func CheckRedispatch(ctx context.Context, root string, row *registry.Row) error {
	if _, ok := registry.MCPAdmissionOf(row); ok {
		return Refuse("hire_redispatch_refused")
	}
	b, e := Recover(ctx, Config{RegistryRoot: root}, row)
	if e != nil || b != nil {
		return Refuse("hire_redispatch_refused")
	}
	return nil
}
