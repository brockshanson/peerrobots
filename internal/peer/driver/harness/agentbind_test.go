package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

func TestAgentBind_BindAndLookupRoundTrip(t *testing.T) {
	root := filepath.Join(t.TempDir(), "agentbind")
	if err := Bind(root, "sess-1", "agent-a", "nester", "eng_a"); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	got, err := Lookup(root, "sess-1", "agent-a")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if got != "eng_a" {
		t.Fatalf("Lookup = %q, want eng_a", got)
	}
	miss, err := Lookup(root, "sess-1", "agent-unknown")
	if err != nil {
		t.Fatalf("Lookup (miss): %v", err)
	}
	if miss != "" {
		t.Fatalf("Lookup (miss) = %q, want empty", miss)
	}
}

func TestAgentBind_RefusesALinkedLog(t *testing.T) {
	t.Setenv("PEERROBOTS_DIR", t.TempDir())
	root, outside := stateroot.Path("harness"), filepath.Join(t.TempDir(), "none")
	path := agentBindPath(root, "s1")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Skip(err)
	}
	var linked *stateroot.LinkedError
	if err := Bind(root, "s1", "a1", "worker", "eng_1"); !errors.As(err, &linked) {
		t.Errorf("got %v", err)
	}
	if _, err := os.Lstat(outside); !os.IsNotExist(err) {
		t.Errorf("a file outside: %v", err)
	}
}

func TestAgentBind_ResolveViaPendingFIFO(t *testing.T) {
	tmp := t.TempDir()
	bindRoot := filepath.Join(tmp, "agentbind")
	pendingRoot := filepath.Join(tmp, "pending")

	if err := enqueuePending(pendingRoot, "sess-1", PendingEntry{
		EngagementID: "eng_nester_1",
		SubagentType: "nester",
		HarvestPath:  "/tmp/h1",
		MintedAt:     "2026-08-08T00:00:00Z",
	}); err != nil {
		t.Fatalf("enqueuePending: %v", err)
	}

	resolved, _, err := resolveAgentBinding(bindRoot, pendingRoot, "sess-1", "agent-nester-1", "nester")
	if err != nil {
		t.Fatalf("resolveAgentBinding: %v", err)
	}
	if resolved != "eng_nester_1" {
		t.Fatalf("resolveAgentBinding = %q, want eng_nester_1", resolved)
	}

	entries, err := peekPending(pendingRoot, "sess-1")
	if err != nil {
		t.Fatalf("peekPending: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected the pending entry to remain after resolve, got %d entries", len(entries))
	}

	again, _, err := resolveAgentBinding(bindRoot, pendingRoot, "sess-1", "agent-nester-1", "nester")
	if err != nil {
		t.Fatalf("resolveAgentBinding (again): %v", err)
	}
	if again != "eng_nester_1" {
		t.Fatalf("resolveAgentBinding (again) = %q, want eng_nester_1", again)
	}
}

func TestAgentBind_T7_ConcurrentSameTypeLaunchesCanBindWrong(t *testing.T) {
	tmp := t.TempDir()
	bindRoot := filepath.Join(tmp, "agentbind")
	pendingRoot := filepath.Join(tmp, "pending")

	if err := enqueuePending(pendingRoot, "sess-race", PendingEntry{
		EngagementID: "eng_nester_A",
		SubagentType: "nester",
		HarvestPath:  "/tmp/hA",
		MintedAt:     "2026-08-08T00:00:00Z",
	}); err != nil {
		t.Fatalf("enqueuePending A: %v", err)
	}
	if err := enqueuePending(pendingRoot, "sess-race", PendingEntry{
		EngagementID: "eng_nester_B",
		SubagentType: "nester",
		HarvestPath:  "/tmp/hB",
		MintedAt:     "2026-08-08T00:00:01Z",
	}); err != nil {
		t.Fatalf("enqueuePending B: %v", err)
	}

	boundToB, _, err := resolveAgentBinding(bindRoot, pendingRoot, "sess-race", "agent-nester-B", "nester")
	if err != nil {
		t.Fatalf("resolveAgentBinding (B first): %v", err)
	}
	if boundToB != "eng_nester_A" {
		t.Fatalf("documented-limitation assertion failed: expected agent-nester-B to be WRONGLY bound to the oldest pending entry eng_nester_A (got %q) — if this now returns eng_nester_B, the FIFO-on-type limitation this test documents no longer reproduces and the doc comments in agentbind.go need revisiting, not this assertion loosened silently", boundToB)
	}

	boundToA, _, err := resolveAgentBinding(bindRoot, pendingRoot, "sess-race", "agent-nester-A", "nester")
	if err != nil {
		t.Fatalf("resolveAgentBinding (A second): %v", err)
	}
	if boundToA != "eng_nester_B" {
		t.Fatalf("expected agent-nester-A to receive the remaining (also wrong) entry eng_nester_B, got %q", boundToA)
	}
}

func TestAgentBind_ClaimEngagement_IsExclusive(t *testing.T) {
	root := filepath.Join(t.TempDir(), "agentbind")

	first, err := claimEngagement(root, "sess-1", "eng_1")
	if err != nil {
		t.Fatalf("claimEngagement (first): %v", err)
	}
	if !first {
		t.Fatalf("claimEngagement (first) = false, want true")
	}

	second, err := claimEngagement(root, "sess-1", "eng_1")
	if err != nil {
		t.Fatalf("claimEngagement (second): %v", err)
	}
	if second {
		t.Fatalf("claimEngagement (second) = true, want false (already claimed)")
	}

	other, err := claimEngagement(root, "sess-1", "eng_2")
	if err != nil {
		t.Fatalf("claimEngagement (other id): %v", err)
	}
	if !other {
		t.Fatalf("claimEngagement (other id) = false, want true")
	}

	if err := releaseEngagementClaim(root, "sess-1", "eng_1"); err != nil {
		t.Fatalf("releaseEngagementClaim: %v", err)
	}
	reclaimed, err := claimEngagement(root, "sess-1", "eng_1")
	if err != nil {
		t.Fatalf("claimEngagement (after release): %v", err)
	}
	if !reclaimed {
		t.Fatalf("claimEngagement (after release) = false, want true — release should free the id to be claimed again")
	}
}

func TestAgentBind_ClaimEngagement_RetriesDeletePendingAccessDenied(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claim")
	deletePending := errors.New("simulated Windows delete-pending access denied")
	calls := 0

	claimed, err := claimEngagementWithOpener(path, func(name string, flag int, perm os.FileMode) (*os.File, error) {
		calls++
		if calls == 1 {
			return nil, &os.PathError{Op: "open", Path: name, Err: deletePending}
		}
		return os.OpenFile(name, flag, perm)
	}, func(err error) bool {
		return errors.Is(err, deletePending)
	})
	if err != nil {
		t.Fatalf("claimEngagementWithOpener: %v", err)
	}
	if !claimed {
		t.Fatal("claimEngagementWithOpener = false, want true after delete-pending access clears")
	}
	if calls != 2 {
		t.Fatalf("opener calls = %d, want 2 (one transient access denial, then claim)", calls)
	}
}

func TestAgentBind_ClaimEngagement_ReturnsRetryableErrorAfterLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claim")
	deletePending := errors.New("simulated Windows delete-pending access denied")
	calls := 0

	claimed, err := claimEngagementWithOpener(path, func(name string, flag int, perm os.FileMode) (*os.File, error) {
		calls++
		return nil, &os.PathError{Op: "open", Path: name, Err: deletePending}
	}, func(err error) bool {
		return errors.Is(err, deletePending)
	})
	if claimed {
		t.Fatal("claimEngagementWithOpener = true, want false after retry limit")
	}
	if !errors.Is(err, deletePending) {
		t.Fatalf("claimEngagementWithOpener error = %v, want delete-pending access denied", err)
	}
	if calls < 2 {
		t.Fatalf("opener calls = %d, want retry before returning the capped error", calls)
	}
}

func TestAgentBind_ConcurrentDistinctAgents_NeverShareAnEngagement(t *testing.T) {
	tmp := t.TempDir()
	bindRoot := filepath.Join(tmp, "agentbind")
	pendingRoot := filepath.Join(tmp, "pending")
	const N = 8

	for i := 0; i < N; i++ {
		if err := enqueuePending(pendingRoot, "sess-tb", PendingEntry{
			EngagementID: fmt.Sprintf("eng_%02d", i),
			SubagentType: "nester",
		}); err != nil {
			t.Fatalf("seed enqueue %d: %v", i, err)
		}
	}

	var wg sync.WaitGroup
	results := make([]string, N)
	errs := make([]error, N)
	start := make(chan struct{})
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			agentID := fmt.Sprintf("agent-%02d", idx)
			id, _, err := resolveAgentBinding(bindRoot, pendingRoot, "sess-tb", agentID, "nester")
			results[idx] = id
			errs[idx] = err
		}(i)
	}
	close(start)
	wg.Wait()

	seenEng := map[string]bool{}
	for i, id := range results {
		if errs[i] != nil {
			t.Fatalf("resolveAgentBinding goroutine %d: %v", i, errs[i])
		}
		if id == "" {
			t.Fatalf("resolveAgentBinding goroutine %d returned empty id", i)
		}
		if seenEng[id] {
			t.Fatalf("engagement %s was bound to more than one agent_id — the sample0122 defect", id)
		}
		seenEng[id] = true
	}

	seenAgent := map[string]bool{}
	for i := 0; i < N; i++ {
		agentID := fmt.Sprintf("agent-%02d", i)
		got, err := Lookup(bindRoot, "sess-tb", agentID)
		if err != nil {
			t.Fatalf("Lookup(%s): %v", agentID, err)
		}
		if got == "" {
			t.Fatalf("Lookup(%s) = empty, want a bound engagement", agentID)
		}
		if seenAgent[got] {
			t.Fatalf("bind file has engagement %s appearing for more than one agent_id", got)
		}
		seenAgent[got] = true
	}

	entries, err := peekPending(pendingRoot, "sess-tb")
	if err != nil {
		t.Fatalf("peekPending: %v", err)
	}
	if len(entries) != N {
		t.Fatalf("expected all %d pending entries to remain (resolveAgentBinding must not consume), got %d", N, len(entries))
	}
}

func TestAgentBind_ConcurrentSameAgentID_BindsOnce(t *testing.T) {
	tmp := t.TempDir()
	bindRoot := filepath.Join(tmp, "agentbind")
	pendingRoot := filepath.Join(tmp, "pending")

	if err := enqueuePending(pendingRoot, "sess-tc", PendingEntry{EngagementID: "eng_1", SubagentType: "nester"}); err != nil {
		t.Fatalf("enqueue eng_1: %v", err)
	}
	if err := enqueuePending(pendingRoot, "sess-tc", PendingEntry{EngagementID: "eng_2", SubagentType: "nester"}); err != nil {
		t.Fatalf("enqueue eng_2: %v", err)
	}

	const K = 4
	var wg sync.WaitGroup
	results := make([]string, K)
	errs := make([]error, K)
	start := make(chan struct{})
	for i := 0; i < K; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			id, _, err := resolveAgentBinding(bindRoot, pendingRoot, "sess-tc", "agent-shared", "nester")
			results[idx] = id
			errs[idx] = err
		}(i)
	}
	close(start)
	wg.Wait()

	want := results[0]
	if want == "" {
		t.Fatalf("resolveAgentBinding goroutine 0 returned empty id")
	}
	for i, id := range results {
		if errs[i] != nil {
			t.Fatalf("resolveAgentBinding goroutine %d: %v", i, errs[i])
		}
		if id != want {
			t.Fatalf("goroutine %d resolved to %q, want %q (all racers for the same agent_id must converge)", i, id, want)
		}
	}

	count := 0
	bound, err := boundEngagementIDs(bindRoot, "sess-tc")
	if err != nil {
		t.Fatalf("boundEngagementIDs: %v", err)
	}
	for eng := range bound {
		if eng == want {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly one bound line for %q, boundEngagementIDs shows %d", want, count)
	}

	other := "eng_1"
	if want == "eng_1" {
		other = "eng_2"
	}
	got, _, err := resolveAgentBinding(bindRoot, pendingRoot, "sess-tc", "agent-fresh", "nester")
	if err != nil {
		t.Fatalf("resolveAgentBinding (fresh agent): %v", err)
	}
	if got != other {
		t.Fatalf("resolveAgentBinding (fresh agent) = %q, want the surviving entry %q", got, other)
	}
}

func TestAgentBind_ClaimLeak_FallsBackRatherThanColliding(t *testing.T) {
	tmp := t.TempDir()
	bindRoot := filepath.Join(tmp, "agentbind")
	pendingRoot := filepath.Join(tmp, "pending")

	if err := enqueuePending(pendingRoot, "sess-td", PendingEntry{EngagementID: "eng_1", SubagentType: "nester"}); err != nil {
		t.Fatalf("enqueue eng_1: %v", err)
	}
	claimed, err := claimEngagement(bindRoot, "sess-td", "eng_1")
	if err != nil {
		t.Fatalf("claimEngagement: %v", err)
	}
	if !claimed {
		t.Fatalf("claimEngagement = false on a fresh id, want true")
	}

	got, _, err := resolveAgentBinding(bindRoot, pendingRoot, "sess-td", "agent-x", "nester")
	if err != nil {
		t.Fatalf("resolveAgentBinding: %v", err)
	}
	if got != "" {
		t.Fatalf("resolveAgentBinding = %q, want empty (case-3 fallback, not a collision)", got)
	}
}

func TestAgentBind_PreSeededBindingWithNoMarkerStillResolves(t *testing.T) {
	tmp := t.TempDir()
	bindRoot := filepath.Join(tmp, "agentbind")
	pendingRoot := filepath.Join(tmp, "pending")

	if err := enqueuePending(pendingRoot, "sess-te", PendingEntry{EngagementID: "eng_1", SubagentType: "nester"}); err != nil {
		t.Fatalf("enqueue eng_1: %v", err)
	}
	if err := enqueuePending(pendingRoot, "sess-te", PendingEntry{EngagementID: "eng_2", SubagentType: "nester"}); err != nil {
		t.Fatalf("enqueue eng_2: %v", err)
	}
	if err := Bind(bindRoot, "sess-te", "agent-x", "nester", "eng_1"); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	got, _, err := resolveAgentBinding(bindRoot, pendingRoot, "sess-te", "agent-y", "nester")
	if err != nil {
		t.Fatalf("resolveAgentBinding: %v", err)
	}
	if got != "eng_2" {
		t.Fatalf("resolveAgentBinding = %q, want eng_2 (eng_1 already bound, marker-less)", got)
	}
}

func appendRawBinding(root, sessionID string, b binding) error {
	path := agentBindPath(root, sessionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(data)
	return err
}

func TestAgentBind_DuplicateBindings_DetectsSharedEngagement(t *testing.T) {
	root := filepath.Join(t.TempDir(), "agentbind")
	if err := Bind(root, "sess-dup", "agent-a", "nester", "eng_shared"); err != nil {
		t.Fatalf("Bind agent-a: %v", err)
	}
	if err := Bind(root, "sess-dup", "agent-b", "nester", "eng_shared"); err != nil {
		t.Fatalf("Bind agent-b: %v", err)
	}

	diag, err := duplicateBindings(root, "sess-dup")
	if err != nil {
		t.Fatalf("duplicateBindings: %v", err)
	}
	if diag == "" {
		t.Fatal("duplicateBindings = empty, want a diagnostic naming eng_shared")
	}
	if !strings.Contains(diag, "eng_shared") || !strings.Contains(diag, "agent-a") || !strings.Contains(diag, "agent-b") {
		t.Fatalf("duplicateBindings = %q, want it to name eng_shared, agent-a, and agent-b", diag)
	}

	pendingRoot := filepath.Join(t.TempDir(), "pending")
	if err := enqueuePending(pendingRoot, "sess-dup", PendingEntry{EngagementID: "eng_fresh", SubagentType: "nester"}); err != nil {
		t.Fatalf("enqueuePending: %v", err)
	}
	got, gotDiag, err := resolveAgentBinding(root, pendingRoot, "sess-dup", "agent-c", "nester")
	if err != nil {
		t.Fatalf("resolveAgentBinding: %v", err)
	}
	if got != "eng_fresh" {
		t.Fatalf("resolveAgentBinding = %q, want eng_fresh (duplicate detection must not block an unrelated resolve)", got)
	}
	if gotDiag == "" || !strings.Contains(gotDiag, "eng_shared") {
		t.Fatalf("resolveAgentBinding diag = %q, want it to still name eng_shared", gotDiag)
	}
}

func TestAgentBind_DuplicateBindings_IgnoresExpectedRaceOrphan(t *testing.T) {
	root := filepath.Join(t.TempDir(), "agentbind")
	if err := appendRawBinding(root, "sess-orphan", binding{AgentID: "agent-shared", AgentType: "nester", EngagementID: "eng_1"}); err != nil {
		t.Fatalf("append line 1: %v", err)
	}
	if err := appendRawBinding(root, "sess-orphan", binding{AgentID: "agent-shared", AgentType: "nester", EngagementID: "eng_2"}); err != nil {
		t.Fatalf("append line 2: %v", err)
	}

	diag, err := duplicateBindings(root, "sess-orphan")
	if err != nil {
		t.Fatalf("duplicateBindings: %v", err)
	}
	if diag != "" {
		t.Fatalf("duplicateBindings = %q, want empty — an orphan line for one agent_id is an expected race artifact, not a reported duplicate", diag)
	}
}
