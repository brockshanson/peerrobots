package askbudget

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func holdBudget(t *testing.T, root string) (release func()) {
	t.Helper()
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := acquire(t.Context(), r, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return func() { unlock(lock); lock.Close(); r.Close() }
}

func TestAnAskHasTimeForASlowDisk(t *testing.T) {
	ctx, cancel := (Service{}).context(t.Context())
	defer cancel()
	if at, ok := ctx.Deadline(); !ok || time.Until(at) < 25*time.Second || time.Until(at) > 30*time.Second {
		t.Fatalf("an ask must be counted by %s", at)
	}
}

func TestAnAskWaitsForASlowerOne(t *testing.T) {
	root := t.TempDir()
	release := holdBudget(t, root)
	time.AfterFunc(2300*time.Millisecond, release)
	admit(t, service(100), root, "eng_one", policy(24))
}

func TestAnAskThatWaitedTooLongIsNotCounted(t *testing.T) {
	root := t.TempDir()
	release := holdBudget(t, root)
	s := service(100)
	s.duration = time.Second
	_, err := s.Admit(t.Context(), root, req("eng_one"), policy(24))
	requireCode(t, err, "budget_locked")
	if err.(*Error).Uncertain {
		t.Error("it may have been counted")
	}

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	started := time.Now()
	_, err = service(100).Admit(ctx, root, req("eng_two"), policy(24))
	requireCode(t, err, "budget_deadline_exceeded")
	if took := time.Since(started); took > 10*time.Second {
		t.Errorf("a cancelled ask went on for %s", took)
	}
	release()
	if _, err := os.Stat(filepath.Join(root, stateName)); !os.IsNotExist(err) {
		t.Errorf("a refused ask was saved: %v", err)
	}
}

func TestASlowAskSaysWhatItWaitsFor(t *testing.T) {
	was := slowAfter
	slowAfter = 10 * time.Millisecond
	t.Cleanup(func() { slowAfter = was })
	root := t.TempDir()
	said := make(chan string, 9)
	hear := func(want string) {
		t.Helper()
		select {
		case got := <-said:
			if !strings.Contains(got, want) {
				t.Errorf("said %q, want %q", got, want)
			}
		case <-time.After(20 * time.Second):
			t.Errorf("never said %q", want)
		}
	}
	s := service(100)
	s.diagnostic = func(text string) { said <- text }
	release := holdBudget(t, root)
	s.beforeCommit = func() { hear("the disk may be slow") }
	go func() {
		defer release()
		hear("waiting for another ask")
	}()
	admit(t, s, root, "eng_one", policy(24))
}

func TestASlowDiskIsNotBlamedOnAnotherAsk(t *testing.T) {
	r, _, err := openRoot(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	_, err = acquire(ctx, r, time.Second)
	requireCode(t, err, "budget_deadline_exceeded")

	free, err := acquire(t.Context(), r, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer free.Close()
	defer unlock(free)
	ctx, cancel = context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = acquire(ctx, r, time.Minute)
	requireCode(t, err, "budget_locked")
}
