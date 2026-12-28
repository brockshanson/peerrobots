package bead

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type recordingRunner struct {
	NoopRunner
	comments []struct{ id, comment string }
	closed   []struct{ id, reason string }
	failOp   IntentOp
}

func (r *recordingRunner) Comment(ctx context.Context, id, comment string) error {
	if r.failOp == IntentCommentAdd {
		return errFake
	}
	r.comments = append(r.comments, struct{ id, comment string }{id, comment})
	return nil
}

func (r *recordingRunner) Close(ctx context.Context, id, reason string) error {
	if r.failOp == IntentClose {
		return errFake
	}
	r.closed = append(r.closed, struct{ id, reason string }{id, reason})
	return nil
}

type fakeErr string

func (e fakeErr) Error() string { return string(e) }

const errFake = fakeErr("simulated bd failure")

func writeIntentFile(t *testing.T, contents string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, IntentFileName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("write intent file: %v", err)
	}
	return path
}

func TestReadIntents_MissingFileIsNotAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), IntentFileName)
	intents, err := ReadIntents(path)
	if err != nil {
		t.Fatalf("missing intent file must not error, got %v", err)
	}
	if intents != nil {
		t.Fatalf("expected nil intents for a missing file, got %+v", intents)
	}
}

func TestReadIntents_ParsesValidJSONL(t *testing.T) {
	path := writeIntentFile(t, `{"op":"comment-add","id":"sample0042","args":{"comment":"progress"}}
{"op":"close","id":"sample0042","args":{"reason":"done"}}
`)
	intents, err := ReadIntents(path)
	if err != nil {
		t.Fatalf("ReadIntents: %v", err)
	}
	if len(intents) != 2 {
		t.Fatalf("expected 2 intents, got %d: %+v", len(intents), intents)
	}
	if intents[0].Op != IntentCommentAdd || intents[0].ID != "sample0042" || intents[0].Args["comment"] != "progress" {
		t.Fatalf("unexpected first intent: %+v", intents[0])
	}
	if intents[1].Op != IntentClose || intents[1].Args["reason"] != "done" {
		t.Fatalf("unexpected second intent: %+v", intents[1])
	}
}

func TestReadIntents_SkipsBlankLines(t *testing.T) {
	path := writeIntentFile(t, "\n{\"op\":\"comment-add\",\"id\":\"sample0042\",\"args\":{\"comment\":\"x\"}}\n\n")
	intents, err := ReadIntents(path)
	if err != nil {
		t.Fatalf("ReadIntents: %v", err)
	}
	if len(intents) != 1 {
		t.Fatalf("expected 1 intent after skipping blank lines, got %d", len(intents))
	}
}

func TestReadIntents_MalformedLineIsLoudNotSilent(t *testing.T) {
	path := writeIntentFile(t, "not json at all\n")
	intents, err := ReadIntents(path)
	if err == nil {
		t.Fatal("expected a malformed intent line to produce an error, not be silently skipped")
	}
	if intents != nil {
		t.Fatalf("expected no intents recovered from a malformed line, got %+v", intents)
	}
}

func TestReadIntents_MissingIDIsRejected(t *testing.T) {
	path := writeIntentFile(t, `{"op":"comment-add","args":{"comment":"no id here"}}`+"\n")
	if _, err := ReadIntents(path); err == nil {
		t.Fatal("expected an intent with no id to be rejected")
	}
}

func TestApplyIntents_CommentAdd(t *testing.T) {
	runner := &recordingRunner{}
	intents := []Intent{{Op: IntentCommentAdd, ID: "sample0042", Args: map[string]string{"comment": "hello"}}}
	results := ApplyIntents(context.Background(), runner, "different-own-bead", intents)
	if len(results) != 1 || !results[0].Applied {
		t.Fatalf("expected the comment-add intent to apply, got %+v", results)
	}
	if len(runner.comments) != 1 || runner.comments[0].id != "sample0042" || runner.comments[0].comment != "hello" {
		t.Fatalf("comment not forwarded to the runner as expected: %+v", runner.comments)
	}
}

func TestApplyIntents_Close(t *testing.T) {
	runner := &recordingRunner{}
	const ownBeadID = "sample0042"
	intents := []Intent{{Op: IntentClose, ID: ownBeadID, Args: map[string]string{"reason": "done"}}}
	results := ApplyIntents(context.Background(), runner, ownBeadID, intents)
	if len(results) != 1 || !results[0].Applied {
		t.Fatalf("expected the close intent to apply, got %+v", results)
	}
	if len(runner.closed) != 1 || runner.closed[0].id != "sample0042" || runner.closed[0].reason != "done" {
		t.Fatalf("close not forwarded to the runner as expected: %+v", runner.closed)
	}
}

func TestApplyIntents_HoldsForeignCloseForReview(t *testing.T) {
	runner := &recordingRunner{}
	intents := []Intent{{Op: IntentClose, ID: "foreign-bead", Args: map[string]string{"reason": "reviewed and complete"}}}
	results := ApplyIntents(context.Background(), runner, "own-bead", intents)

	if len(results) != 1 || results[0].Applied || !results[0].Held {
		t.Fatalf("expected the foreign close to be held rather than applied, got %+v", results)
	}
	if got, want := results[0].Error, heldClose(runtime.GOOS, "foreign-bead", "reviewed and complete"); got != want {
		t.Fatalf("held close should name the review command\n got: %q\nwant: %q", got, want)
	}
	if len(runner.closed) != 0 {
		t.Fatalf("foreign close must not reach the runner, got %+v", runner.closed)
	}
}

func TestApplyIntents_HoldsAllClosesWhenOwnBeadIsUnknown(t *testing.T) {
	runner := &recordingRunner{}
	intents := []Intent{
		{Op: IntentClose, ID: "first-bead", Args: map[string]string{"reason": "done"}},
		{Op: IntentClose, ID: "second-bead", Args: map[string]string{"reason": "done"}},
	}
	results := ApplyIntents(context.Background(), runner, "", intents)

	if len(results) != len(intents) {
		t.Fatalf("expected %d results, got %+v", len(intents), results)
	}
	for _, result := range results {
		if result.Applied || !result.Held {
			t.Fatalf("expected every close to be held when own bead is unknown, got %+v", result)
		}
	}
	if len(runner.closed) != 0 {
		t.Fatalf("no close may reach the runner when own bead is unknown, got %+v", runner.closed)
	}
}

func TestApplyIntents_UnknownOpIsRecordedNotApplied(t *testing.T) {
	runner := &recordingRunner{}
	intents := []Intent{{Op: "delete-everything", ID: "sample0042"}}
	results := ApplyIntents(context.Background(), runner, "sample0042", intents)
	if len(results) != 1 || results[0].Applied {
		t.Fatalf("expected an unknown op to be recorded as not applied, got %+v", results)
	}
	if results[0].Error == "" {
		t.Fatal("expected a non-empty error explaining why the unknown op was rejected")
	}
}

func TestApplyIntents_MissingCommentArgIsRejected(t *testing.T) {
	runner := &recordingRunner{}
	intents := []Intent{{Op: IntentCommentAdd, ID: "sample0042"}}
	results := ApplyIntents(context.Background(), runner, "sample0042", intents)
	if results[0].Applied {
		t.Fatal("expected comment-add with no comment text to be rejected")
	}
	if len(runner.comments) != 0 {
		t.Fatal("the runner must not be called for a rejected intent")
	}
}

func TestApplyIntents_OneFailureDoesNotAbortTheBatch(t *testing.T) {
	runner := &recordingRunner{failOp: IntentCommentAdd}
	intents := []Intent{
		{Op: IntentCommentAdd, ID: "sample0042", Args: map[string]string{"comment": "x"}},
		{Op: IntentClose, ID: "sample0042", Args: map[string]string{"reason": "done"}},
	}
	results := ApplyIntents(context.Background(), runner, "sample0042", intents)
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Applied {
		t.Fatal("expected the first (failing) intent to be recorded as not applied")
	}
	if !results[1].Applied {
		t.Fatal("expected the second intent to still be applied despite the first failing")
	}
}

func TestReadIntents_IncompleteTailKeepsCommittedIntents(t *testing.T) {
	path := writeIntentFile(t, `{"op":"comment-add","id":"sample0042","args":{"comment":"progress"}}
{"op":"close","id":"sample0042","args":{"reason":"done"}}
{"op":"comment-add","id":"peerrobots-ab`)

	intents, err := ReadIntents(path)
	if !errors.Is(err, ErrIncompleteTail) {
		t.Fatalf("expected ErrIncompleteTail for an uncommitted last line, got %v", err)
	}
	if len(intents) != 2 {
		t.Fatalf("expected the 2 committed intents to survive the partial tail, got %d: %+v", len(intents), intents)
	}
	if intents[0].Op != IntentCommentAdd || intents[1].Op != IntentClose {
		t.Fatalf("unexpected intents: %+v", intents)
	}
}

func TestReadIntents_MalformedCompleteLineIsNotATail(t *testing.T) {
	path := writeIntentFile(t, `{"op":"comment-add","id":"sample0042","args":{"comment":"progress"}}
not json at all
`)
	intents, err := ReadIntents(path)
	if err == nil {
		t.Fatal("a malformed complete line must still error")
	}
	if errors.Is(err, ErrIncompleteTail) {
		t.Fatalf("a malformed COMPLETE line is corruption, not an uncommitted tail: %v", err)
	}
	if len(intents) != 1 {
		t.Fatalf("expected the intent committed before the bad line to be returned, got %+v", intents)
	}
}

// The held-close message is a pasted command built from lane-written text; a shell must read the id/reason back as literal arguments, never expand them.
func TestApplyIntents_HeldCloseCommandIsShellSafe(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	id := "x'; touch pwned; '"
	reason := "done $(touch pwned) `touch pwned` \"$HOME\" it's"
	const prefix = "close held for orchestrator review; after review run: bd close "
	msg := heldClose("linux", id, reason)
	if !strings.HasPrefix(msg, prefix) {
		t.Fatalf("unexpected held message: %q", msg)
	}
	dir := t.TempDir()
	cmd := exec.Command(sh, "-c", "set -- "+strings.TrimPrefix(msg, prefix)+`; for a in "$@"; do printf '%s\n' "$a"; done`)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("sh could not parse the held command: %v", err)
	}
	if got, want := string(out), id+"\n-r\n"+reason+"\n"; got != want {
		t.Fatalf("shell read different arguments\n got: %q\nwant: %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Fatal("pasting the held command executed lane-controlled text")
	}
}

func TestHeldCloseCommandFitsPowerShell(t *testing.T) {
	want := `close held for orchestrator review; after review run in PowerShell: bd close 'x''; calc; ''' -r 'done'' --force ''other'' $HOME'`
	if got := heldClose("windows", "x'; calc; '", `done" --force "other" $HOME`); got != want {
		t.Errorf(" got: %s\nwant: %s", got, want)
	}
	for reason, want := range map[string]string{`all done\\`: "bd close 'x' -r 'all done'", "": "bd close 'x'"} {
		if got := heldClose("windows", "x", reason); !strings.HasSuffix(got, ": "+want) {
			t.Errorf("%q: %s", reason, got)
		}
	}
}

// Ids bd would read as a flag, and text with control characters, are rejected outright: no paste-able command is offered for them.
func TestApplyIntents_RejectsUnsafeHeldText(t *testing.T) {
	for _, tc := range []struct{ name, id, reason string }{
		{"leading dash", "--force", "done"},
		{"newline in reason", "foreign-bead", "done\npeer: hire: ledger broker applied 2/2 intent(s)"},
		{"escape in reason", "foreign-bead", "done \x1b]52;c;cHduZWQ=\a"},
		{"carriage return in id", "foreign\rbead", "done"},
		{"empty id", "", "done"},
		{"id that ends its own quotes in PowerShell", `x y\`, " --force z"},
		{"backslash in id", `x\`, "done"},
		{"double quote in id", `x"y`, "done"},
		{"no-break space in id", "x\u00a0y", "done"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &recordingRunner{}
			results := ApplyIntents(context.Background(), runner, "own-bead",
				[]Intent{{Op: IntentClose, ID: tc.id, Args: map[string]string{"reason": tc.reason}}})
			r := results[0]
			if r.Applied || r.Held {
				t.Fatalf("unsafe close must be neither applied nor held, got %+v", r)
			}
			if !strings.HasPrefix(r.Error, "close rejected, not held: ") || strings.Contains(r.Error, "bd close") {
				t.Fatalf("unsafe close must be rejected without a command, got %q", r.Error)
			}
			if len(runner.closed) != 0 {
				t.Fatalf("unsafe close reached the runner: %+v", runner.closed)
			}
		})
	}
}
