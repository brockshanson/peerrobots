package selfcheck

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testKey() Key {
	return Key{Seat: "codex", Path: "/bin/codex", Install: "i", Launch: "l", Job: Hire, Peer: "p", Check: "1",
		System: System{OS: "o", Build: "b", Kernel: "k", CPU: "c", Helpers: map[string]string{"node": "24"}, Settings: map[string]string{"userns": "1"}}}
}

type storeLab struct {
	*Store
	t    *testing.T
	at   time.Time
	runs int
}

func newStoreLab(t *testing.T) *storeLab {
	l := &storeLab{t: t, at: time.Date(2026, 12, 25, 1, 2, 3, 4, time.UTC)}
	l.Store = &Store{Dir: filepath.Join(t.TempDir(), "checks"), Now: func() time.Time { return l.at }}
	return l
}

func (l *storeLab) check(k Key, fresh bool, v Verdict) Result {
	l.t.Helper()
	r, err := l.Check(context.Background(), k, fresh, func(context.Context) Finding { l.runs++; return Finding{Verdict: v, Problem: "why"} })
	if err != nil {
		l.t.Fatal(err)
	}
	return r
}

func (l *storeLab) file(suffix string) string {
	l.t.Helper()
	found, _ := filepath.Glob(filepath.Join(l.Dir, "*"+suffix))
	if len(found) != 1 {
		l.t.Fatalf("%d files end in %s", len(found), suffix)
	}
	return found[0]
}

func TestAnyChangedFieldNeedsANewCheck(t *testing.T) {
	for name, change := range map[string]func(*Key){
		"seat":     func(k *Key) { k.Seat = "x" },
		"path":     func(k *Key) { k.Path = "x" },
		"install":  func(k *Key) { k.Install = "x" },
		"launch":   func(k *Key) { k.Launch = "x" },
		"job":      func(k *Key) { k.Job = FollowUp },
		"worktree": func(k *Key) { k.Worktree = true },
		"peer":     func(k *Key) { k.Peer = "x" },
		"check":    func(k *Key) { k.Check = "x" },
		"os":       func(k *Key) { k.System.OS = "x" },
		"build":    func(k *Key) { k.System.Build = "x" },
		"kernel":   func(k *Key) { k.System.Kernel = "x" },
		"cpu":      func(k *Key) { k.System.CPU = "x" },
		"helper":   func(k *Key) { k.System.Helpers = map[string]string{"node": "25"} },
		"setting":  func(k *Key) { k.System.Settings = map[string]string{"userns": "0"} },
	} {
		l := newStoreLab(t)
		if r := l.check(testKey(), false, Pass); r.Reused || r.Verdict != Pass || r.NotSaved != nil {
			t.Fatalf("first check: %+v", r)
		}
		if r := l.check(testKey(), false, Fail); !r.Reused || r.Verdict != Pass || r.Problem != "why" || !r.CheckedAt.Equal(l.at.Truncate(time.Second)) {
			t.Fatalf("the saved pass was not used: %+v", r)
		}
		k := testKey()
		change(&k)
		if r := l.check(k, false, Fail); r.Reused || l.runs != 2 {
			t.Errorf("%s: a changed key used an old result", name)
		}
	}
}

func TestSavedResultsRunOut(t *testing.T) {
	for _, c := range []struct {
		verdict Verdict
		after   time.Duration
		reused  bool
	}{
		{Pass, 7*24*time.Hour - time.Minute, true}, {Pass, 7 * 24 * time.Hour, false}, {Pass, -time.Hour, false},
		{Fail, 24 * time.Hour, true}, {Fail, 7 * 24 * time.Hour, false},
		{CantFinish, 59 * time.Minute, true}, {CantFinish, time.Hour, false},
	} {
		l := newStoreLab(t)
		l.check(testKey(), false, c.verdict)
		l.at = l.at.Add(c.after)
		if r := l.check(testKey(), false, Pass); r.Reused != c.reused {
			t.Errorf("%v after %v: reused %v", c.verdict, c.after, r.Reused)
		}
	}
	l := newStoreLab(t)
	l.check(testKey(), false, Pass)
	if r := l.check(testKey(), true, Fail); r.Reused || l.check(testKey(), false, Pass).Verdict != Fail {
		t.Error("a fresh check did not replace the saved result")
	}
}

func TestDamagedResultsAreIgnored(t *testing.T) {
	edit := func(field string, value any) func(string) error {
		return func(path string) error {
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				return err
			}
			m[field] = value
			raw, _ = json.Marshal(m)
			return os.WriteFile(path, raw, 0o600)
		}
	}
	other := testKey()
	other.Install = "other"
	for name, damage := range map[string]func(string) error{
		"cut short":     func(p string) error { return os.Truncate(p, 40) },
		"empty":         func(p string) error { return os.Truncate(p, 0) },
		"schema":        edit("schema", 2),
		"verdict":       edit("verdict", "maybe"),
		"another key":   edit("key", other),
		"no date":       edit("checked_at", "0001-01-01T00:00:00Z"),
		"open to all":   func(p string) error { return os.Chmod(p, 0o644) },
		"a link":        func(p string) error { return errors.Join(os.Rename(p, p+".x"), os.Symlink(p+".x", p)) },
		"a shared home": func(p string) error { return os.Chmod(filepath.Dir(p), 0o755) },
	} {
		if runtime.GOOS == "windows" && (strings.HasPrefix(name, "a ") || name == "open to all") {
			continue
		}
		l := newStoreLab(t)
		l.check(testKey(), false, Pass)
		if err := damage(l.file(savedSuffix)); err != nil {
			t.Fatal(err)
		}
		if r := l.check(testKey(), false, Fail); r.Reused || r.Verdict != Fail {
			t.Errorf("%s: a damaged result was used: %+v", name, r)
		} else if (r.NotSaved != nil) != (name == "a shared home") {
			t.Errorf("%s: saving again: %v", name, r.NotSaved)
		}
	}
}

func TestParallelStartsCheckOnce(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "checks")
	var runs, reused atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			r, err := (&Store{Dir: dir}).Check(context.Background(), testKey(), false, func(context.Context) Finding {
				runs.Add(1)
				time.Sleep(100 * time.Millisecond)
				return Finding{Verdict: Pass}
			})
			if err != nil || r.Verdict != Pass {
				t.Errorf("%+v %v", r, err)
			}
			if r.Reused {
				reused.Add(1)
			}
		})
	}
	wg.Wait()
	if runs.Load() != 1 || reused.Load() != 7 {
		t.Errorf("%d checks ran and %d starts reused one", runs.Load(), reused.Load())
	}
}

func TestAStoppedOrUnnamedCheckIsNotSaved(t *testing.T) {
	l := newStoreLab(t)
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := l.Check(ctx, testKey(), false, func(context.Context) Finding { cancel(); return Finding{Verdict: Pass} }); !errors.Is(err, context.Canceled) {
		t.Errorf("a stopped check: %v", err)
	}
	if r := l.check(testKey(), false, Fail); r.Reused {
		t.Error("a stopped check was saved")
	}
	waiting, stop := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer stop()
	l.at = l.at.Add(resultMaxAge)
	_, err := l.Check(context.Background(), testKey(), false, func(context.Context) Finding {
		_, err := l.Check(waiting, testKey(), false, func(context.Context) Finding { return Finding{Verdict: Pass} })
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("a start that gave up waiting: %v", err)
		}
		return Finding{Verdict: Pass}
	})
	if err != nil {
		t.Fatal(err)
	}
	k := testKey()
	k.System.Build = ""
	for range 2 {
		if r := l.check(k, false, Pass); r.Reused || r.NotSaved == nil {
			t.Errorf("a key without the system's build was used: %+v", r)
		}
	}
}

func TestOldResultsAreRemoved(t *testing.T) {
	l := newStoreLab(t)
	l.at = time.Now()
	l.check(testKey(), false, Pass)
	old := l.file(savedSuffix)
	then := l.at.Add(-resultMaxAge - time.Hour)
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	k := testKey()
	k.Install = "next"
	l.check(k, false, Pass)
	if l.file(savedSuffix) == old {
		t.Error("the old result was kept instead of the new one")
	}
}

func TestResultsLiveInPeersOwnDataFolder(t *testing.T) {
	home := t.TempDir()
	s, err := OpenStore(func(name string) string { return map[string]string{"XDG_DATA_HOME": home}[name] })
	if err != nil || s.Dir != filepath.Join(home, "peerrobots", "checks") {
		t.Errorf("%+v %v", s, err)
	}
}

func TestACancelledCheckLeavesNoLock(t *testing.T) {
	l := newStoreLab(t)
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := l.Check(ended, testKey(), false, func(context.Context) Finding { l.runs++; return Finding{} }); !errors.Is(err, context.Canceled) || l.runs != 0 {
		t.Fatalf("%v, %d runs", err, l.runs)
	}
	name, err := testKey().name()
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	unlock, err := l.lock(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}
