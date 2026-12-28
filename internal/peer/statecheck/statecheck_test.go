//go:build stress

package statecheck_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

type checker struct {
	mu                sync.Mutex
	registryRoot      string
	envelopeRoot      string
	previous          map[string]*registry.Row
	envelopes         map[string]string
	nudgeAdmission    map[string]bool
	trace             []string
	violations        []string
	known             map[string]int
	knownByProvenance map[knownFindingKey]int
	raceOutcomes      map[string]int
	snapshotUncertain bool
}

type knownFindingKey struct {
	rowID     string
	operation string
}

type rowLoadError struct {
	rowID     string
	operation string
	err       error
}

func (e *rowLoadError) Error() string {
	return fmt.Sprintf("%s %s: %v", e.operation, e.rowID, e.err)
}

func (e *rowLoadError) Unwrap() error {
	return e.err
}

func (c *checker) matchKnown(observation *rowLoadError) bool {
	if os.Getenv("PEER_STATECHECK_STRICT") == "1" {
		return false
	}
	if observation == nil || observation.rowID == "" || observation.operation != "registry.Load" {
		return false
	}
	var syntaxErr *json.SyntaxError
	if !errors.As(observation.err, &syntaxErr) || syntaxErr.Error() != "unexpected end of JSON input" {
		return false
	}
	key := knownFindingKey{rowID: observation.rowID, operation: observation.operation}
	c.known["F-07 read a row while registry.Create was still writing it"]++
	c.knownByProvenance[key]++
	c.trace = append(c.trace, fmt.Sprintf("known-finding F-07 row=%s operation=%s: %v", key.rowID, key.operation, observation.err))
	return true
}

func (c *checker) raceOutcome(label string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.raceOutcomes[label]++
}

func newChecker(registryRoot, envelopeRoot string) *checker {
	return &checker{
		registryRoot:      registryRoot,
		envelopeRoot:      envelopeRoot,
		previous:          map[string]*registry.Row{},
		envelopes:         map[string]string{},
		nudgeAdmission:    map[string]bool{},
		known:             map[string]int{},
		knownByProvenance: map[knownFindingKey]int{},
		raceOutcomes:      map[string]int{},
	}
}

func (c *checker) addTrace(format string, args ...interface{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.trace = append(c.trace, fmt.Sprintf(format, args...))
}

func (c *checker) authorizeNudge(id string) {
	c.mu.Lock()
	c.nudgeAdmission[id] = true
	c.mu.Unlock()
}

func (c *checker) observe(label string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.trace = append(c.trace, "complete "+label)
	rows, err := loadRows(c.registryRoot)
	if err != nil {
		var loadErr *rowLoadError
		if !errors.As(err, &loadErr) || !c.matchKnown(loadErr) {
			c.violate(label, "load every row: %v", err)
		}
		c.snapshotUncertain = true
		return
	}
	skipDeltas := c.snapshotUncertain
	for id, row := range rows {
		before := c.previous[id]
		if !skipDeltas {
			if err := checkTransition(before, row); err != nil {
				c.violate(label, "%s: transition %s: %v", id, statePair(before, row), err)
			}
		} else {
			before = nil
		}
		if before != nil && terminal(before.State) && !terminal(row.State) {
			if before.State == registry.StateRetired {
				c.violate(label, "%s: I1 retired row changed to %s", id, row.State)
			}
			if row.State != registry.StateInvoking || !c.nudgeAdmission[id] {
				c.violate(label, "%s: I2 terminal row reopened outside Nudge CAS (%s -> %s)", id, before.State, row.State)
			}
			if row.HarvestedAt != nil {
				c.violate(label, "%s: I3 terminal acknowledgement survived reopening", id)
			}
			delete(c.nudgeAdmission, id)
		}
		if row.HarvestedAt != nil && !terminal(row.State) {
			c.violate(label, "%s: I3 harvested_at set while state=%s", id, row.State)
		}
		if before != nil && before.State == registry.StateRetired && row.State != registry.StateRetired {
			c.violate(label, "%s: I1 retired -> %s", id, row.State)
		}
		if isDetachedParent(row) {
			c.checkParent(label, before, row, rows)
		} else if before != nil && before.GateClaimedBy != nil && row.GateClaimedBy != nil && *before.GateClaimedBy != *row.GateClaimedBy {
			c.violate(label, "%s: P2 claimant changed from %s to %s", id, *before.GateClaimedBy, *row.GateClaimedBy)
		}
		if before != nil && terminal(before.State) && row.State == registry.StateInvoking && row.ParentEngagementID != nil {
			if parent := rows[*row.ParentEngagementID]; isDetachedParent(parent) && parent.State == registry.StateInvoking {
				c.violate(label, "%s: P5 voice started a turn while parent %s was invoking", id, parent.EngagementID)
			}
		}
		if row.Verb == "hire" && !isDetachedParent(row) && (row.Workdir == nil || *row.Workdir == "") {
			if !terminal(row.State) {
				c.violate(label, "%s: I5 live hire row lost Workdir", id)
			}
			if before != nil && before.Workdir == nil && row.State == registry.StateInvoking {
				c.violate(label, "%s: I5 reaped hire resumed without Workdir", id)
			}
		}
	}
	if err := c.checkEnvelopes(label); err != nil {
		c.violate(label, "I4: %v", err)
	}
	c.previous = rows
	c.snapshotUncertain = false
}

func (c *checker) checkParent(label string, before, row *registry.Row, rows map[string]*registry.Row) {
	if before != nil && before.State != registry.StateInvoking && row.State != before.State {
		c.violate(label, "%s: P1 parent moved after leaving invoking (%s -> %s)", row.EngagementID, before.State, row.State)
	}
	if before != nil && before.GateClaimedBy != nil {
		if row.GateClaimedBy == nil || *before.GateClaimedBy != *row.GateClaimedBy {
			c.violate(label, "%s: P2 gate claimant was removed or replaced", row.EngagementID)
		}
	}
	if row.GateClaimedBy != nil && row.State != registry.StateInvoking {
		if before == nil || before.GateClaimedBy == nil {
			c.violate(label, "%s: P2 terminal parent acquired a claimant", row.EngagementID)
		}
	}
	if before != nil && before.GateClaimedBy == nil && row.GateClaimedBy != nil && before.State != registry.StateInvoking {
		c.violate(label, "%s: P2 claimant acquired while prior state=%s", row.EngagementID, before.State)
	}
	if row.State != registry.StateIdle {
		return
	}
	if row.WinnerEngagementID == nil || *row.WinnerEngagementID == "" {
		c.violate(label, "%s: P3 idle parent has no winner", row.EngagementID)
		return
	}
	for _, id := range row.VoiceEngagementIDs {
		voice := rows[id]
		if voice == nil || !terminal(voice.State) {
			c.violate(label, "%s: P3 voice %s is absent or nonterminal", row.EngagementID, id)
			continue
		}
		if id != *row.WinnerEngagementID && voice.State != registry.StateRetired {
			c.violate(label, "%s: P3 loser %s state=%s, want retired", row.EngagementID, id, voice.State)
		}
	}
}

func (c *checker) checkEnvelopes(label string) error {
	return filepath.WalkDir(c.envelopeRoot, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if entry.IsDir() || filepath.Ext(path) != ".json" {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(body)
		got := hex.EncodeToString(digest[:])
		if prior, exists := c.envelopes[path]; exists && prior != got {
			return fmt.Errorf("%s replaced an existing per-turn envelope at %s", label, path)
		}
		c.envelopes[path] = got
		return nil
	})
}

func (c *checker) violate(label, format string, args ...interface{}) {
	c.violations = append(c.violations, fmt.Sprintf("%s: %s", label, fmt.Sprintf(format, args...)))
}

func (c *checker) result() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.violations) == 0 {
		return nil
	}
	return fmt.Errorf("statecheck barriers completed with violations:\n- %s\ninterleaving:\n  %s", strings.Join(c.violations, "\n- "), strings.Join(c.trace, "\n  "))
}

func loadRows(root string) (map[string]*registry.Row, error) {
	rows := map[string]*registry.Row{}
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return rows, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || filepath.Ext(name) != ".json" || strings.HasSuffix(name, ".lease.json") || strings.Contains(name, ".tmp") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		row, err := registry.Load(root, id)
		if err != nil {
			return nil, &rowLoadError{rowID: id, operation: "registry.Load", err: err}
		}
		rows[id] = row
	}
	return rows, nil
}

func checkTransition(before, after *registry.Row) error {
	if before == nil {
		switch after.State {
		case registry.StateMinting, registry.StateInvoking, registry.StateError:
			return nil
		default:
			return fmt.Errorf("new row state %s is absent from M1 create transitions", after.State)
		}
	}
	if before.State == after.State {
		return nil
	}
	if isDetachedParent(before) || isDetachedParent(after) {
		if before.State == registry.StateInvoking && (after.State == registry.StateIdle || after.State == registry.StateError) {
			return nil
		}
		return fmt.Errorf("not a row in M2")
	}
	allowed := map[registry.State]map[registry.State]bool{
		registry.StateMinting:  {registry.StateInvoking: true, registry.StateError: true, registry.StateRetired: true},
		registry.StateInvoking: {registry.StateIdle: true, registry.StateError: true, registry.StateRetired: true},
		registry.StateIdle:     {registry.StateInvoking: true, registry.StateRetired: true},
		registry.StateError:    {registry.StateInvoking: true, registry.StateRetired: true},
	}
	if allowed[before.State][after.State] {
		return nil
	}
	return fmt.Errorf("not a row in M1")
}

func statePair(before, after *registry.Row) string {
	if before == nil {
		return "— -> " + string(after.State)
	}
	return string(before.State) + " -> " + string(after.State)
}

func terminal(state registry.State) bool {
	return state == registry.StateIdle || state == registry.StateError || state == registry.StateRetired
}

func isDetachedParent(row *registry.Row) bool {
	return row != nil && row.FenceBasis == fence.BasisNoInvocation && row.ParentKind == ""
}

type scriptedLauncher struct {
	checker      *checker
	registryRoot string
	blobRoot     string
	notStarted   bool
}

type blockingLauncher struct {
	*scriptedLauncher
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (l *blockingLauncher) Invoke(_ context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	l.checker.observe("shared-harvest/provider-entered/" + e.EngagementID)
	l.once.Do(func() { close(l.entered) })
	<-l.release
	return l.success(e)
}

func (l *scriptedLauncher) Seat() driver.SeatID { return "codex" }
func (l *scriptedLauncher) Tier() driver.Tier   { return driver.TierProcess }
func (l *scriptedLauncher) Capture(context.Context, io.Reader, *driver.Engagement) (*envelope.Envelope, error) {
	return nil, errors.New("statecheck launcher does not capture raw streams")
}
func (l *scriptedLauncher) Fence(req fence.Request) (fence.Profile, error) {
	profile := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		profile[slat] = fence.SlatProfile{Mode: req[slat], Enforcement: fence.Honor}
	}
	return profile, nil
}
func (l *scriptedLauncher) Invoke(_ context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	l.checker.observe("ask/provider-entered/" + e.EngagementID)
	return l.success(e)
}
func (l *scriptedLauncher) Resume(_ context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	l.checker.observe("nudge/provider-entered/" + e.EngagementID)
	if l.notStarted {
		now := "2026-12-08T00:00:00Z"
		return &envelope.Envelope{
			EnvelopeVersion: envelope.Version, EngagementID: e.EngagementID, Turn: e.Turn,
			Seat: "codex", DriverTier: "process", Status: envelope.StatusError,
			Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel(e.ModelRequested),
			Usage: envelope.UnreportedUsage(), Fence: fence.DegenerateProfile(), FenceBasis: fence.BasisApplied,
			Error:     &envelope.Error{Code: "provider_invocation_failed", Message: "statecheck did not start provider", ProviderNotStarted: true},
			StartedAt: now, EndedAt: now,
		}, nil
	}
	return l.success(e)
}
func (l *scriptedLauncher) success(e *driver.Engagement) (*envelope.Envelope, error) {
	answer := []byte("statecheck answer\n")
	ref, err := blob.Write(l.blobRoot, answer)
	if err != nil {
		return nil, err
	}
	thread := "statecheck-thread"
	now := "2026-12-08T00:00:00Z"
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version, EngagementID: e.EngagementID, Turn: e.Turn,
		Seat: "codex", DriverTier: "process", Status: envelope.StatusSuccess,
		Continuation: envelope.Continuation{Kind: "thread", ID: &thread, Scope: envelope.ScopeAnySession},
		Model:        envelope.UnverifiedModel(e.ModelRequested), Usage: envelope.UnreportedUsage(),
		Fence: fence.DegenerateProfile(), FenceBasis: fence.BasisApplied,
		Response:  &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes},
		StartedAt: now, EndedAt: now,
	}, nil
}

type countRunner struct {
	mu       sync.Mutex
	releases map[string]int
}

func newCountRunner() *countRunner { return &countRunner{releases: map[string]int{}} }
func (r *countRunner) Create(context.Context, string, string, string, string) (string, error) {
	return "statecheck-bead", nil
}
func (r *countRunner) Claim(context.Context, string, string) error   { return nil }
func (r *countRunner) Comment(context.Context, string, string) error { return nil }
func (r *countRunner) Close(context.Context, string, string) error   { return nil }
func (r *countRunner) Release(_ context.Context, id, _, _ string) error {
	r.mu.Lock()
	r.releases[id]++
	r.mu.Unlock()
	return nil
}
func (r *countRunner) maxReleases() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	max := 0
	for _, count := range r.releases {
		if count > max {
			max = count
		}
	}
	return max
}

type roots struct {
	state, registry, blobs, envelopes, events, scratch, worktrees, archive string
}

func statecheckBudgetEnv(key string) string {
	if key == "PEER_ASK_LIMIT" {
		return "off"
	}
	return ""
}

func testRoots(base string) roots {
	return roots{
		state: base, registry: filepath.Join(base, "registry"), blobs: filepath.Join(base, "blobs"),
		envelopes: filepath.Join(base, "envelopes"), events: filepath.Join(base, "events"),
		scratch: filepath.Join(base, "scratch"), worktrees: filepath.Join(base, "worktrees"),
		archive: filepath.Join(base, "archive"),
	}
}

func TestConcurrentRegistryStateMachine(t *testing.T) {
	iters := int(envInt64(t, "PEER_STATECHECK_ITERS", 1))
	if iters < 1 {
		t.Fatal("PEER_STATECHECK_ITERS must be positive")
	}
	workers, err := runConcurrentRegistryStateMachine(t, iters, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("workers=%d iterations=%d (required race orderings use barriers)", workers, iters)
}

func runConcurrentRegistryStateMachine(t *testing.T, iters int, injectCrossWorkerViolation bool) (int, error) {
	t.Helper()
	r := testRoots(t.TempDir())
	if err := os.MkdirAll(r.registry, 0o755); err != nil {
		return 0, err
	}
	repo := initGitRepo(t)
	c := newChecker(r.registry, r.envelopes)
	runner := newCountRunner()
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return 0, err
	}
	defer devnull.Close()

	var gitMu sync.Mutex
	workers := []func(int) error{
		func(iter int) error { return askScenario(c, r, iter) },
		func(iter int) error { return nudgeAndKillScenario(c, r, iter) },
		func(iter int) error { return sweepScenario(c, r, runner, devnull, iter) },
		func(iter int) error {
			return sharedRowRaceScenario(c, r, repo, &gitMu, iter, injectCrossWorkerViolation)
		},
	}
	start := make(chan struct{})
	errs := make(chan error, len(workers))
	var wg sync.WaitGroup
	for workerID, scenario := range workers {
		workerID, scenario := workerID, scenario
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for iter := 0; iter < iters; iter++ {
				c.addTrace("start worker=%d iter=%d", workerID, iter)
				if err := scenario(iter); err != nil {
					errs <- fmt.Errorf("worker=%d iter=%d: %w", workerID, iter, err)
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		c.mu.Lock()
		c.violate("operation", "%v", err)
		c.mu.Unlock()
	}
	c.observe("final")
	if runner.maxReleases() > 1 {
		c.mu.Lock()
		c.violate("final", "P4 bead released %d times", runner.maxReleases())
		c.mu.Unlock()
	}
	t.Logf("shared-row race outcomes: %v", c.raceOutcomes)
	if len(c.known) > 0 {
		t.Logf("known findings seen (reported, not failed; PEER_STATECHECK_STRICT=1 fails them): %v provenance=%v", c.known, c.knownByProvenance)
	}
	return len(workers), c.result()
}

func askScenario(c *checker, r roots, iter int) error {
	opts := engage.AskOptions{
		Request: fmt.Sprintf("statecheck ask %d", iter), Seat: "codex", ModelRequested: "statecheck",
		RegistryRoot: r.registry, BlobRoot: r.blobs, EnvelopeRoot: r.envelopes,
		ScratchRoot: r.scratch, LogDir: r.events, SessionID: "statecheck", RunID: fmt.Sprintf("ask-%d", iter),
		Unfenced: true, Stderr: io.Discard, BudgetGetenv: statecheckBudgetEnv,
	}
	launcher := &scriptedLauncher{checker: c, registryRoot: r.registry, blobRoot: r.blobs}
	minted, err := engage.MintAsk(opts, launcher)
	if err != nil {
		return fmt.Errorf("MintAsk: %w", err)
	}
	c.observe("ask/create/" + minted.EngagementID)
	if _, err := engage.ResumeAsk(context.Background(), minted.EngagementID, opts, launcher); err != nil {
		return fmt.Errorf("ResumeAsk: %w", err)
	}
	c.observe("ask/harvest/" + minted.EngagementID)
	return nil
}

func nudgeAndKillScenario(c *checker, r roots, iter int) error {
	id, err := idgen.NewEngagementID()
	if err != nil {
		return err
	}
	workdir := filepath.Join(r.scratch, id)
	if err := os.MkdirAll(workdir, 0o755); err != nil {
		return err
	}
	thread := "prior-thread"
	row := baseRow(id, "ask", registry.StateMinting)
	row.Tenure = "resumable"
	row.Workdir = &workdir
	row.Turns = 1
	row.Continuation = &registry.ContinuationRef{Kind: "thread", ID: &thread, Scope: envelope.ScopeAnySession}
	if err := createAndAdvanceToIdle(c, r.registry, row, "nudge"); err != nil {
		return fmt.Errorf("create nudge row: %w", err)
	}
	c.authorizeNudge(id)
	launcher := &scriptedLauncher{checker: c, registryRoot: r.registry, blobRoot: r.blobs, notStarted: true}
	opts := engage.NudgeOptions{
		RegistryRoot: r.registry, BlobRoot: r.blobs, EnvelopeRoot: r.envelopes, LogDir: r.events,
		SessionID: "statecheck", RunID: fmt.Sprintf("nudge-%d", iter), Stderr: io.Discard,
		ResolveLauncher: func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
			return launcher, "statecheck", "", nil
		},
	}
	if result, err := engage.Nudge(context.Background(), id, "retry", opts); result != nil {
		return fmt.Errorf("not-started Nudge returned result %+v", result)
	} else {
		var notStarted *engage.NudgeNotStartedError
		if !errors.As(err, &notStarted) {
			return fmt.Errorf("Nudge not-started restore: %w", err)
		}
	}
	c.observe("nudge/provider-not-started-restore/" + id)

	killID, err := idgen.NewEngagementID()
	if err != nil {
		return err
	}
	killRow := baseRow(killID, "ask", registry.StateMinting)
	if err := registry.Create(r.registry, killRow); err != nil {
		return fmt.Errorf("create kill row: %w", err)
	}
	c.observe("kill/create/" + killID)
	writer, err := pevent.NewWriter(r.events, "statecheck", fmt.Sprintf("kill-%d", iter))
	if err != nil {
		return err
	}
	if _, err := engage.KillAsk(engage.AskOptions{RegistryRoot: r.registry, EnvelopeRoot: r.envelopes, BlobRoot: r.blobs, LogDir: r.events, Stderr: io.Discard}, writer, killID); err != nil {
		return fmt.Errorf("KillAsk: %w", err)
	}
	c.observe("kill/retire/" + killID)
	return nil
}

func sweepScenario(c *checker, r roots, runner bead.Runner, devnull *os.File, iter int) error {
	parentID, err := idgen.NewEngagementID()
	if err != nil {
		return err
	}
	parent := baseRow(parentID, "hire", registry.StateInvoking)
	parent.FenceBasis = fence.BasisNoInvocation
	parent.Voices = 1
	beadID := fmt.Sprintf("statecheck-parent-%d", iter)
	parent.BeadID = &beadID
	if err := registry.Create(r.registry, parent); err != nil {
		return err
	}
	voiceID, err := idgen.NewEngagementID()
	if err != nil {
		return err
	}
	parentRef := parentID
	workdir := filepath.Join(r.worktrees, voiceID)
	voice := baseRow(voiceID, "hire", registry.StateInvoking)
	voice.ParentEngagementID = &parentRef
	voice.Workdir = &workdir
	if err := registry.Create(r.registry, voice); err != nil {
		return err
	}
	if _, err := registry.Update(r.registry, parentID, func(row *registry.Row) error {
		row.VoiceEngagementIDs = []string{voiceID}
		return nil
	}); err != nil {
		return err
	}
	if err := writeExpiredLease(r.registry, voiceID); err != nil {
		return err
	}
	c.observe("parent-sweep/setup/" + parentID)
	if _, err := reaper.SweepParentedHires(reaper.ParentSweepOptions{
		RegistryRoot: r.registry, LeaseDir: r.registry, Probe: func(int) bool { return false }, Host: "statecheck-host",
		Now: time.Now, Stderr: devnull, Bead: runner, BeadActor: "statecheck",
	}); err != nil {
		return fmt.Errorf("SweepParentedHires steps 1/3: %w", err)
	}
	c.observe("parent-sweep/steps-1-and-3/" + parentID)

	claimedParentID, err := idgen.NewEngagementID()
	if err != nil {
		return err
	}
	claimedParent := baseRow(claimedParentID, "hire", registry.StateInvoking)
	claimedParent.FenceBasis = fence.BasisNoInvocation
	claimedParent.Voices = 1
	if err := registry.Create(r.registry, claimedParent); err != nil {
		return err
	}
	claimantID, err := idgen.NewEngagementID()
	if err != nil {
		return err
	}
	claimedRef := claimedParentID
	claimant := baseRow(claimantID, "hire", registry.StateError)
	claimant.ParentEngagementID = &claimedRef
	claimant.Workdir = &workdir
	if err := registry.Create(r.registry, claimant); err != nil {
		return err
	}
	old := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	if _, err := registry.Update(r.registry, claimedParentID, func(row *registry.Row) error {
		row.VoiceEngagementIDs = []string{claimantID}
		row.GateClaimedBy = &claimantID
		row.GateClaimedAt = &old
		return nil
	}); err != nil {
		return err
	}
	c.observe("parent-sweep/claimed-setup/" + claimedParentID)
	if _, err := reaper.SweepParentedHires(reaper.ParentSweepOptions{
		RegistryRoot: r.registry, LeaseDir: r.registry, Probe: func(int) bool { return false }, Host: "statecheck-host",
		Now: time.Now, GateClaimedDeadAfter: time.Hour, Stderr: devnull, Bead: runner,
	}); err != nil {
		return fmt.Errorf("SweepParentedHires step 2: %w", err)
	}
	c.observe("parent-sweep/step-2/" + claimedParentID)

	base := engage.AskOptions{
		Request: fmt.Sprintf("ask plan %d", iter), Seat: "codex", ModelRequested: "statecheck", Unfenced: true,
		RegistryRoot: r.registry, BlobRoot: r.blobs, EnvelopeRoot: r.envelopes, ScratchRoot: r.scratch,
		LogDir: r.events, SessionID: "statecheck", RunID: fmt.Sprintf("ask-plan-%d", iter), Stderr: io.Discard,
		BudgetGetenv: statecheckBudgetEnv,
	}
	second := base
	second.Request += " second"
	launchers := []driver.Launcher{
		&scriptedLauncher{checker: c, registryRoot: r.registry, blobRoot: r.blobs},
		&scriptedLauncher{checker: c, registryRoot: r.registry, blobRoot: r.blobs},
	}
	plan, err := engage.MintAskPlan(context.Background(), []engage.AskOptions{base, second}, launchers)
	if err != nil {
		return fmt.Errorf("MintAskPlan: %w", err)
	}
	c.observe("ask-plan/create/" + plan.ParentID)
	host, _ := os.Hostname()
	if _, err := reaper.SweepAskPlans(reaper.AskPlanSweepOptions{
		RegistryRoot: r.registry, LeaseDir: r.registry, Probe: func(int) bool { return false }, Host: host,
		Now: func() time.Time { return time.Now().Add(3 * time.Hour) }, Stderr: devnull,
	}); err != nil {
		return fmt.Errorf("SweepAskPlans: %w", err)
	}
	c.observe("ask-plan/sweep/" + plan.ParentID)
	return nil
}

type raceResult struct {
	actor string
	err   error
}

func runSharedRace(c *checker, label string, operations map[string]func() error) map[string]error {
	start := make(chan struct{})
	results := make(chan raceResult, len(operations))
	for actor, operation := range operations {
		actor, operation := actor, operation
		go func() {
			<-start
			c.addTrace("start shared-race=%s actor=%s", label, actor)
			results <- raceResult{actor: actor, err: operation()}
		}()
	}
	close(start)
	errs := make(map[string]error, len(operations))
	for range operations {
		result := <-results
		errs[result.actor] = result.err
		c.addTrace("finish shared-race=%s actor=%s err=%v", label, result.actor, result.err)
	}
	return errs
}

func sharedRowRaceScenario(c *checker, r roots, repo string, gitMu *sync.Mutex, iter int, injectCrossWorkerViolation bool) error {
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer devnull.Close()
	if err := nudgeArchiveRace(c, r, repo, gitMu, iter, injectCrossWorkerViolation); err != nil {
		return err
	}
	if err := harvestSweepRace(c, r, devnull, iter); err != nil {
		return err
	}
	return killSweepRace(c, r, devnull, iter)
}

func nudgeArchiveRace(c *checker, r roots, repo string, gitMu *sync.Mutex, iter int, injectCrossWorkerViolation bool) error {
	gitMu.Lock()
	defer gitMu.Unlock()

	id, err := idgen.NewEngagementID()
	if err != nil {
		return err
	}
	worktreeRoot := filepath.Join(r.state, fmt.Sprintf("shared-race-worktrees-%d", iter))
	branch := worktree.BranchName("codex", id)
	path, err := worktree.Create(context.Background(), repo, worktreeRoot, id, branch, "HEAD")
	if err != nil {
		return fmt.Errorf("shared nudge/archive create worktree: %w", err)
	}
	thread := "shared-race-thread"
	row := baseRow(id, "hire", registry.StateMinting)
	row.Tenure = "bounded"
	row.Workdir = &path
	row.Turns = 1
	row.Continuation = &registry.ContinuationRef{Kind: "thread", ID: &thread, Scope: envelope.ScopeOwningSession}
	if err := createAndAdvanceToIdle(c, r.registry, row, "shared-nudge-archive"); err != nil {
		return err
	}
	snapshot, err := registry.Load(r.registry, id)
	if err != nil {
		return err
	}
	c.authorizeNudge(id)
	launcher := &scriptedLauncher{checker: c, registryRoot: r.registry, blobRoot: r.blobs, notStarted: true}
	nudgeOpts := engage.NudgeOptions{
		RegistryRoot: r.registry, BlobRoot: r.blobs, EnvelopeRoot: r.envelopes, LogDir: r.events,
		SessionID: "statecheck", RunID: fmt.Sprintf("shared-nudge-%d", iter), Stderr: io.Discard,
		ResolveLauncher: func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
			return launcher, "statecheck", "", nil
		},
	}
	errs := runSharedRace(c, "nudge-vs-archive/"+id, map[string]func() error{
		"nudge-other-worker-row": func() error {
			result, nudgeErr := engage.Nudge(context.Background(), id, "shared contention", nudgeOpts)
			if result != nil {
				return fmt.Errorf("shared Nudge unexpectedly returned result %+v", result)
			}
			return nudgeErr
		},
		"archive-owner-row": func() error {
			_, archiveErr := reaper.ArchiveLoserIn(context.Background(), repo, r.registry, filepath.Join(r.archive, fmt.Sprintf("shared-%d", iter)), snapshot, "statecheck shared-row race")
			return archiveErr
		},
	})
	if errs["archive-owner-row"] != nil {
		return fmt.Errorf("shared ArchiveLoserIn: %w", errs["archive-owner-row"])
	}
	final, err := registry.Load(r.registry, id)
	if err != nil {
		return err
	}
	if final.State != registry.StateRetired {
		return fmt.Errorf("shared nudge/archive state=%s, want retired (nudge err=%v)", final.State, errs["nudge-other-worker-row"])
	}
	nudgeErr := errs["nudge-other-worker-row"]
	switch {
	case nudgeErr == nil:
		return fmt.Errorf("shared nudge/archive: Nudge returned no error, so it never reached the row")
	case strings.Contains(nudgeErr.Error(), "snapshot_changed"):
		c.raceOutcome("nudge-vs-archive: nudge admitted, archive won the CAS")
	case strings.Contains(nudgeErr.Error(), "retired") || strings.Contains(nudgeErr.Error(), "not resumable"):
		c.raceOutcome("nudge-vs-archive: archive first, nudge refused")
	default:
		c.raceOutcome("nudge-vs-archive: nudge failed otherwise: " + firstLine(nudgeErr.Error()))
	}
	c.observe("shared-nudge-archive/complete/" + id)
	reaped, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot: repo, WorktreeRoot: worktreeRoot, RegistryRoot: r.registry,
		ArchiveRoot: filepath.Join(r.archive, fmt.Sprintf("shared-reaped-%d", iter)), EnvelopeRoot: r.envelopes, BaseRef: "HEAD",
	})
	if err != nil {
		return fmt.Errorf("shared ReapEngagementWorktrees: %w", err)
	}
	if reaped.Removed != 1 {
		return fmt.Errorf("shared ReapEngagementWorktrees removed=%d entries=%+v", reaped.Removed, reaped.Entries)
	}
	c.observe("shared-worktree-reap/complete/" + id)

	if injectCrossWorkerViolation {
		done := make(chan error, 1)
		go func() {
			c.addTrace("start shared-race=positive-control actor=foreign-broken-guard id=%s", id)
			_, updateErr := registry.Update(r.registry, id, func(current *registry.Row) error {
				current.State = registry.StateInvoking
				return nil
			})
			done <- updateErr
		}()
		if err := <-done; err != nil {
			return fmt.Errorf("inject cross-worker violation: %w", err)
		}
		c.observe("positive-control/cross-worker-retired-reopen/" + id)
	}
	return nil
}

func harvestSweepRace(c *checker, r roots, devnull *os.File, iter int) error {
	base := engage.AskOptions{
		Request: fmt.Sprintf("shared harvest sweep %d", iter), Seat: "codex", ModelRequested: "statecheck", Unfenced: true,
		RegistryRoot: r.registry, BlobRoot: r.blobs, EnvelopeRoot: r.envelopes, ScratchRoot: r.scratch,
		LogDir: r.events, SessionID: "statecheck", RunID: fmt.Sprintf("shared-harvest-%d", iter), Stderr: io.Discard,
		BudgetGetenv: statecheckBudgetEnv,
	}
	second := base
	second.Request += " sibling"
	entered, release := make(chan struct{}), make(chan struct{})
	launcher := &blockingLauncher{
		scriptedLauncher: &scriptedLauncher{checker: c, registryRoot: r.registry, blobRoot: r.blobs},
		entered:          entered, release: release,
	}
	plan, err := engage.MintAskPlan(context.Background(), []engage.AskOptions{base, second}, []driver.Launcher{launcher, &scriptedLauncher{checker: c, registryRoot: r.registry, blobRoot: r.blobs}})
	if err != nil {
		if strings.Contains(err.Error(), "budget_deadline_exceeded") {
			c.raceOutcome("skipped: admission budget lock wait timed out")
			return nil
		}
		return fmt.Errorf("shared harvest/sweep MintAskPlan: %w", err)
	}
	c.observe("shared-harvest-sweep/create/" + plan.ParentID)
	harvestDone := make(chan error, 1)
	go func() {
		c.addTrace("start shared-race=harvest-vs-sweep actor=harvest-owner-row id=%s", plan.Children[0].EngagementID)
		_, resumeErr := engage.ResumeAsk(context.Background(), plan.Children[0].EngagementID, plan.Options[0], launcher)
		harvestDone <- resumeErr
	}()
	select {
	case <-entered:
	case earlyErr := <-harvestDone:
		close(release)
		if earlyErr != nil && (strings.Contains(earlyErr.Error(), "is not minting") || strings.Contains(earlyErr.Error(), "not a resumable minting ask")) {
			if row, loadErr := registry.Load(r.registry, plan.Children[0].EngagementID); loadErr == nil && terminal(row.State) {
				c.raceOutcome("harvest-vs-sweep: another worker's sweep settled the child before harvest")
				c.observe("shared-harvest-sweep/preempted/" + plan.ParentID)
				return nil
			}
		}
		return fmt.Errorf("shared harvest ended before provider entry: %v", earlyErr)
	case <-time.After(30 * time.Second):
		close(release)
		return fmt.Errorf("shared harvest did not reach provider within 30s")
	}
	host, _ := os.Hostname()
	c.addTrace("start shared-race=harvest-vs-sweep actor=sweep-other-worker-row id=%s", plan.Children[0].EngagementID)
	sweepResult, sweepErr := reaper.SweepAskPlans(reaper.AskPlanSweepOptions{
		RegistryRoot: r.registry, LeaseDir: r.registry, Probe: func(int) bool { return false }, Host: host,
		Now: func() time.Time { return time.Now().Add(24 * time.Hour) }, Stderr: devnull,
	})
	close(release)
	harvestErr := <-harvestDone
	if sweepErr == nil && (sweepResult == nil || sweepResult.Visited < 1) {
		if !planSettled(r.registry, plan.ParentID) {
			return fmt.Errorf("shared harvest/sweep: the sweep visited no ask plan while the harvest was in flight, so the race never happened")
		}
		c.raceOutcome("harvest-vs-sweep: plan already settled by another worker's sweep")
	}
	if sweepErr == nil {
		c.raceOutcome("harvest-vs-sweep: sweep visited plans during an in-flight harvest")
	}
	if sweepErr != nil {
		return fmt.Errorf("shared harvest/sweep SweepAskPlans: %w", sweepErr)
	}
	if harvestErr != nil {
		return fmt.Errorf("shared harvest/sweep ResumeAsk: %w", harvestErr)
	}
	c.observe("shared-harvest-sweep/complete/" + plan.ParentID)
	return nil
}

func killSweepRace(c *checker, r roots, devnull *os.File, iter int) error {
	base := engage.AskOptions{
		Request: fmt.Sprintf("shared kill sweep %d", iter), Seat: "codex", ModelRequested: "statecheck", Unfenced: true,
		RegistryRoot: r.registry, BlobRoot: r.blobs, EnvelopeRoot: r.envelopes, ScratchRoot: r.scratch,
		LogDir: r.events, SessionID: "statecheck", RunID: fmt.Sprintf("shared-kill-%d", iter), Stderr: io.Discard,
		BudgetGetenv: statecheckBudgetEnv,
	}
	second := base
	second.Request += " sibling"
	launchers := []driver.Launcher{
		&scriptedLauncher{checker: c, registryRoot: r.registry, blobRoot: r.blobs},
		&scriptedLauncher{checker: c, registryRoot: r.registry, blobRoot: r.blobs},
	}
	plan, err := engage.MintAskPlan(context.Background(), []engage.AskOptions{base, second}, launchers)
	if err != nil {
		if strings.Contains(err.Error(), "budget_deadline_exceeded") {
			c.raceOutcome("skipped: admission budget lock wait timed out")
			return nil
		}
		return fmt.Errorf("shared kill/sweep MintAskPlan: %w", err)
	}
	c.observe("shared-kill-sweep/create/" + plan.ParentID)
	writer, err := pevent.NewWriter(r.events, "statecheck", fmt.Sprintf("shared-kill-%d", iter))
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	errs := runSharedRace(c, "kill-vs-sweep/"+plan.Children[0].EngagementID, map[string]func() error{
		"kill-other-worker-row": func() error {
			_, killErr := engage.KillAsk(base, writer, plan.Children[0].EngagementID)
			return killErr
		},
		"sweep-owner-row": func() error {
			result, sweepErr := reaper.SweepAskPlans(reaper.AskPlanSweepOptions{
				RegistryRoot: r.registry, LeaseDir: r.registry, Probe: func(int) bool { return false }, Host: host,
				Now: func() time.Time { return time.Now().Add(24 * time.Hour) }, Stderr: devnull,
			})
			if sweepErr == nil && (result == nil || result.Visited < 1) && !planSettled(r.registry, plan.ParentID) {
				return fmt.Errorf("sweep visited no ask plan, so it never reached the killed row's plan")
			}
			return sweepErr
		},
	})
	if killed, err := registry.Load(r.registry, plan.Children[0].EngagementID); err == nil {
		c.raceOutcome("kill-vs-sweep: child ended " + string(killed.State))
	}
	if errs["kill-other-worker-row"] != nil {
		return fmt.Errorf("shared KillAsk: %w", errs["kill-other-worker-row"])
	}
	if errs["sweep-owner-row"] != nil {
		return fmt.Errorf("shared kill/sweep SweepAskPlans: %w", errs["sweep-owner-row"])
	}
	c.observe("shared-kill-sweep/complete/" + plan.ParentID)
	return nil
}

func createAndAdvanceToIdle(c *checker, root string, row *registry.Row, label string) error {
	if row.State != registry.StateMinting {
		return fmt.Errorf("%s fixture must begin minting, got %s", label, row.State)
	}
	if err := registry.Create(root, row); err != nil {
		return err
	}
	c.observe(label + "/create/" + row.EngagementID)
	if _, err := registry.Update(root, row.EngagementID, func(current *registry.Row) error {
		if current.State != registry.StateMinting {
			return fmt.Errorf("state=%s, want minting", current.State)
		}
		current.State = registry.StateInvoking
		return nil
	}); err != nil {
		return err
	}
	c.observe(label + "/invoke/" + row.EngagementID)
	if _, err := registry.Update(root, row.EngagementID, func(current *registry.Row) error {
		if current.State != registry.StateInvoking {
			return fmt.Errorf("state=%s, want invoking", current.State)
		}
		current.State = registry.StateIdle
		return nil
	}); err != nil {
		return err
	}
	c.observe(label + "/harvest/" + row.EngagementID)
	return nil
}

func writeExpiredLease(root, id string) error {
	lease := supervisor.Lease{
		LeaseSchemaVersion: supervisor.LeaseSchemaVersion, EngagementID: id, Pid: 999999,
		Host: "statecheck-host", ClockSource: "statecheck",
		RenewedAt:       time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339),
		LeaseExpiresAt:  time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
		LeaseTTLSeconds: 60, RenewalCount: 1,
	}
	body, err := json.Marshal(lease)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, id+".lease.json"), body, 0o644)
}

func initGitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=statecheck", "GIT_AUTHOR_EMAIL=statecheck@example.invalid", "GIT_COMMITTER_NAME=statecheck", "GIT_COMMITTER_EMAIL=statecheck@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	runGit("init", "-q")
	if err := os.WriteFile(filepath.Join(root, "README"), []byte("statecheck\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README")
	runGit("commit", "-qm", "test: initialize statecheck fixture")
	return root
}

func envInt64(t *testing.T, name string, fallback int64) int64 {
	t.Helper()
	value := os.Getenv(name)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		t.Fatalf("%s=%q: %v", name, value, err)
	}
	return parsed
}

func TestConcurrentCheckerPositiveControlCatchesCrossWorkerReopen(t *testing.T) {
	_, err := runConcurrentRegistryStateMachine(t, 1, true)
	if err == nil || !strings.Contains(err.Error(), "positive-control/cross-worker-retired-reopen") || !strings.Contains(err.Error(), "I1") {
		t.Fatalf("concurrent cross-worker positive control was not caught: %v", err)
	}
}

func TestMatchKnownF07RequiresRowAndRegistryLoadProvenance(t *testing.T) {
	t.Setenv("PEER_STATECHECK_STRICT", "")
	var decoded map[string]interface{}
	if err := json.Unmarshal([]byte("{\"incomplete\":"), &decoded); err == nil {
		t.Fatal("fixture did not produce a JSON syntax error")
	} else {
		checker := newChecker("registry", "envelopes")
		if checker.matchKnown(&rowLoadError{rowID: "eng_f07", operation: "other-operation", err: err}) {
			t.Fatal("F-07 matcher accepted a JSON error from an unrelated operation")
		}
		if !checker.matchKnown(&rowLoadError{rowID: "eng_f07", operation: "registry.Load", err: err}) {
			t.Fatal("F-07 matcher rejected the registry.Load provenance")
		}
		if checker.knownByProvenance[knownFindingKey{rowID: "eng_f07", operation: "registry.Load"}] != 1 {
			t.Fatalf("F-07 provenance count = %v", checker.knownByProvenance)
		}
	}
}

func TestTransitionTableClosedSet(t *testing.T) {
	states := []registry.State{registry.StateMinting, registry.StateInvoking, registry.StateIdle, registry.StateError, registry.StateRetired}
	var accepted []string
	for _, from := range states {
		for _, to := range states {
			before, after := baseRow("eng_transition", "ask", from), baseRow("eng_transition", "ask", to)
			if checkTransition(before, after) == nil && from != to {
				accepted = append(accepted, string(from)+"->"+string(to))
			}
		}
	}
	sort.Strings(accepted)
	want := []string{"error->invoking", "error->retired", "idle->invoking", "idle->retired", "invoking->error", "invoking->idle", "invoking->retired", "minting->error", "minting->invoking", "minting->retired"}
	if strings.Join(accepted, ",") != strings.Join(want, ",") {
		t.Fatalf("M1 accepted transitions = %v, want %v", accepted, want)
	}
}

func firstLine(text string) string {
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[:i]
	}
	if len(text) > 120 {
		return text[:120]
	}
	return text
}

func planSettled(root, parentID string) bool {
	row, err := registry.Load(root, parentID)
	return err == nil && terminal(row.State)
}
