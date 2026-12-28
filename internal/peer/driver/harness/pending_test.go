package harness

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPending_AtomicPublicationAndPopSkipsTemporaryWrite(t *testing.T) {
	root := filepath.Join(t.TempDir(), "pending")
	sess := "sess-temp-skip"
	entry := PendingEntry{EngagementID: "eng_visible", SubagentType: "typeA"}

	if err := enqueuePending(root, sess, entry); err != nil {
		t.Fatalf("enqueuePending: %v", err)
	}

	names, err := os.ReadDir(pendingSessionDir(root, sess))
	if err != nil {
		t.Fatalf("readdir pending session: %v", err)
	}
	for _, name := range names {
		if strings.HasPrefix(name.Name(), pendingTempPrefix) {
			t.Fatalf("successful enqueue left temporary pending file %q", name.Name())
		}
	}
	tmp := pendingTempPath(filepath.Join(pendingSessionDir(root, sess), "00000000000000000000-000000-eng_torn.json"))
	if err := os.WriteFile(tmp, []byte(`{"engagement_id":`), 0o644); err != nil {
		t.Fatalf("write temporary pending file: %v", err)
	}

	got, err := popOldestPending(root, sess, "typeA")
	if err != nil {
		t.Fatalf("popOldestPending parsed a temporary write: %v", err)
	}
	if got == nil || got.EngagementID != entry.EngagementID {
		t.Fatalf("popOldestPending = %+v, want %q", got, entry.EngagementID)
	}
}

func TestEnqueuePending_RenameFailureCleansUpTmp(t *testing.T) {
	root := filepath.Join(t.TempDir(), "pending")
	sessionID := "sess-rename-cleanup"
	renameErr := errors.New("injected rename failure")
	err := enqueuePendingWithRename(root, sessionID, PendingEntry{
		EngagementID: "eng-rename-cleanup",
		SubagentType: "typeA",
	}, func(string, string) error {
		return renameErr
	})
	if !errors.Is(err, renameErr) {
		t.Fatalf("enqueuePending error = %v, want wrapped rename failure", err)
	}

	temps, err := filepath.Glob(filepath.Join(pendingSessionDir(root, sessionID), ".*"))
	if err != nil {
		t.Fatalf("glob pending temp files: %v", err)
	}
	if len(temps) != 0 {
		t.Fatalf("rename-failed temporary pending files remain: %v", temps)
	}
}

func TestListPendingFiles_GCRemovesOldOrphanedTemps(t *testing.T) {
	root := filepath.Join(t.TempDir(), "pending")
	sessionID := "sess-gc-orphaned-temp"
	dir := pendingSessionDir(root, sessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir pending session: %v", err)
	}
	entry := PendingEntry{EngagementID: "eng-gc-visible", SubagentType: "typeA"}
	if err := enqueuePending(root, sessionID, entry); err != nil {
		t.Fatalf("enqueue visible pending entry: %v", err)
	}

	stale := filepath.Join(dir, ".stale.json")
	if err := os.WriteFile(stale, []byte(`{"engagement_id":`), 0o644); err != nil {
		t.Fatalf("write stale temporary file: %v", err)
	}
	staleAt := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(stale, staleAt, staleAt); err != nil {
		t.Fatalf("age stale temporary file: %v", err)
	}

	fresh := filepath.Join(dir, ".fresh.json")
	if err := os.WriteFile(fresh, []byte(`{"engagement_id":`), 0o644); err != nil {
		t.Fatalf("write fresh temporary file: %v", err)
	}

	files, err := listPendingFiles(root, sessionID)
	if err != nil {
		t.Fatalf("listPendingFiles: %v", err)
	}
	if len(files) != 1 || files[0].entry.EngagementID != entry.EngagementID {
		t.Fatalf("listPendingFiles = %#v, want the visible pending entry %q", files, entry.EngagementID)
	}
	if _, err := os.Stat(stale); err == nil {
		t.Fatalf("stale temporary file %s survived opportunistic GC", stale)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh temporary file was removed: %v", err)
	}
}

func TestListPendingFiles_GCFailureDoesNotBlockPendingQueue(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permissions do not make os.Remove fail reliably on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can remove files from a non-writable directory; this test cannot exercise the GC failure path")
	}

	root := filepath.Join(t.TempDir(), "pending")
	sessionID := "sess-gc-failure"
	entry := PendingEntry{EngagementID: "eng-gc-readable", SubagentType: "typeA"}
	if err := enqueuePending(root, sessionID, entry); err != nil {
		t.Fatalf("enqueue visible pending entry: %v", err)
	}

	dir := pendingSessionDir(root, sessionID)
	stale := filepath.Join(dir, ".undeletable.json")
	if err := os.WriteFile(stale, []byte(`{"engagement_id":`), 0o644); err != nil {
		t.Fatalf("write stale temporary file: %v", err)
	}
	staleAt := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(stale, staleAt, staleAt); err != nil {
		t.Fatalf("age stale temporary file: %v", err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("make pending directory non-writable: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	files, err := listPendingFiles(root, sessionID)
	if err != nil {
		t.Fatalf("listPendingFiles returned the ignored GC error: %v", err)
	}
	if len(files) != 1 || files[0].entry.EngagementID != entry.EngagementID {
		t.Fatalf("listPendingFiles = %#v, want the readable pending entry %q", files, entry.EngagementID)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatalf("stale temp missing; test did not exercise an ignored removal failure: %v", err)
	}
}

func TestPending_ConcurrentEnqueueDuringPop_LosesNothing(t *testing.T) {
	root := filepath.Join(t.TempDir(), "pending")
	sess := "sess-ta"
	const M = 20
	const K = 20

	for i := 0; i < M; i++ {
		if err := enqueuePending(root, sess, PendingEntry{
			EngagementID: fmt.Sprintf("eng_seed_%02d", i),
			SubagentType: "typeA",
		}); err != nil {
			t.Fatalf("seed enqueue %d: %v", i, err)
		}
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	popped := map[string]int{}
	start := make(chan struct{})

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for {
			e, err := popOldestPending(root, sess, "typeA")
			if err != nil {
				t.Errorf("popOldestPending: %v", err)
				return
			}
			if e == nil {
				return
			}
			mu.Lock()
			popped[e.EngagementID]++
			mu.Unlock()
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < K; i++ {
			if err := enqueuePending(root, sess, PendingEntry{
				EngagementID: fmt.Sprintf("eng_new_%02d", i),
				SubagentType: "typeA",
			}); err != nil {
				t.Errorf("concurrent enqueue %d: %v", i, err)
			}
		}
	}()

	close(start)
	wg.Wait()

	// Drain anything the popper's loop exited before seeing (it can race
	// the enqueuer's tail and see an empty queue before the last enqueue
	// lands).
	for {
		e, err := popOldestPending(root, sess, "typeA")
		if err != nil {
			t.Fatalf("drain popOldestPending: %v", err)
		}
		if e == nil {
			break
		}
		popped[e.EngagementID]++
	}

	if len(popped) != M+K {
		t.Fatalf("accounted for %d distinct engagement ids, want %d (M+K)", len(popped), M+K)
	}
	for id, count := range popped {
		if count != 1 {
			t.Fatalf("engagement %s was popped %d times, want exactly 1", id, count)
		}
	}
	remaining, err := peekPending(root, sess)
	if err != nil {
		t.Fatalf("peekPending after drain: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected an empty queue after full drain, got %d entries", len(remaining))
	}
}

func TestPending_ConcurrentPops_NeverReturnTheSameEntry(t *testing.T) {
	root := filepath.Join(t.TempDir(), "pending")
	sess := "sess-tb"
	const N = 8

	for i := 0; i < N; i++ {
		if err := enqueuePending(root, sess, PendingEntry{
			EngagementID: fmt.Sprintf("eng_%02d", i),
			SubagentType: "typeA",
		}); err != nil {
			t.Fatalf("seed enqueue %d: %v", i, err)
		}
	}

	var wg sync.WaitGroup
	results := make([]*PendingEntry, N)
	errs := make([]error, N)
	start := make(chan struct{})
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			e, err := popOldestPending(root, sess, "typeA")
			results[idx] = e
			errs[idx] = err
		}(i)
	}
	close(start)
	wg.Wait()

	seen := map[string]bool{}
	for i, e := range results {
		if errs[i] != nil {
			t.Fatalf("popOldestPending goroutine %d: %v", i, errs[i])
		}
		if e == nil {
			t.Fatalf("popOldestPending goroutine %d returned nil, want one of the %d seeded entries", i, N)
		}
		if seen[e.EngagementID] {
			t.Fatalf("engagement %s was returned to more than one caller — double-pop", e.EngagementID)
		}
		seen[e.EngagementID] = true
	}
	if len(seen) != N {
		t.Fatalf("got %d distinct entries, want %d", len(seen), N)
	}

	remaining, err := peekPending(root, sess)
	if err != nil {
		t.Fatalf("peekPending: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected an empty queue, got %d entries left over", len(remaining))
	}
}

func TestPending_ConcurrentPops_DoNotCorruptTheQueue(t *testing.T) {
	root := filepath.Join(t.TempDir(), "pending")
	sess := "sess-tc"
	const N = 8

	for i := 0; i < N; i++ {
		if err := enqueuePending(root, sess, PendingEntry{
			EngagementID: fmt.Sprintf("eng_%02d", i),
			SubagentType: "typeA",
		}); err != nil {
			t.Fatalf("seed enqueue %d: %v", i, err)
		}
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _ = popOldestPending(root, sess, "typeA")
		}()
	}
	close(start)
	wg.Wait()

	if _, err := peekPending(root, sess); err != nil {
		t.Fatalf("peekPending returned an error after concurrent pops — corruption: %v", err)
	}
}

func TestPending_FIFOOrderIsExplicit(t *testing.T) {
	root := filepath.Join(t.TempDir(), "pending")
	sess := "sess-td"

	const sameSecond = "2026-08-09T00:00:00Z"
	for i := 0; i < 3; i++ {
		if err := enqueuePending(root, sess, PendingEntry{
			EngagementID: fmt.Sprintf("eng_%d", i),
			SubagentType: "typeA",
			MintedAt:     sameSecond,
		}); err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}

	for i := 0; i < 3; i++ {
		got, err := popOldestPending(root, sess, "typeA")
		if err != nil {
			t.Fatalf("pop %d: %v", i, err)
		}
		want := fmt.Sprintf("eng_%d", i)
		if got == nil || got.EngagementID != want {
			t.Fatalf("pop %d = %+v, want %s", i, got, want)
		}
	}
}

func TestPending_ClaimIsExactlyOnce(t *testing.T) {
	root := filepath.Join(t.TempDir(), "pending")
	sess := "sess-te"

	if err := enqueuePending(root, sess, PendingEntry{EngagementID: "eng_first", SubagentType: "typeA"}); err != nil {
		t.Fatalf("enqueue eng_first: %v", err)
	}
	if err := enqueuePending(root, sess, PendingEntry{EngagementID: "eng_second", SubagentType: "typeA"}); err != nil {
		t.Fatalf("enqueue eng_second: %v", err)
	}

	files, err := listPendingFiles(root, sess)
	if err != nil {
		t.Fatalf("listPendingFiles: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("expected 2 files, got %d", len(files))
	}
	marker, err := os.OpenFile(claimMarkerPath(files[0].path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("simulate concurrent claim: %v", err)
	}
	marker.Close()

	got, err := popOldestPending(root, sess, "typeA")
	if err != nil {
		t.Fatalf("popOldestPending: %v", err)
	}
	if got == nil || got.EngagementID != "eng_second" {
		t.Fatalf("popOldestPending = %+v, want eng_second (the surviving candidate)", got)
	}
}
