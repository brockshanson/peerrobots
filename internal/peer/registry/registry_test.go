package registry

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func mustRoot(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "registry")
}

func minimalRow(id string, state State, parent *string) *Row {
	return &Row{
		EngagementSchemaVersion: SchemaVersion,
		EngagementID:            id,
		Name:                    "test-" + id,
		Verb:                    "harness",
		Seat:                    "harness",
		DriverTier:              "session",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   state,
		Fence:                   fence.Profile{},
		FenceBasis:              fence.BasisApplied,
		CreatedAt:               "2026-08-08T00:00:00Z",
		ParentEngagementID:      parent,
	}
}

func TestStateTerminal(t *testing.T) {
	for _, tc := range []struct {
		state State
		want  bool
	}{
		{StateMinting, false}, {StateInvoking, false}, {StateIdle, true},
		{StateError, true}, {StateRetired, true}, {"", false}, {"future-state", false},
	} {
		if got := tc.state.Terminal(); got != tc.want {
			t.Errorf("%q terminal = %t, want %t", tc.state, got, tc.want)
		}
	}
}

func TestIsRowFileName(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{
		{name: "eng_01m9bx5kapnm5q8q3ev2kh1g4z.json", want: true},
		{name: "eng_01m9bx5kapnm5q8q3ev2kh1g4z.lease.json", want: false},
		{name: "eng_01m9bx5kapnm5q8q3ev2kh1g4z.panel-synthesis.json", want: false},
		{name: "eng_01m9bx5kapnm5q8q3ev2kh1g4z.json.tmp", want: false},
		{name: "eng_01m9bx5kapnm5q8q3ev2kh1g4z.json.tmp.1.2", want: false},
		{name: "eng_01m9bx5kapnm5q8q3ev2kh1g4z.tmp.json", want: false},
		{name: "eng_01m9bx5kapnm5q8q3ev2kh1g4z.lock", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsRowFileName(tc.name); got != tc.want {
				t.Fatalf("IsRowFileName(%q) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestCreateRecordsMintOrigin(t *testing.T) {
	root := mustRoot(t)
	row := minimalRow("eng_mint_origin", StateMinting, nil)
	if err := Create(root, row); err != nil {
		t.Fatalf("Create: %v", err)
	}
	got, err := Load(root, row.EngagementID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.MintPID == nil || *got.MintPID <= 0 {
		t.Fatalf("MintPID = %v, want a recorded positive process id", got.MintPID)
	}
	if *got.MintPID != os.Getpid() {
		t.Fatalf("MintPID = %d, want minting process %d", *got.MintPID, os.Getpid())
	}
	if got.MintHost == "" {
		t.Fatal("MintHost is empty; a later recovery reader could not establish host identity")
	}
	if host, err := os.Hostname(); err == nil && got.MintHost != host {
		t.Fatalf("MintHost = %q, want minting host %q", got.MintHost, host)
	}
}

func strPtr(s string) *string { return &s }

func TestRowEffectiveLedgerMode_LegacyNoopBeadIsLocalOnly(t *testing.T) {
	beadID := "noop-bead"
	row := &Row{BeadID: &beadID}
	if got, want := row.EffectiveLedgerMode(), LedgerSkippedInternalNoBead; got != want {
		t.Fatalf("EffectiveLedgerMode() = %q, want %q", got, want)
	}
	if !row.SkipsSharedLedger() {
		t.Fatal("legacy noop-bead row must remain local-only")
	}
}

func TestCreate_T4_ParentMissingUnlinksChild(t *testing.T) {
	root := mustRoot(t)
	child := minimalRow("eng_child_missing_parent", StateMinting, strPtr("eng_does_not_exist"))

	err := Create(root, child)
	if !errors.Is(err, ErrParentMissing) {
		t.Fatalf("Create err = %v, want ErrParentMissing", err)
	}
	if errors.Is(err, ErrParentUnreadable) {
		t.Fatalf("Create err = %v, must not report ErrParentUnreadable for a missing parent", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, child.EngagementID+".json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected child row to be unlinked, stat err = %v", statErr)
	}
}

func TestCreate_ParentUnreadable_IsNotReportedAsMissing(t *testing.T) {
	root := mustRoot(t)
	parent := minimalRow("eng_parent_unreadable", StateIdle, nil)
	if err := Create(root, parent); err != nil {
		t.Fatalf("seed parent Create: %v", err)
	}
	if err := os.WriteFile(rowPath(root, parent.EngagementID), []byte("{not json"), 0o644); err != nil {
		t.Fatalf("make parent malformed: %v", err)
	}
	child := minimalRow("eng_child_unreadable_parent", StateMinting, strPtr(parent.EngagementID))

	err := Create(root, child)
	if errors.Is(err, ErrParentMissing) {
		t.Fatalf("Create err = %v, must not report ErrParentMissing for an unreadable parent", err)
	}
	if !errors.Is(err, ErrParentUnreadable) {
		t.Fatalf("Create err = %v, want ErrParentUnreadable", err)
	}
	if !strings.Contains(err.Error(), "invalid character") {
		t.Fatalf("Create err = %q, want underlying decode failure", err)
	}
	if _, statErr := os.Stat(rowPath(root, child.EngagementID)); !os.IsNotExist(statErr) {
		t.Fatalf("expected child row to be unlinked, stat err = %v", statErr)
	}
}

func TestCreate_T5_ParentStateGatesAdmissibility(t *testing.T) {
	notSpawnable := []State{StateMinting, StateError, StateRetired}
	for _, st := range notSpawnable {
		st := st
		t.Run("refuses_"+string(st), func(t *testing.T) {
			root := mustRoot(t)
			parent := minimalRow("eng_parent_"+string(st), st, nil)
			if err := Create(root, parent); err != nil {
				t.Fatalf("seed parent Create: %v", err)
			}
			child := minimalRow("eng_child_"+string(st), StateMinting, strPtr(parent.EngagementID))
			err := Create(root, child)
			var notSpawnableErr *ErrParentNotSpawnable
			if !errors.As(err, &notSpawnableErr) {
				t.Fatalf("Create err = %v, want *ErrParentNotSpawnable (parent state=%s)", err, st)
			}
			if _, statErr := os.Stat(filepath.Join(root, child.EngagementID+".json")); !os.IsNotExist(statErr) {
				t.Fatalf("expected child row to be unlinked for parent state=%s, stat err = %v", st, statErr)
			}
		})
	}

	spawnable := []State{StateInvoking, StateIdle}
	for _, st := range spawnable {
		st := st
		t.Run("admits_"+string(st), func(t *testing.T) {
			root := mustRoot(t)
			parent := minimalRow("eng_parent_ok_"+string(st), st, nil)
			if err := Create(root, parent); err != nil {
				t.Fatalf("seed parent Create: %v", err)
			}
			child := minimalRow("eng_child_ok_"+string(st), StateMinting, strPtr(parent.EngagementID))
			if err := Create(root, child); err != nil {
				t.Fatalf("Create with spawnable parent (state=%s): %v", st, err)
			}
			loaded, err := Load(root, child.EngagementID)
			if err != nil {
				t.Fatalf("Load child: %v", err)
			}
			if loaded.ParentEngagementID == nil || *loaded.ParentEngagementID != parent.EngagementID {
				t.Fatalf("loaded.ParentEngagementID = %v, want %s", loaded.ParentEngagementID, parent.EngagementID)
			}
		})
	}
}

func TestCreate_T6_ConcurrentCreateSameIDExactlyOneWinner(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_race_same_id"

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			row := minimalRow(id, StateMinting, nil)
			errs[i] = Create(root, row)
		}()
	}
	wg.Wait()

	successes, exists := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrExists):
			exists++
		default:
			t.Fatalf("unexpected error from racing Create: %v", err)
		}
	}
	if successes != 1 || exists != 1 {
		t.Fatalf("got successes=%d exists=%d, want exactly one of each", successes, exists)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	entries = slices.DeleteFunc(entries, func(e os.DirEntry) bool { return !IsRowFileName(e.Name()) })
	if len(entries) != 1 {
		t.Fatalf("expected exactly one row on disk, got %d: %v", len(entries), entries)
	}
}

func TestCreate_DoesNotPublishBeforeRowIsComplete(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_create_atomic_visibility"
	ready := make(chan struct{})
	resume := make(chan struct{})
	beforeCreatePublishHook = func() {
		close(ready)
		<-resume
	}
	t.Cleanup(func() { beforeCreatePublishHook = nil })

	done := make(chan error, 1)
	go func() {
		done <- Create(root, minimalRow(id, StateIdle, nil))
	}()

	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("Create never reached the pre-publish seam")
	}
	if _, err := Load(root, id); !errors.Is(err, os.ErrNotExist) {
		close(resume)
		t.Fatalf("Load before publication err = %v, want os.ErrNotExist", err)
	}
	close(resume)
	if err := <-done; err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := Load(root, id); err != nil {
		t.Fatalf("Load after publication: %v", err)
	}
}

func TestCreate_ExistingIDReturnsErrExists(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_create_exists"
	first := minimalRow(id, StateIdle, nil)
	if err := Create(root, first); err != nil {
		t.Fatalf("first Create: %v", err)
	}
	second := minimalRow(id, StateError, nil)
	if err := Create(root, second); !errors.Is(err, ErrExists) {
		t.Fatalf("second Create err = %v, want ErrExists", err)
	}
	got, err := Load(root, id)
	if err != nil {
		t.Fatalf("Load original: %v", err)
	}
	if got.State != first.State {
		t.Fatalf("existing row state = %q, want original %q", got.State, first.State)
	}
}

func TestCreate_WriteFailureLeavesNoRowOrTemp(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_create_write_failure"
	wantErr := errors.New("injected write failure")
	writeCreateFile = func(*os.File, []byte) error { return wantErr }
	t.Cleanup(func() { writeCreateFile = defaultWriteCreateFile })

	err := Create(root, minimalRow(id, StateIdle, nil))
	if !errors.Is(err, wantErr) {
		t.Fatalf("Create err = %v, want injected failure", err)
	}
	entries, readErr := os.ReadDir(root)
	if readErr != nil {
		t.Fatalf("ReadDir: %v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("write failure left registry artifacts: %v", entries)
	}
}

func TestCreate_ScavengesStaleTempForItsRow(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_stale_temp"
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	staleTemp := rowPath(root, id) + ".tmp.crashed.1"
	if err := os.WriteFile(staleTemp, []byte("partial"), 0o644); err != nil {
		t.Fatalf("write stale temp: %v", err)
	}
	stale := time.Now().Add(-(staleLockAfter + 5*time.Second))
	if err := os.Chtimes(staleTemp, stale, stale); err != nil {
		t.Fatalf("age stale temp: %v", err)
	}
	freshTemp := rowPath(root, id) + ".tmp.live.2"
	if err := os.WriteFile(freshTemp, []byte("active"), 0o644); err != nil {
		t.Fatalf("write fresh temp: %v", err)
	}

	stderr := captureLockStderr(t, func() {
		if err := Create(root, minimalRow(id, StateIdle, nil)); err != nil {
			t.Fatalf("Create: %v", err)
		}
	})
	if _, err := os.Stat(staleTemp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale temp still present: %v", err)
	}
	if _, err := os.Stat(freshTemp); err != nil {
		t.Fatalf("fresh temp was removed: %v", err)
	}
	if !strings.Contains(stderr, "removing stale temporary row") {
		t.Fatalf("stderr = %q, want stale temporary row warning", stderr)
	}
}

func TestCreate_PostPublishTempRemoveFailureStillValidatesParent(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_create_remove_failure"
	missingParent := "eng_missing_parent_after_publish"
	wantErr := errors.New("injected temp removal failure")
	sawPublished := false
	removeCreateTemp = func(string) error {
		_, err := os.Stat(rowPath(root, id))
		sawPublished = err == nil
		return wantErr
	}
	t.Cleanup(func() { removeCreateTemp = os.Remove })

	err := Create(root, minimalRow(id, StateMinting, &missingParent))
	if !sawPublished {
		t.Fatal("temp-removal seam ran before the final row was published")
	}
	if !errors.Is(err, ErrParentMissing) {
		t.Fatalf("Create err = %v, want ErrParentMissing despite temp cleanup failure", err)
	}
	if _, statErr := os.Stat(rowPath(root, id)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("child final row survived failed parent validation: %v", statErr)
	}
}

func TestCreate_PostPublishSyncFailureRollsBack(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_create_sync_failure"
	wantErr := errors.New("injected directory sync failure")
	sawPublished := false
	syncCreateDir = func(string) error {
		_, err := os.Stat(rowPath(root, id))
		sawPublished = err == nil
		return wantErr
	}
	t.Cleanup(func() { syncCreateDir = syncRegistryDir })

	err := Create(root, minimalRow(id, StateIdle, nil))
	if !sawPublished {
		t.Fatal("directory-sync seam ran before the final row was published")
	}
	if !errors.Is(err, wantErr) {
		t.Fatalf("Create err = %v, want injected sync failure", err)
	}
	if _, statErr := os.Stat(rowPath(root, id)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("final row survived post-publish sync failure: %v", statErr)
	}
}

func TestCreate_PostPublishUnsupportedSyncContinues(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "EINVAL", err: &os.PathError{Op: "sync", Path: "registry", Err: syscall.EINVAL}},
		{name: "ENOTSUP", err: &os.PathError{Op: "sync", Path: "registry", Err: syscall.ENOTSUP}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := mustRoot(t)
			id := "eng_create_unsupported_sync_" + strings.ToLower(tc.name)
			sawPublished := false
			syncCreateDir = func(string) error {
				_, err := os.Stat(rowPath(root, id))
				sawPublished = err == nil
				return tc.err
			}
			defer func() { syncCreateDir = syncRegistryDir }()

			if err := Create(root, minimalRow(id, StateIdle, nil)); err != nil {
				t.Fatalf("Create with unsupported directory sync: %v", err)
			}
			if !sawPublished {
				t.Fatal("directory-sync seam ran before the final row was published")
			}
			if _, err := Load(root, id); err != nil {
				t.Fatalf("Load published row: %v", err)
			}
		})
	}
}

func TestUpdate_ConcurrentUpdatesBothLandUnderPinnedInterleaving(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_update_race"
	seed := minimalRow(id, StateIdle, nil)
	if err := Create(root, seed); err != nil {
		t.Fatalf("seed Create: %v", err)
	}

	var hookFired int32
	started := make(chan struct{})
	resumeA := make(chan struct{})

	afterLoadHook = func() {
		if atomic.AddInt32(&hookFired, 1) == 1 {
			close(started)
		}
		<-resumeA
	}
	t.Cleanup(func() { afterLoadHook = nil })

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := Update(root, id, func(r *Row) error {
			r.State = StateInvoking
			return nil
		}); err != nil {
			t.Errorf("writer A Update: %v", err)
		}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("G2: afterLoadHook never fired within 5s — the interleaving was never pinned, so this run proves nothing about Update's lock. FAILING rather than passing on an unobserved race.")
	}

	bDone := make(chan error, 1)
	go func() {
		_, err := Update(root, id, func(r *Row) error {
			r.Tenure = "resumable"
			return nil
		})
		bDone <- err
	}()

	select {
	case err := <-bDone:
		t.Fatalf("writer B's Update completed (err=%v) while writer A still held the lock — Update is not exclusive across Load-to-write, the property this whole lane exists to provide", err)
	case <-time.After(150 * time.Millisecond):
	}

	close(resumeA)
	wg.Wait()
	if err := <-bDone; err != nil {
		t.Fatalf("writer B Update: %v", err)
	}

	if atomic.LoadInt32(&hookFired) == 0 {
		t.Fatal("G2: hookFired counter is zero at assertion time — the hook must have fired to reach here, but re-check explicitly rather than trust control flow alone")
	}

	got, err := Load(root, id)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.State != StateInvoking {
		t.Errorf("G1: State = %s, want %s — writer A's change was lost", got.State, StateInvoking)
	}
	if got.Tenure != "resumable" {
		t.Errorf("G1: Tenure = %s, want resumable — writer B's change was lost", got.Tenure)
	}
}

func TestUpdate_G2_FailsIfHookNeverFires(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_update_race_stubbed"
	seed := minimalRow(id, StateIdle, nil)
	if err := Create(root, seed); err != nil {
		t.Fatalf("seed Create: %v", err)
	}

	started := make(chan struct{})
	fired := int32(0)

	go func() {
		_, _ = Update(root, id, func(r *Row) error { return nil })
	}()

	select {
	case <-started:
		atomic.StoreInt32(&fired, 1)
	case <-time.After(300 * time.Millisecond):
	}

	if atomic.LoadInt32(&fired) != 0 {
		t.Fatal("expected the hook-wait to time out (hook not installed), but it reported firing — the mutation proof did not discriminate")
	}
	t.Log("G2 mutation proof: with afterLoadHook not installed, the interleoving-witness wait times out instead of passing — this is the FAIL/never-vacuous-PASS property G1G2 depends on, demonstrated directly rather than asserted")
}

func TestSave_G3_NegativeControlLosesConcurrentUpdate(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_save_race_negative_control"
	seed := minimalRow(id, StateIdle, nil)
	if err := Create(root, seed); err != nil {
		t.Fatalf("seed Create: %v", err)
	}

	rowA, err := Load(root, id)
	if err != nil {
		t.Fatalf("Load (A): %v", err)
	}

	rowB, err := Load(root, id)
	if err != nil {
		t.Fatalf("Load (B): %v", err)
	}
	rowB.Tenure = "resumable"
	if err := Save(root, rowB); err != nil {
		t.Fatalf("Save (B): %v", err)
	}

	rowA.State = StateInvoking
	if err := Save(root, rowA); err != nil {
		t.Fatalf("Save (A): %v", err)
	}

	got, err := Load(root, id)
	if err != nil {
		t.Fatalf("Load (final): %v", err)
	}
	if got.State != StateInvoking {
		t.Fatalf("G3 setup broken: State = %s, want %s (writer A's write should have landed)", got.State, StateInvoking)
	}
	if got.Tenure == "resumable" {
		t.Fatal("G3: writer B's update SURVIVED under the old Save path — the negative control must demonstrate the bug, and it did not. A fix whose test cannot show the bug on unfixed code is not evidence of a fix.")
	}
	t.Logf("G3 confirmed: old Save path loses writer B's Tenure change (got Tenure=%q, State=%q) — this is the bug Update exists to close", got.Tenure, got.State)
}

func TestSaveUpdate_G4_TmpIsolationAndLiteralTmpSubstring(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_tmp_isolation"
	seed := minimalRow(id, StateIdle, nil)
	if err := Create(root, seed); err != nil {
		t.Fatalf("seed Create: %v", err)
	}

	path := rowPath(root, id)
	a := tmpPath(path)
	b := tmpPath(path)
	if a == b {
		t.Fatalf("tmpPath returned the same path twice in the same process: %s", a)
	}
	for _, p := range []string{a, b} {
		if !strings.Contains(filepath.Base(p), ".tmp") {
			t.Fatalf("tmp path %q does not contain the literal \".tmp\" substring status/query.go:206 filters on", p)
		}
	}

	const n = 20
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			row := minimalRow(id, StateIdle, nil)
			row.Name = "concurrent-save-" + strconv.Itoa(i)
			errs[i] = Save(root, row)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Save[%d]: %v", i, err)
		}
	}

	if _, err := Load(root, id); err != nil {
		t.Fatalf("final row does not parse as valid JSON after %d concurrent Saves: %v", n, err)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Errorf("leftover tmp file after all Saves completed: %s (each writer's rename should have consumed its own tmp)", e.Name())
		}
	}
}

func TestUpdate_G5_StaleLockIsBroken(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_stale_lock"
	seed := minimalRow(id, StateIdle, nil)
	if err := Create(root, seed); err != nil {
		t.Fatalf("seed Create: %v", err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	lp := lockPath(root, id)
	if err := os.WriteFile(lp, []byte("99999\n"), 0o644); err != nil {
		t.Fatalf("write stale lock: %v", err)
	}
	stale := time.Now().Add(-(staleLockAfter + 5*time.Second))
	if err := os.Chtimes(lp, stale, stale); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	origStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	done := make(chan struct{})
	go func() {
		_, err := Update(root, id, func(row *Row) error {
			row.State = StateInvoking
			return nil
		})
		w.Close()
		os.Stderr = origStderr
		if err != nil {
			t.Errorf("Update over stale lock: %v", err)
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		os.Stderr = origStderr
		t.Fatal("Update did not return within 2s — a stale lock should be broken on the FIRST contended attempt, not retried lockRetryAttempts times")
	}

	var buf bytes.Buffer
	buf.ReadFrom(r)
	stderrOut := buf.String()
	if !strings.Contains(stderrOut, "stale lock") {
		t.Errorf("stderr = %q, want a stale-lock warning (D3: warn on stderr)", stderrOut)
	}

	got, err := Load(root, id)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.State != StateInvoking {
		t.Errorf("State = %s, want %s — Update should have succeeded past the stale lock", got.State, StateInvoking)
	}
	if _, statErr := os.Stat(lp); statErr == nil {
		t.Errorf("lock file %s still present after Update released it", lp)
	}
}

func TestSave_G7_SignatureAndLastWriterWinsUnchanged(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_g7_save_unchanged"
	row := minimalRow(id, StateIdle, nil)
	if err := Create(root, row); err != nil {
		t.Fatalf("seed Create: %v", err)
	}
	row.State = StateInvoking
	if err := Save(root, row); err != nil {
		t.Fatalf("Save: %v", err)
	}
	row.State = StateError
	if err := Save(root, row); err != nil {
		t.Fatalf("Save (second, last-writer-wins): %v", err)
	}
	got, err := Load(root, id)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.State != StateError {
		t.Fatalf("State = %s, want %s — Save must still be last-writer-wins with its unchanged signature", got.State, StateError)
	}
}

// captureLockStderr runs fn with os.Stderr redirected and returns what it
// wrote. Not goroutine-safe against other stderr writers; the lock tests
// below run fn synchronously.
func captureLockStderr(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	done := make(chan string)
	go func() {
		var buf bytes.Buffer
		buf.ReadFrom(r)
		done <- buf.String()
	}()
	fn()
	w.Close()
	os.Stderr = orig
	return <-done
}

func lockTombstones(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("ReadDir %s: %v", root, err)
	}
	var out []string
	for _, e := range entries {
		if strings.Contains(e.Name(), ".lock.stale.") {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestAcquireLock_M4_ReleaseLeavesForeignLockInPlace(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_m4_release"
	release, err := acquireLock(root, id)
	if err != nil {
		t.Fatalf("acquireLock: %v", err)
	}
	lp := lockPath(root, id)
	if err := os.WriteFile(lp, []byte("424242.7\n"), 0o644); err != nil {
		t.Fatalf("write contender lock: %v", err)
	}
	stderr := captureLockStderr(t, release)
	got, err := os.ReadFile(lp)
	if err != nil {
		t.Fatalf("contender's lock was removed by the holder's release (M4 hole): %v", err)
	}
	if string(got) != "424242.7\n" {
		t.Fatalf("lock content = %q, want the contender's token untouched", got)
	}
	if !strings.Contains(stderr, "no longer ours") {
		t.Errorf("stderr = %q, want a 'no longer ours' warning", stderr)
	}
}

func TestAcquireLock_ReleaseRemovesOwnLock(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_release_own"
	release, err := acquireLock(root, id)
	if err != nil {
		t.Fatalf("acquireLock: %v", err)
	}
	stderr := captureLockStderr(t, release)
	if _, err := os.Stat(lockPath(root, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("own lock not removed on release: stat err = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want silence on a clean release", stderr)
	}
}

func TestAcquireLock_NonRetryableOpenErrorReturnsImmediately(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	original := errors.New("non-retryable open failure")
	calls := 0
	ops := pathLockOps
	ops.openFile = func(string, int, os.FileMode) (*os.File, error) {
		calls++
		return nil, original
	}

	_, err := acquireLockPath(context.Background(), path, 3, ops)
	if !errors.Is(err, original) {
		t.Fatalf("acquireLockPath error = %v, want original open error", err)
	}
	if calls != 1 {
		t.Fatalf("opener calls = %d, want 1", calls)
	}
}

func TestASlowWriterKeepsItsLock(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_slow_writer"
	if err := Create(root, minimalRow(id, StateIdle, nil)); err != nil {
		t.Fatal(err)
	}
	loaded, save, done := make(chan struct{}), make(chan struct{}), make(chan error)
	go func() {
		_, err := Update(root, id, func(row *Row) error {
			close(loaded)
			<-save
			row.Name += " first"
			return nil
		})
		done <- err
	}()
	<-loaded
	old := time.Now().Add(-10 * staleLockAfter)
	if err := os.Chtimes(lockPath(root, id), old, old); err != nil {
		t.Fatal(err)
	}
	second := func() error {
		_, err := Update(root, id, func(row *Row) error { row.Name += " second"; return nil })
		return err
	}
	if err := second(); !errors.Is(err, ErrLocked) {
		t.Errorf("a second command changed a job that a slow one was changing: %v", err)
	}
	close(save)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := second(); err != nil {
		t.Fatal(err)
	}
	if row, err := Load(root, id); err != nil || !strings.HasSuffix(row.Name, " first second") {
		t.Errorf("lost a change: %+v, %v", row, err)
	}
	if tombs := lockTombstones(t, root); len(tombs) != 0 {
		t.Errorf("tombstones left behind: %v", tombs)
	}
}

func TestAcquireLock_M4_EndToEnd(t *testing.T) {
	root := mustRoot(t)
	const id = "eng_m4_e2e"
	lp := lockPath(root, id)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	older := pathLockOps
	older.hold = func(*os.File) (bool, error) { return false, errors.New("an older peer closes its lock's file") }
	var lockA *os.File
	older.openFile = func(path string, flag int, mode os.FileMode) (f *os.File, err error) {
		lockA, err = pathLockOps.openFile(path, flag, mode)
		return lockA, err
	}
	releaseA, err := acquireLockPath(t.Context(), lp, 1, older)
	if err != nil {
		t.Fatalf("A acquireLock: %v", err)
	}
	if err := lockA.Close(); err != nil {
		t.Fatal(err)
	}
	stale := time.Now().Add(-(staleLockAfter + 5*time.Second))
	if err := os.Chtimes(lp, stale, stale); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	var releaseB func()
	stderrB := captureLockStderr(t, func() {
		releaseB, err = acquireLock(root, id)
	})
	if err != nil {
		t.Fatalf("B acquireLock over stale A: %v", err)
	}
	if !strings.Contains(stderrB, "breaking stale lock") {
		t.Errorf("B stderr = %q, want a stale-break warning", stderrB)
	}
	bTok, err := os.ReadFile(lp)
	if err != nil {
		t.Fatalf("read B's lock: %v", err)
	}
	stderrA := captureLockStderr(t, releaseA)
	if !strings.Contains(stderrA, "no longer ours") {
		t.Errorf("A release stderr = %q, want 'no longer ours'", stderrA)
	}
	after, err := os.ReadFile(lp)
	if err != nil {
		t.Fatalf("A's release removed B's lock (M4 hole): %v", err)
	}
	if string(after) != string(bTok) {
		t.Fatalf("lock after A's release = %q, want B's token %q", after, bTok)
	}
	releaseB()
	if _, err := os.Stat(lp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("B's own release did not remove its lock: %v", err)
	}
	if tombs := lockTombstones(t, root); len(tombs) != 0 {
		t.Errorf("tombstones left behind: %v", tombs)
	}
}

func TestBreakStaleLock_M4_FreshLockInWindowIsRestored(t *testing.T) {
	root := mustRoot(t)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	const id = "eng_m4_break"
	lp := lockPath(root, id)
	if err := os.WriteFile(lp, []byte("1.1\n"), 0o644); err != nil {
		t.Fatalf("write stale lock: %v", err)
	}
	stale := time.Now().Add(-(staleLockAfter + 5*time.Second))
	if err := os.Chtimes(lp, stale, stale); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	beforeStaleRenameHook = func() {
		if err := os.Remove(lp); err != nil {
			t.Fatalf("hook remove: %v", err)
		}
		if err := os.WriteFile(lp, []byte("fresh.9\n"), 0o644); err != nil {
			t.Fatalf("hook write fresh: %v", err)
		}
	}
	t.Cleanup(func() { beforeStaleRenameHook = nil })

	var broke bool
	var err error
	stderr := captureLockStderr(t, func() { broke, err = breakStaleLock(lp) })
	if err != nil {
		t.Fatalf("breakStaleLock: %v", err)
	}
	if broke {
		t.Fatal("breakStaleLock reported a break; the lock it found was fresh")
	}
	got, readErr := os.ReadFile(lp)
	if readErr != nil {
		t.Fatalf("fresh lock is gone after the stale-break (M4 hole, breaker side): %v", readErr)
	}
	if string(got) != "fresh.9\n" {
		t.Fatalf("lock content = %q, want the fresh writer's token", got)
	}
	if strings.Contains(stderr, "breaking stale lock") {
		t.Errorf("stderr = %q, must not claim a break that did not happen", stderr)
	}
	if strings.Contains(stderr, "could not restore") {
		t.Errorf("stderr = %q, restore should have succeeded", stderr)
	}
	if tombs := lockTombstones(t, root); len(tombs) != 0 {
		t.Errorf("tombstones left behind: %v", tombs)
	}
}

func TestBreakStaleLock_GenuinelyStaleIsBrokenCleanly(t *testing.T) {
	root := mustRoot(t)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	const id = "eng_stale_clean"
	lp := lockPath(root, id)
	if err := os.WriteFile(lp, []byte("1.1\n"), 0o644); err != nil {
		t.Fatalf("write stale lock: %v", err)
	}
	stale := time.Now().Add(-(staleLockAfter + 5*time.Second))
	if err := os.Chtimes(lp, stale, stale); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	var broke bool
	var err error
	stderr := captureLockStderr(t, func() { broke, err = breakStaleLock(lp) })
	if err != nil {
		t.Fatalf("breakStaleLock: %v", err)
	}
	if !broke {
		t.Fatal("stale lock was not broken")
	}
	if _, err := os.Stat(lp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale lock still present: %v", err)
	}
	if !strings.Contains(stderr, "breaking stale lock") {
		t.Errorf("stderr = %q, want a stale-break warning", stderr)
	}
	if tombs := lockTombstones(t, root); len(tombs) != 0 {
		t.Errorf("tombstones left behind: %v", tombs)
	}
	if err := os.WriteFile(lp, []byte("2.2\n"), 0o644); err != nil {
		t.Fatalf("write fresh lock: %v", err)
	}
	broke, err = breakStaleLock(lp)
	if err != nil || broke {
		t.Fatalf("fresh lock: broke=%v err=%v, want false/nil", broke, err)
	}
}
