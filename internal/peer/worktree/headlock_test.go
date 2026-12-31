package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
)

func TestALockThatAKilledCleanupLeftIsReplaced(t *testing.T) {
	repo, path, branch, proof, archive := landedFixture(t)
	head := strings.TrimSpace(gitRun(t, path, "rev-parse", "--git-path", "HEAD.lock"))
	if !filepath.IsAbs(head) {
		head = filepath.Join(path, head)
	}
	destroy := func() error {
		return Destroy(context.Background(), repo, path, branch, "HEAD", DestroyOptions{Archive: archive, Landing: proof})
	}
	killed, err := lockHead(head)
	if err != nil {
		t.Fatal(err)
	}
	if err := destroy(); err == nil || !strings.Contains(err.Error(), "another peer command is using it") {
		t.Fatalf("a second cleanup ignored a running one: %v", err)
	}
	assertWorktreeIntact(t, repo, path, branch)
	killed.letGo()
	if left, err := filepath.Glob(head + ".peer-*"); err != nil || len(left) != 0 {
		t.Errorf("left %v, %v", left, err)
	}
	if err := destroy(); err != nil {
		t.Fatalf("a killed cleanup stops every later one: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the worktree is still there: %v", err)
	}
}

func TestOnlyPeersOwnTextMarksALeftLock(t *testing.T) {
	for _, text := range []string{"", "ref: refs/heads/main\n", headLockText[:len(headLockText)-1], headLockText + "x", strings.Repeat("x", len(headLockText))} {
		path := filepath.Join(t.TempDir(), "HEAD.lock")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if l, err := lockHead(path); err == nil {
			l.release()
			t.Errorf("took over %q", text)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != text {
			t.Errorf("changed %q to %q: %v", text, got, err)
		}
	}
}

func TestOneCommandAtATimeReplacesALeftLock(t *testing.T) {
	var inside, won atomic.Int32
	for range 40 {
		path := filepath.Join(t.TempDir(), "HEAD.lock")
		if err := os.WriteFile(path, []byte(headLockText), 0o600); err != nil {
			t.Fatal(err)
		}
		var all sync.WaitGroup
		for range 8 {
			all.Go(func() {
				l, err := lockHead(path)
				if err != nil {
					return
				}
				won.Add(1)
				if inside.Add(1) != 1 {
					t.Error("two commands hold one HEAD.lock")
				}
				time.Sleep(time.Millisecond)
				inside.Add(-1)
				l.release()
			})
		}
		all.Wait()
	}
	if won.Load() == 0 {
		t.Error("control: no command got the lock")
	}
}

func TestALockIsReleasedOnlyByItsOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "HEAD.lock")
	first, err := lockHead(path)
	if err != nil {
		t.Fatal(err)
	}
	first.letGo()
	second, err := lockHead(path)
	if err != nil {
		t.Fatal(err)
	}
	first.release()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("a cleanup that lost its lock removed the next one's: %v", err)
	}
	second.release()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the lock stayed: %v", err)
	}

	third, err := lockHead(path)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(path), "other")
	if err := errors.Join(os.WriteFile(other, []byte(headLockText), 0o600), fsutil.RenameReplace(other, path)); err != nil {
		t.Fatal(err)
	}
	third.release()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("without file locks, a cleanup removed the next one's: %v", err)
	}
}

func TestALockIsHeldUntilItIsRemoved(t *testing.T) {
	t.Cleanup(func() { removeHeadLock = os.Remove })
	for _, letGo := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "HEAD.lock")
		l, err := lockHead(path)
		if err != nil {
			t.Fatal(err)
		}
		if letGo {
			l.letGo()
		}
		removed := false
		removeHeadLock = func(path string) error {
			if next, err := lockHead(path); err == nil {
				t.Errorf("let go %v: another cleanup took the lock while it was being removed", letGo)
				_ = next.file.Close()
			}
			removed = true
			return os.Remove(path)
		}
		l.release()
		if _, err := os.Stat(path); !removed || !os.IsNotExist(err) {
			t.Errorf("let go %v: the lock stayed: %v", letGo, err)
		}
	}
}
