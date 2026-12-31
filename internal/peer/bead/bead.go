// Package bead implements the bead protocol for an owned engagement: its
// own bead (child of --parent, if given), claimed before spawn, released
// with a comment on failure, closed by the gate's decision — never by an
// engagement declaring itself done. For the hire's own obligation bead,
// this package only ever writes a claim/release/comment — the hire
// pipeline itself never calls `bd close`, matching the rule that a reaper
// (or, here, an engagement) may release a claim but never close the
// shared ledger on its own say-so.
//
// Runner.Close exists for a different actor entirely: the ledger broker
// (intent.go in this package). A fenced seat cannot reach `bd` at all, so
// it cannot decide anything about the shared ledger on its own say-so — it
// can only write an intent to a file inside its own worktree. Applying
// that intent, including a close, is the orchestrator mechanically
// carrying out a decision the seat already made and recorded, from
// outside the sandbox — the same shape as worktree.Capture turning a
// lane's bytes into a commit. The "never close on its own say-so" rule
// constrains autonomous ledger action by this package's own callers (hire,
// the reaper); it does not forbid the orchestrator from being the
// broker's hands.
package bead

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/standin"
)

// Runner is the seam: a real Runner shells to `bd`; tests inject a fake so
// hire's unit tests don't require a live Dolt server.
type Runner interface {
	// Create makes a new bead, returns its id. If parentID is non-empty the
	// new bead is created as a child (bd create ... + bd dep add child parent).
	// actor is the launcher-supplied identity every write carries.
	Create(ctx context.Context, title, description, parentID, actor string) (beadID string, err error)
	// Claim atomically claims beadID for actor.
	Claim(ctx context.Context, beadID, actor string) error
	// Release reopens a bead this actor still holds, with a comment. bd has
	// no conditional release, so a claim between the read and the write loses.
	Release(ctx context.Context, beadID, actor, comment string) error
	// Comment appends a progress/decision comment without changing state.
	Comment(ctx context.Context, beadID, comment string) error
	// Close closes beadID with reason. Only the ledger broker's ApplyIntents
	// (intent.go) calls this — never hire's own obligation-bead lifecycle
	// (see the package doc comment).
	Close(ctx context.Context, beadID, reason string) error
}

// CLIRunner is the real Runner, backed by the `bd` CLI on PATH.
type CLIRunner struct{ bound *boundConfig }

func (r CLIRunner) run(ctx context.Context, args ...string) (string, error) {
	if r.bound != nil {
		return r.runBound(ctx, args...)
	}
	if err := CheckTrust(ctx, "."); err != nil {
		return "", err
	}
	cmd := standin.Exec(ctx, "bd", args...)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", &CommandError{Command: strings.Join(args, " "), Stderr: strings.TrimSpace(stderr.String()), Err: err}
	}
	return out.String(), nil
}

// CommandError is a failed bd run. Error carries bd's own output, which can
// name private paths; Public is safe to print without PEER_DEBUG.
type CommandError struct {
	Command string
	Stderr  string
	Err     error
}

func (e *CommandError) Error() string {
	return fmt.Sprintf("bd %s: %v: %s", e.Command, e.Err, e.Stderr)
}

func (e *CommandError) Unwrap() error { return e.Err }

// Public says what failed and what to do about it.
func (e *CommandError) Public() string {
	verb, _, _ := strings.Cut(e.Command, " ")
	switch {
	case errors.Is(e.Err, exec.ErrNotFound):
		return "bd is not on PATH; a hire records its work in Beads, so install bd first"
	case strings.Contains(e.Stderr, "no beads database found"), strings.Contains(e.Stderr, "no .beads directory found"):
		return "this repository has no Beads database; run bd init here first"
	}
	return "bd " + verb + " failed (set PEER_DEBUG=1 for details)"
}

func (r CLIRunner) refusesID(id string) bool {
	return strings.HasPrefix(id, "-") || r.bound != nil && !ValidID(id)
}

func (r CLIRunner) Create(ctx context.Context, title, description, parentID, actor string) (string, error) {
	if actor == "" {
		return "", fmt.Errorf("%s", ActorRequiredCode)
	}
	if parentID != "" && r.refusesID(parentID) {
		return "", fmt.Errorf("ledger_identity_invalid")
	}
	out, err := r.run(ctx, "create", "--actor", actor, "--title="+title, "--type=task", "--description="+description, "--json")
	if err != nil {
		return "", err
	}
	id := extractID(out)
	if r.bound != nil {
		id, err = boundCreateID(out)
		if err != nil {
			return "", err
		}
	}
	if id == "" {
		if r.bound != nil {
			return "", fmt.Errorf("ledger_invalid_reply")
		}
		return "", fmt.Errorf("bd create: could not extract bead id from output: %q", out)
	}
	if parentID != "" {
		if _, err := r.run(ctx, "dep", "add", "--actor", actor, id, parentID); err != nil {
			return id, fmt.Errorf("bd dep add %s %s: %w", id, parentID, err)
		}
	}
	return id, nil
}

func (r CLIRunner) Claim(ctx context.Context, beadID, actor string) error {
	if actor == "" {
		return fmt.Errorf("%s", ActorRequiredCode)
	}
	if r.refusesID(beadID) {
		return fmt.Errorf("ledger_identity_invalid")
	}
	_, err := r.run(ctx, "update", beadID, "--claim", "--actor", actor)
	return err
}

func (r CLIRunner) Release(ctx context.Context, beadID, actor, comment string) error {
	if actor == "" {
		return fmt.Errorf("%s", ActorRequiredCode)
	}
	if r.refusesID(beadID) {
		return fmt.Errorf("ledger_identity_invalid")
	}
	out, err := r.run(ctx, "show", beadID, "--json", "--actor", actor)
	if err != nil {
		return err
	}
	holder, err := shownHolder(out)
	if err != nil {
		return err
	}
	if holder != actor {
		return fmt.Errorf("bead %s is no longer claimed by %s; left as it is", beadID, actor)
	}
	if _, err := r.run(ctx, "comments", "add", "--actor", actor, "--", beadID, comment); err != nil {
		return err
	}
	_, err = r.run(ctx, "update", beadID, "--status", "open", "--assignee", "", "--actor", actor)
	return err
}

func shownHolder(out string) (string, error) {
	var rows []struct {
		Status   string `json:"status"`
		Assignee string `json:"assignee"`
	}
	if json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 1 {
		return "", errors.New("ledger_invalid_reply")
	}
	if rows[0].Status != "in_progress" {
		return "", nil
	}
	return rows[0].Assignee, nil
}

func (r CLIRunner) Comment(ctx context.Context, beadID, comment string) error {
	if r.refusesID(beadID) {
		return fmt.Errorf("ledger_identity_invalid")
	}
	_, err := r.run(ctx, "comments", "add", "--", beadID, comment)
	return err
}

func (r CLIRunner) Close(ctx context.Context, beadID, reason string) error {
	if r.refusesID(beadID) {
		return fmt.Errorf("ledger_identity_invalid")
	}
	if reason == "" {
		reason = "closed via ledger broker intent"
	}
	_, err := r.run(ctx, "close", beadID, "-r", reason)
	return err
}

func extractID(jsonOut string) string {
	idx := strings.Index(jsonOut, `"id"`)
	if idx == -1 {
		return ""
	}
	rest := jsonOut[idx+4:]
	q1 := strings.Index(rest, `"`)
	if q1 == -1 {
		return ""
	}
	rest = rest[q1+1:]
	q2 := strings.Index(rest, `"`)
	if q2 == -1 {
		return ""
	}
	return rest[:q2]
}

// NoopRunner is what NoBead / test callers use: it mints a synthetic,
// clearly-fake id and performs no shellout, so hire's transaction can be
// exercised without bd or a Dolt server present.
type NoopRunner struct{}

func (NoopRunner) Create(ctx context.Context, title, description, parentID, actor string) (string, error) {
	return "noop-bead", nil
}
func (NoopRunner) Claim(ctx context.Context, beadID, actor string) error            { return nil }
func (NoopRunner) Release(ctx context.Context, beadID, actor, comment string) error { return nil }
func (NoopRunner) Comment(ctx context.Context, beadID, comment string) error        { return nil }
func (NoopRunner) Close(ctx context.Context, beadID, reason string) error           { return nil }
