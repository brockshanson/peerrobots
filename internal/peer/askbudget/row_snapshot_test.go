package askbudget

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestAdmissionWaitsForRegistryPublicationAndReplacement(t *testing.T) {
	for _, mode := range []string{"publication", "replacement"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			s := service(100)
			seed, e := s.Admit(context.Background(), root, req("eng_publishing"), policy(2))
			if e != nil {
				t.Fatal(e)
			}
			row := &registry.Row{EngagementID: "eng_publishing", Verb: "ask", CreatedAt: seed.EffectiveNow}
			data, e := registry.EncodeStoredRow(row)
			if e != nil {
				t.Fatal(e)
			}
			path := filepath.Join(root, "eng_publishing.json")
			if mode == "replacement" {
				if e = os.WriteFile(path, data, 0600); e != nil {
					t.Fatal(e)
				}
			}
			// This is the exact currently-live registry exclusion protocol: a fresh
			// pid.token file prevents stale-lock takeover. Create writes bytes while
			// holding it; Save/Update replace the row while holding it.
			lock := filepath.Join(root, "eng_publishing.lock")
			if e = os.WriteFile(lock, []byte(fmt.Sprintf("%d.987654321\n", os.Getpid())), 0600); e != nil {
				t.Fatal(e)
			}
			if mode == "publication" {
				if e = os.WriteFile(path, []byte("{"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			entered := make(chan struct{})
			var once sync.Once
			s.afterReadChunk = func() { once.Do(func() { close(entered) }) }
			type result struct {
				d Decision
				e error
			}
			done := make(chan result, 1)
			go func() {
				d, e := s.Admit(context.Background(), root, req("eng_after_writer"), policy(2))
				done <- result{d, e}
			}()
			<-entered
			select {
			case r := <-done:
				t.Fatalf("reader bypassed active registry writer: %+v %v", r.d, r.e)
			case <-time.After(75 * time.Millisecond):
			}
			if mode == "replacement" {
				tmp := path + ".tmp"
				if e = os.WriteFile(tmp, data, 0600); e != nil {
					t.Fatal(e)
				}
				if e = os.Rename(tmp, path); e != nil {
					t.Fatal(e)
				}
			} else {
				if e = os.WriteFile(path, data, 0600); e != nil {
					t.Fatal(e)
				}
			}
			if e = os.Remove(lock); e != nil {
				t.Fatal(e)
			}
			r := <-done
			if r.e != nil || !r.d.Admitted || r.d.CountBefore != 1 || r.d.CountAfter != 2 {
				t.Fatal("complete snapshot must deduplicate original charge", r.d, r.e)
			}
			if e = os.WriteFile(path, []byte("{"), 0600); e != nil {
				t.Fatal(e)
			}
			_, e = s.Admit(context.Background(), root, req("eng_corrupt"), policy(3))
			requireCode(t, e, "budget_evidence_invalid")
		})
	}
}

func TestAdmissionRegistryReadLeaseHonorsDeadline(t *testing.T) {
	root := t.TempDir()
	s := service(100)
	row := &registry.Row{EngagementID: "eng_held", Verb: "ask", CreatedAt: stamp(time.Unix(99, 0))}
	if e := registry.Create(root, row); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(root, "eng_held.lock")
	if e := os.WriteFile(path, []byte(fmt.Sprintf("%d.987654322\n", os.Getpid())), 0600); e != nil {
		t.Fatal(e)
	}
	s.duration = 200 * time.Millisecond
	started := time.Now()
	_, e := s.Admit(context.Background(), root, req("eng_deadline"), policy(3))
	requireCode(t, e, "budget_deadline_exceeded")
	if time.Since(started) > 2*time.Second {
		t.Fatal("registry read lease ignored admission deadline")
	}
}

func TestAdmissionMissingHistoricalRowStillRefuses(t *testing.T) {
	root := t.TempDir()
	s := service(100)
	if _, e := s.Admit(context.Background(), root, req("eng_seed"), policy(3)); e != nil {
		t.Fatal(e)
	}
	row := &registry.Row{EngagementID: "eng_historical", Verb: "ask", CreatedAt: stamp(time.Unix(99, 0))}
	if e := registry.Create(root, row); e != nil {
		t.Fatal(e)
	}
	lock := filepath.Join(root, "eng_historical.lock")
	if e := os.WriteFile(lock, []byte(fmt.Sprintf("%d.987654323\n", os.Getpid())), 0600); e != nil {
		t.Fatal(e)
	}
	entered := make(chan struct{})
	var once sync.Once
	s.afterReadChunk = func() { once.Do(func() { close(entered) }) }
	done := make(chan error, 1)
	go func() { _, e := s.Admit(context.Background(), root, req("eng_after_missing"), policy(3)); done <- e }()
	<-entered
	select {
	case e := <-done:
		t.Fatal("read ignored held historical row", e)
	case <-time.After(75 * time.Millisecond):
	}
	if e := os.Remove(filepath.Join(root, "eng_historical.json")); e != nil {
		t.Fatal(e)
	}
	if e := os.Remove(lock); e != nil {
		t.Fatal(e)
	}
	requireCode(t, <-done, "budget_io_error")
}

func TestAdmissionReadLeaseStaysInsideOpenedRootAfterPathSwap(t *testing.T) {
	base := t.TempDir()
	name := filepath.Join(base, "registry")
	outside := filepath.Join(base, "outside")
	if e := os.Mkdir(name, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(outside, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(name, "eng_original.json"), []byte("original anchored bytes"), 0600); e != nil {
		t.Fatal(e)
	}
	anchor, e := os.OpenRoot(name)
	if e != nil {
		t.Fatal(e)
	}
	defer anchor.Close()
	if e = os.Rename(name, name+"-held"); e != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(e)
		}
		e = registry.WithAdmissionReadLock(context.Background(), anchor, "eng_original", func() error {
			if _, e := os.Lstat(filepath.Join(outside, "eng_original.lock")); !os.IsNotExist(e) {
				t.Fatal("lease escaped root without a completed pathname swap", e)
			}
			if _, e := anchor.Lstat("eng_original.lock"); e != nil {
				t.Fatal("positive anchored lock control", e)
			}
			b, e := readAnchorFixture(anchor, "eng_original.json")
			if e != nil || string(b) != "original anchored bytes" {
				t.Fatal(string(b), e)
			}
			return nil
		})
		if e != nil {
			t.Fatal(e)
		}
		return
	}
	requireAskbudgetSymlink(t, outside, name)
	e = registry.WithAdmissionReadLock(context.Background(), anchor, "eng_original", func() error {
		if _, e := os.Lstat(filepath.Join(outside, "eng_original.lock")); !os.IsNotExist(e) {
			t.Fatal("lease escaped root through mutable pathname", e)
		}
		if _, e := anchor.Lstat("eng_original.lock"); e != nil {
			t.Fatal("positive anchored lock control", e)
		}
		b, e := readAnchorFixture(anchor, "eng_original.json")
		if e != nil || string(b) != "original anchored bytes" {
			t.Fatal(string(b), e)
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	if _, e := anchor.Lstat("eng_original.lock"); !os.IsNotExist(e) {
		t.Fatal("anchored release failed", e)
	}
	// Existing malicious lock symlinks refuse without following or deleting the
	// outside target; stale checks must use the same rooted boundary too.
	outsideTarget := filepath.Join(outside, "token")
	if e = os.WriteFile(outsideTarget, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	requireAskbudgetSymlink(t, outsideTarget, filepath.Join(name+"-held", "eng_original.lock"))
	called := false
	e = registry.WithAdmissionReadLock(context.Background(), anchor, "eng_original", func() error { called = true; return nil })
	if e == nil || called {
		t.Fatal("symlink lock accepted", e)
	}
	b, e := os.ReadFile(outsideTarget)
	if e != nil || string(b) != "keep" {
		t.Fatal("outside target changed", string(b), e)
	}
}

func TestAdmissionReadLeaseTokenReleaseIsBounded(t *testing.T) {
	root := t.TempDir()
	anchor, e := os.OpenRoot(root)
	if e != nil {
		t.Fatal(e)
	}
	defer anchor.Close()
	e = registry.WithAdmissionReadLock(context.Background(), anchor, "eng_bounded", func() error {
		token, e := readAnchorFixture(anchor, "eng_bounded.lock")
		if e != nil {
			t.Fatal(e)
		}
		// The unbounded historical read would TrimSpace this back to our token,
		// then unlink it. Overflow is instead failed closed, leaving evidence.
		payload := append(token, bytes.Repeat([]byte(" "), 1<<20)...)
		return writeAnchorFixture(anchor, "eng_bounded.lock", payload, 0600)
	})
	if e != nil {
		t.Fatal(e)
	}
	info, e := anchor.Lstat("eng_bounded.lock")
	if e != nil || info.Size() < 1<<20 {
		t.Fatal("oversized token was consumed as unbounded custody", info, e)
	}
}

func readAnchorFixture(root *os.Root, name string) ([]byte, error) {
	f, e := root.Open(name)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	return io.ReadAll(f)
}
func writeAnchorFixture(root *os.Root, name string, data []byte, mode os.FileMode) error {
	f, e := root.OpenFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if e != nil {
		return e
	}
	_, e = f.Write(data)
	ce := f.Close()
	if e != nil {
		return e
	}
	return ce
}

func TestAdmissionReadsPastAnOldRowLock(t *testing.T) {
	root := t.TempDir()
	s := service(100)
	row := &registry.Row{EngagementID: "eng_stale", Verb: "ask", CreatedAt: stamp(time.Unix(99, 0)), State: registry.StateIdle}
	if e := registry.Create(root, row); e != nil {
		t.Fatal(e)
	}
	lock := filepath.Join(root, "eng_stale.lock")
	token := []byte("99999999.123\n")
	if e := os.WriteFile(lock, token, 0600); e != nil {
		t.Fatal(e)
	}
	old := time.Now().Add(-365 * 24 * time.Hour)
	if e := os.Chtimes(lock, old, old); e != nil {
		t.Fatal(e)
	}
	before, e := os.Stat(lock)
	if e != nil {
		t.Fatal(e)
	}
	d, e := s.Admit(context.Background(), root, req("eng_before_recovery"), policy(3))
	if e != nil || !d.Admitted || d.CountBefore != 1 {
		t.Fatal("an old lock kept the ask out, or its job was not counted", d, e)
	}
	after, e := os.Stat(lock)
	if e != nil || !os.SameFile(before, after) {
		t.Fatal("reader displaced stale writer token", e)
	}
	b, e := os.ReadFile(lock)
	if e != nil || !bytes.Equal(b, token) {
		t.Fatal("reader changed stale writer custody", string(b), e)
	}
	if _, e := registry.Update(root, row.EngagementID, func(r *registry.Row) error { r.Name = "writer-recovered"; return nil }); e != nil {
		t.Fatal("existing writer canonical stale recovery", e)
	}
	d, e = s.Admit(context.Background(), root, req("eng_after_recovery"), policy(3))
	if e != nil || !d.Admitted || d.CountBefore != 2 {
		t.Fatal("admission after writer recovery", d, e)
	}
}
