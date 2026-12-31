package bead

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type boundConfig struct{ executable, root string }

// NewBoundCLIRunner fixes the executable and ledger repository. CLI zero value stays legacy.
func NewBoundCLIRunner(executable, root string) (Runner, error) {
	if !filepath.IsAbs(executable) || !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return nil, errors.New("ledger_binding_invalid")
	}
	return CLIRunner{bound: &boundConfig{executable, root}}, nil
}

type boundedCapture struct {
	mu     sync.Mutex
	b      []byte
	n      int
	over   bool
	cancel context.CancelFunc
}

func (w *boundedCapture) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(p) > w.n-len(w.b) {
		w.over = true
		w.cancel()
		return 0, errors.New("ledger_output_limit")
	}
	w.b = append(w.b, p...)
	return len(p), nil
}
func (r CLIRunner) runBound(parent context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return "", errors.New("ledger_canceled")
	}
	if err := CheckTrust(ctx, r.bound.root); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, r.bound.executable, append([]string{"-C", r.bound.root}, args...)...)
	cmd.Dir = r.bound.root
	cmd.Env = boundLedgerEnv(os.Environ())
	cmd.WaitDelay = 100 * time.Millisecond
	out := &boundedCapture{n: 64 << 10, cancel: cancel}
	diagnostic := &boundedCapture{n: 8 << 10, cancel: cancel}
	cmd.Stdout = out
	cmd.Stderr = diagnostic
	cmd.Stdin = nil
	err := cmd.Run()
	if out.over || diagnostic.over {
		return "", errors.New("ledger_output_limit")
	}
	if ctx.Err() != nil {
		return "", errors.New("ledger_canceled")
	}
	if err != nil {
		return "", errors.New("ledger_failed")
	}
	return string(out.b), nil
}

var _ io.Writer = (*boundedCapture)(nil)

// ParentReader verifies optional parent custody without creating or claiming a bead.
type ParentReader interface {
	CheckParent(context.Context, string) error
}

func (r CLIRunner) CheckParent(ctx context.Context, id string) error {
	if r.bound == nil || !ValidID(id) {
		return errors.New("ledger_parent_unavailable")
	}
	out, err := r.runBound(ctx, "show", id, "--json")
	if err != nil {
		return errors.New("ledger_parent_unavailable")
	}
	got, err := boundShownID(out)
	if err != nil || got != id {
		return errors.New("ledger_parent_unavailable")
	}
	return nil
}

func boundLedgerEnv(parent []string) []string {
	out := make([]string, 0, len(parent))
	for _, entry := range parent {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "BEADS_DIR", "BEADS_DB", "BD_DB", "BEADS_DOLT_SERVER_DATABASE", "BEADS_DOLT_DATA_DIR":
			continue
		}
		out = append(out, entry)
	}
	return out
}

// LedgerProber confirms, read-only, that the bound root resolves to a beads
// project, so a hire can refuse before admission instead of after a charge.
type LedgerProber interface {
	ProbeLedger(context.Context) error
}

// ProbeLedger runs `bd -C <root> context --json`: read-only, small output,
// and it fails with "no beads project found" in a repo without a ledger
// (measured on bd 1.1.0, 2026-11-04). It does not prove the Dolt server is
// reachable; a server outage still surfaces later, at bead create.
func (r CLIRunner) ProbeLedger(ctx context.Context) error {
	if r.bound == nil {
		return errors.New("ledger_unavailable")
	}
	out, err := r.runBound(ctx, "context", "--json")
	var untrusted *UntrustedError
	if errors.As(err, &untrusted) {
		return err
	}
	if err != nil {
		return errors.New("ledger_unavailable")
	}
	var c struct {
		Database string `json:"database"`
	}
	if json.Unmarshal([]byte(out), &c) != nil || strings.TrimSpace(c.Database) == "" {
		return errors.New("ledger_unavailable")
	}
	return nil
}
