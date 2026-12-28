// intent.go implements the ledger broker's transport
// (docs/design/brokered-enforcement.md §4.3): a fenced seat cannot reach
// `bd` at all, so instead of shelling out it writes bead intents — one JSON
// object per line — to a well-known path inside its own worktree, the one
// place such a seat can write. The orchestrator reads that file on harvest
// and applies each intent against `bd` from the parent process, exactly the
// worktree.Capture shape: the seat produces bytes, the parent performs the
// privileged act.
//
// THE FILE IS THE TRANSPORT. No socket, RPC, daemon, or queue exists or is
// needed — the harvest step already runs synchronously in the orchestrator's
// own process, in the same place worktree.Capture already reads the lane's
// filesystem state.
package bead

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/peerrobots/peerrobots/internal/peer/jsonl"
)

// IntentFileName is the well-known, worktree-relative path a fenced seat
// writes ledger intents to. It is relative because the seat's process is
// launched with its cwd pinned to its own worktree (codex.Driver's
// WorkspaceWrite mode) — the seat never needs to know its own absolute path
// to use the broker. The orchestrator resolves it against the engagement's
// Workdir before reading.
const IntentFileName = ".peerrobots/ledger-intents.jsonl"

// IntentOp is the closed set of ledger operations the broker understands.
// Unlike bd itself, this is deliberately narrow: the broker mediates the two
// operations a hired seat actually needs to leave a record of its work
// (docs/design/brokered-enforcement.md §4.3's "covering at minimum
// comment-add and close"), not the whole bd surface.
type IntentOp string

const (
	// IntentCommentAdd appends a progress/decision comment to Args["comment"]
	// on the bead named by Intent.ID — bead.Runner.Comment.
	IntentCommentAdd IntentOp = "comment-add"
	// IntentClose closes the bead named by Intent.ID with reason
	// Args["reason"] — bead.Runner.Close.
	IntentClose IntentOp = "close"
)

// Intent is one line of the intent file:
//
//	{"op":"comment-add","id":"sample-0042","args":{"comment":"..."}}
//	{"op":"close","id":"sample-0042","args":{"reason":"..."}}
type Intent struct {
	Op   IntentOp          `json:"op"`
	ID   string            `json:"id"`
	Args map[string]string `json:"args,omitempty"`
}

// ErrIncompleteTail reports that the intent file ended with bytes that no
// newline had committed yet — a seat that was killed, or crashed, partway
// through writing its last intent.
//
// It is returned WITH every intent that was fully committed before it, and it
// is deliberately a distinct error rather than the malformed-JSON one: the
// bytes are not corruption, they are an unfinished record, and the caller can
// say so instead of implying the file is damaged. Unlike a poller (see
// harness/agentbind.go, which ignores its tail and re-reads), this reader has
// no later pass — the seat's process is gone by harvest time — so an
// incomplete tail here is a real, if narrow, loss and must be reported.
var ErrIncompleteTail = errors.New("bead: intent file ends with an uncommitted partial line")

// ReadIntents parses the JSONL intent file at path. A missing file is not an
// error and returns (nil, nil): a seat that recorded no bead state during
// its turn leaves nothing for the broker to apply, which is the common case
// (most turns don't touch bd at all). A malformed line is reported loudly
// with its 1-based line number — mirroring this repo's O3 discipline of
// never silently dropping a parse failure — rather than skipped, since a
// half-applied intent file with no diagnostic would be exactly the kind of
// quiet loss worktree.Capture was written to prevent for git.
//
// EVERY error return carries the intents parsed BEFORE the failure. That is
// not a courtesy: the whole point of the file is that a fenced seat has no
// other way to record bead state, and discarding a lane's committed intents
// because its last line is bad is a larger loss than the bad line itself. See
// engage/hire.go, which applies what it is handed and warns about the rest.
func ReadIntents(path string) ([]Intent, error) {
	dir, name := filepath.Split(path)
	dir = filepath.Clean(dir)
	f, err := seatfile.OpenSingle(filepath.Dir(dir), filepath.Join(filepath.Base(dir), name))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("bead: read intent file %s: %w", path, err)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() > seatfile.MaxBytes {
		return nil, fmt.Errorf("bead: intent file %s is too large to read", path)
	}

	var intents []Intent
	lineNo := 0
	incomplete, err := jsonl.ForEachCommitted(f, func(raw []byte) error {
		lineNo++
		line := bytes.TrimSpace(raw)
		if len(line) == 0 {
			return nil
		}
		var in Intent
		if err := json.Unmarshal(line, &in); err != nil {
			return fmt.Errorf("bead: intent file %s: line %d: malformed JSON: %w", path, lineNo, err)
		}
		if in.ID == "" {
			return fmt.Errorf("bead: intent file %s: line %d: intent has no id", path, lineNo)
		}
		intents = append(intents, in)
		return nil
	})
	if err != nil {
		if errors.Is(err, jsonl.ErrLineTooLong) {
			return intents, fmt.Errorf("bead: intent file %s: %w", path, err)
		}
		return intents, err
	}
	if incomplete {
		return intents, fmt.Errorf("%w: %s (line %d)", ErrIncompleteTail, path, lineNo+1)
	}
	return intents, nil
}

// AppliedIntent records what ApplyIntents did with one parsed intent, so a
// caller can tell "applied" from "recorded but rejected" the same way
// worktree.CaptureResult disambiguates capture outcomes — a bare error
// return would flatten that distinction across every intent in the file.
type AppliedIntent struct {
	Intent  Intent
	Applied bool
	// Held reports that a close intent was retained for the orchestrator's
	// review instead of being applied. Held intents always have Applied false.
	Held bool `json:"held,omitempty"`
	// Error is the human-readable reason Applied is false: an unknown op, a
	// missing required arg, a held close proposal, or the bd call itself
	// failing. Never both empty and Applied false.
	Error string
}

// ApplyIntents applies each intent against runner FROM THE PARENT PROCESS —
// the same trust shape as worktree.Capture shelling out to git: the seat's
// bytes (here, the intent file's lines) are trusted only as far as this
// function's own validation takes them, and the privileged bd call is made
// by the orchestrator, never by the seat.
//
// ownBeadID is the hire obligation bead for the engagement that wrote the
// intents. Only a close for that exact bead is applied. Every other close,
// including every close when ownBeadID is empty, is held for review. Comments
// remain applicable to any bead.
//
// One intent's failure never aborts the batch: each is applied and recorded
// independently, so a single malformed or rejected intent doesn't hide the
// fate of every other intent the seat wrote in the same turn.
func ApplyIntents(ctx context.Context, runner Runner, ownBeadID string, intents []Intent) []AppliedIntent {
	results := make([]AppliedIntent, 0, len(intents))
	for _, in := range intents {
		res := AppliedIntent{Intent: in}
		switch in.Op {
		case IntentCommentAdd:
			comment := in.Args["comment"]
			if comment == "" {
				res.Error = "comment-add requires a non-empty args.comment"
				break
			}
			if err := runner.Comment(ctx, in.ID, comment); err != nil {
				res.Error = err.Error()
			} else {
				res.Applied = true
			}
		case IntentClose:
			if ownBeadID == "" || in.ID != ownBeadID {
				if reason := unsafeHeldText(in.ID, in.Args["reason"]); reason != "" {
					res.Error = "close rejected, not held: " + reason
					break
				}
				res.Held = true
				res.Error = heldClose(runtime.GOOS, in.ID, in.Args["reason"])
				break
			}
			if err := runner.Close(ctx, in.ID, in.Args["reason"]); err != nil {
				res.Error = err.Error()
			} else {
				res.Applied = true
			}
		default:
			res.Error = fmt.Sprintf("unknown intent op %q", in.Op)
		}
		results = append(results, res)
	}
	return results
}

// IntentPath resolves the fenced seat's local staging root. Supervisor overrides
// are deliberately excluded: the sandbox cannot write the supervisor ledger.
func IntentPath(workdir string) string {
	root := (stateroot.Resolver{Getwd: func() (string, error) { return workdir, nil }, Getenv: func(string) string { return "" }}).Resolve()
	return filepath.Join(root, "ledger-intents.jsonl")
}

// The operator pastes this: double quotes would still expand $(...) and backticks, and Windows PowerShell passes a double quote on unescaped, so there it could add arguments.
func heldClose(platform, id, reason string) string {
	where := "run"
	if platform == "windows" {
		where = "run in PowerShell"
		reason = strings.TrimRight(strings.ReplaceAll(reason, `"`, "'"), `\`)
	}
	line := "close held for orchestrator review; after review " + where + ": bd close " + shelltext.Quote(platform, id)
	if reason != "" {
		line += " -r " + shelltext.Quote(platform, reason)
	}
	return line
}

// unsafeHeldText reports why a lane-written id/reason is unsafe to paste as a command, or "" when safe: quoting stops shell expansion, but not bd reading a "-"-prefixed id as a flag, nor control chars forging terminal output.
func unsafeHeldText(id, reason string) string {
	if id == "" {
		return "empty bead id"
	}
	if strings.HasPrefix(id, "-") {
		return fmt.Sprintf("bead id %q starts with '-'", id)
	}
	if strings.ContainsFunc(id, func(r rune) bool { return unicode.IsSpace(r) || r == '\\' || r == '"' }) {
		return fmt.Sprintf("bead id %q contains a space, a backslash or a double quote", id)
	}
	for _, field := range []struct{ name, text string }{{"bead id", id}, {"reason", reason}} {
		for _, r := range field.text {
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
				return fmt.Sprintf("%s %q contains a control character", field.name, field.text)
			}
		}
	}
	return ""
}
