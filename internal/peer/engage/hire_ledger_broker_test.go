package engage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type recordingBeadRunner struct {
	bead.NoopRunner
	mu       sync.Mutex
	comments []struct{ id, comment string }
	closed   []struct{ id, reason string }
}

func (r *recordingBeadRunner) Comment(ctx context.Context, id, comment string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.comments = append(r.comments, struct{ id, comment string }{id, comment})
	return nil
}

func (r *recordingBeadRunner) Close(ctx context.Context, id, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = append(r.closed, struct{ id, reason string }{id, reason})
	return nil
}

type intentWritingLauncher struct {
	*fakeLauncher
	intents string
}

func (l *intentWritingLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	if e.Workdir != nil && *e.Workdir != "" {
		path := filepath.Join(*e.Workdir, bead.IntentFileName)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, []byte(l.intents), 0o644); err != nil {
			return nil, err
		}
	}
	return l.fakeLauncher.Invoke(ctx, e, brief)
}

func (l *intentWritingLauncher) Fence(req fence.Request) (fence.Profile, error) {
	granted, err := l.fakeLauncher.Fence(req)
	granted[fence.SlatLedger] = fence.SlatProfile{Mode: req[fence.SlatLedger], Enforcement: fence.Brokered, Detail: fence.Detail("applied on harvest")}
	return granted, err
}

func TestHire_LocalHireIgnoresLedgerIntents(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	var stderr strings.Builder
	opts.Stderr = &stderr
	launcher := &intentWritingLauncher{
		fakeLauncher: &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
		intents:      `{"op":"comment-add","id":"issue","args":{"comment":"ignored"}}` + "\ninvalid\n",
	}
	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatal(err)
	}
	v := result.Voices[0]
	if v.Failed || !v.Row.SkipsSharedLedger() || v.Row.FenceRequest[fence.SlatLedger] != "none" {
		t.Fatalf("not a local hire without ledger access: %+v", v.Row)
	}
	if p := v.Envelope.Fence[fence.SlatLedger]; p.Mode != "none" || p.Detail == nil || strings.Contains(*p.Detail, "applied on harvest") {
		t.Errorf("record claims peer applies Beads changes for a local hire: %+v", p)
	}
	if brief := launcher.capturedBrief; strings.Contains(brief, bead.IntentFileName) || !strings.HasSuffix(brief, localHireBrief+opts.Brief) {
		t.Errorf("local brief still explains the ledger broker: %s", brief)
	}
	if v.LedgerIntentError != nil || len(v.LedgerApplied) != 0 || strings.Contains(stderr.String(), "bead change") {
		t.Errorf("local hire read ledger intents: %v, %v, %s", v.LedgerIntentError, v.LedgerApplied, stderr.String())
	}
}

func TestHire_LedgerBroker_HoldsForeignCloseOnHarvest(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &recordingBeadRunner{}
	opts.BeadRunner = runner

	intents := `{"op":"comment-add","id":"sample0042","args":{"comment":"progress note"}}
{"op":"close","id":"foreign-bead","args":{"reason":"done"}}
`
	launcher := &intentWritingLauncher{
		fakeLauncher: &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
		intents:      intents,
	}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	v := result.Voices[0]
	if v.LedgerIntentError != nil {
		t.Fatalf("unexpected LedgerIntentError: %v", v.LedgerIntentError)
	}
	if len(v.LedgerApplied) != 2 {
		t.Fatalf("expected 2 applied-intent results, got %d: %+v", len(v.LedgerApplied), v.LedgerApplied)
	}
	if !v.LedgerApplied[0].Applied {
		t.Fatalf("expected the comment intent to apply, got %+v", v.LedgerApplied[0])
	}
	if v.LedgerApplied[1].Applied || !v.LedgerApplied[1].Held {
		t.Fatalf("expected the foreign close to be held, got %+v", v.LedgerApplied[1])
	}
	if !strings.Contains(v.LedgerApplied[1].Error, `bd close 'foreign-bead' -r 'done'`) {
		t.Fatalf("expected held close to name the review command, got %q", v.LedgerApplied[1].Error)
	}

	runner.mu.Lock()
	defer runner.mu.Unlock()
	// finishSingleVoiceHire also posts its own progress comment against the
	// hire's OWN obligation bead ("noop-bead", minted by NoopRunner.Create,
	// which recordingBeadRunner embeds) — a second, unrelated Comment call
	// that has nothing to do with the ledger broker. Assert on the intent's
	// own bead id specifically, not on the runner's total call count.
	found := false
	for _, c := range runner.comments {
		if c.id == "sample0042" && c.comment == "progress note" {
			found = true
		}
	}
	if !found {
		t.Fatalf("comment intent not applied against the ledger as expected: %+v", runner.comments)
	}
	if len(runner.closed) != 0 {
		t.Fatalf("foreign close intent must not reach the ledger: %+v", runner.closed)
	}
}

func TestHire_LedgerBroker_AppliesOwnBeadClose(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &recordingBeadRunner{}
	opts.BeadRunner = runner
	launcher := &intentWritingLauncher{
		fakeLauncher: &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
		intents:      `{"op":"close","id":"noop-bead","args":{"reason":"lane finished"}}` + "\n",
	}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	v := result.Voices[0]
	if len(v.LedgerApplied) != 1 || !v.LedgerApplied[0].Applied || v.LedgerApplied[0].Held {
		t.Fatalf("expected the own-bead close to apply, got %+v", v.LedgerApplied)
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	found := false
	for _, c := range runner.closed {
		if c.id == "noop-bead" && c.reason == "lane finished" {
			found = true
		}
	}
	if !found {
		t.Fatalf("own-bead close did not reach the ledger: %+v", runner.closed)
	}
}

func TestHire_LedgerBroker_NoIntentFileIsNotAnError(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	v := result.Voices[0]
	if v.LedgerIntentError != nil {
		t.Fatalf("a seat that wrote no intents must not produce a LedgerIntentError, got %v", v.LedgerIntentError)
	}
	if len(v.LedgerApplied) != 0 {
		t.Fatalf("expected no applied intents when the seat wrote none, got %+v", v.LedgerApplied)
	}
}

func TestHire_LedgerBroker_MalformedIntentFileIsReportedNotFatal(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &recordingBeadRunner{}
	opts.BeadRunner = runner

	launcher := &intentWritingLauncher{
		fakeLauncher: &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
		intents:      "not json at all\n",
	}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("a malformed intent file must not fail the whole hire, got: %v", err)
	}
	v := result.Voices[0]
	if v.LedgerIntentError == nil {
		t.Fatal("expected LedgerIntentError to report the malformed intent file")
	}
	if v.Failed || v.Refused {
		t.Fatalf("the voice itself must still complete despite the broken intent file, got failed=%v refused=%v", v.Failed, v.Refused)
	}
}

func TestHire_BriefCarriesLedgerBrokerContract(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.BeadRunner = &recordingBeadRunner{}
	opts.Brief = "the actual task: fix the thing"
	inner := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	if _, err := Hire(context.Background(), opts, inner); err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if !strings.Contains(inner.capturedBrief, bead.IntentFileName) {
		t.Fatalf("expected the brief sent to the driver to name the intent file path %q, got: %s", bead.IntentFileName, inner.capturedBrief)
	}
	if !strings.HasSuffix(inner.capturedBrief, opts.Brief) {
		t.Fatalf("expected the caller's original brief text to be preserved verbatim (as a suffix), got: %s", inner.capturedBrief)
	}
	if !strings.Contains(inner.capturedBrief, "Closes are proposals") {
		t.Fatalf("expected the brief to say foreign closes are held for review, got: %s", inner.capturedBrief)
	}
}

func TestHire_LedgerBroker_MalformedLineDoesNotDiscardCommittedIntents(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &recordingBeadRunner{}
	opts.BeadRunner = runner

	launcher := &intentWritingLauncher{
		fakeLauncher: &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
		intents: `{"op":"comment-add","id":"sample0042","args":{"comment":"progress note"}}
this line is complete and unparseable
{"op":"close","id":"sample0042","args":{"reason":"never reached"}}
`,
	}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	v := result.Voices[0]
	if v.LedgerIntentError == nil {
		t.Fatal("the malformed line must still be reported")
	}
	if len(v.LedgerApplied) != 1 || !v.LedgerApplied[0].Applied {
		t.Fatalf("expected the intent committed before the bad line to be applied, got %+v", v.LedgerApplied)
	}

	runner.mu.Lock()
	defer runner.mu.Unlock()
	found := false
	for _, c := range runner.comments {
		if c.id == "sample0042" && c.comment == "progress note" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the surviving intent was discarded rather than applied: %+v", runner.comments)
	}
	if len(runner.closed) != 0 {
		t.Fatalf("intents after the malformed line must not be applied, got %+v", runner.closed)
	}
}

func TestHire_LedgerBroker_IncompleteTailKeepsCommittedIntents(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &recordingBeadRunner{}
	opts.BeadRunner = runner

	launcher := &intentWritingLauncher{
		fakeLauncher: &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
		intents: `{"op":"comment-add","id":"sample0042","args":{"comment":"progress note"}}
{"op":"close","id":"peerrobots-ab`,
	}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	v := result.Voices[0]
	if !errors.Is(v.LedgerIntentError, bead.ErrIncompleteTail) {
		t.Fatalf("expected the uncommitted tail to be reported as such, got %v", v.LedgerIntentError)
	}
	if len(v.LedgerApplied) != 1 || !v.LedgerApplied[0].Applied {
		t.Fatalf("expected the committed intent to apply despite the partial tail, got %+v", v.LedgerApplied)
	}
}

func TestNormalizeHireOptions_LocalHireNeverDefaultsToBd(t *testing.T) {
	for mode, wantBd := range map[registry.LedgerMode]bool{
		registry.LedgerSharedBeads:           true,
		registry.LedgerSkippedInternalNoBead: false,
		registry.LedgerSkippedDevBuild:       false,
	} {
		opts := testHireOpts(t, gitTestRepo(t))
		opts.BeadRunner = nil
		opts.Build = &BuildRecord{Ledger: string(mode)}
		got, err := normalizeHireOptions(opts, true)
		if err != nil {
			t.Fatal(err)
		}
		if _, bd := got.BeadRunner.(bead.CLIRunner); bd != wantBd {
			t.Errorf("%s: runner %T", mode, got.BeadRunner)
		}
	}
}
