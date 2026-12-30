package askbudget

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func age(t *testing.T, path string) {
	t.Helper()
	old := time.Now().Add(-61 * time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

func createJob(t *testing.T, root string) {
	t.Helper()
	if err := registry.Create(root, &registry.Row{EngagementID: "eng_job", Verb: "ask", CreatedAt: stamp(at(99)), State: registry.StateIdle}); err != nil {
		t.Fatal(err)
	}
}

func TestAKillWhileAJobIsSavedKeepsNoAskOutForLong(t *testing.T) {
	if root := os.Getenv("PEER_KILLED_IN"); root != "" {
		_, _ = registry.Update(root, "eng_job", func(*registry.Row) error {
			p, _ := os.FindProcess(os.Getpid())
			_ = p.Kill()
			select {}
		})
	}
	root := t.TempDir()
	createJob(t, root)
	child := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	child.Env = append(os.Environ(), "PEER_KILLED_IN="+root)
	if err := child.Run(); err == nil {
		t.Fatal("the writer was not killed")
	}
	_, err := service(100).Admit(t.Context(), root, req("eng_soon"), policy(9))
	requireCode(t, err, "budget_locked")
	if e := (*Error)(nil); !errors.As(err, &e) || e.Job != "eng_job" {
		t.Errorf("the refusal does not name the job: %v", err)
	}
	age(t, filepath.Join(root, "eng_job.lock"))
	if d := admit(t, service(100), root, "eng_later", policy(9)); d.CountBefore != 1 {
		t.Errorf("counted %d jobs, want the one that was being saved", d.CountBefore)
	}
	if row, err := registry.Update(root, "eng_job", func(r *registry.Row) error { r.Name = "saved"; return nil }); err != nil || row.Name != "saved" {
		t.Errorf("the job can no longer be changed: %v", err)
	}
}

func TestAnAskPastASlowWriterLeavesItsSaveAlone(t *testing.T) {
	root := t.TempDir()
	createJob(t, root)
	lock := filepath.Join(root, "eng_job.lock")
	inside, finish, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := registry.Update(root, "eng_job", func(r *registry.Row) error {
			close(inside)
			<-finish
			r.Name = "slow"
			return nil
		})
		done <- err
	}()
	<-inside
	age(t, lock)
	held, _ := os.ReadFile(lock)
	d := admit(t, service(100), root, "eng_past", policy(9))
	if now, err := os.ReadFile(lock); err != nil || string(now) != string(held) || d.CountBefore != 1 {
		t.Errorf("the writer's lock changed from %q to %q: %v, counted %d", held, now, err, d.CountBefore)
	}
	close(finish)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if row, err := registry.Load(root, "eng_job"); err != nil || row.Name != "slow" {
		t.Errorf("the slow writer's save was lost: %+v %v", row, err)
	}
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Errorf("the slow writer kept its lock: %v", err)
	}
}

func TestAJobReplacedPastAnOldLockIsReadWhole(t *testing.T) {
	root := t.TempDir()
	createJob(t, root)
	lock := filepath.Join(root, "eng_job.lock")
	if err := os.WriteFile(lock, []byte("1.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	age(t, lock)
	anchor, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer anchor.Close()
	path := filepath.Join(root, "eng_job.json")
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	err = registry.WithAdmissionReadLock(t.Context(), anchor, "eng_job", func() error {
		if reads++; reads < 3 {
			return fail("budget_evidence_invalid")
		}
		got, err := anchor.ReadFile("eng_job.json")
		if !json.Valid(got) || string(got) != string(whole) {
			t.Errorf("read %q", got)
		}
		return err
	})
	if err != nil || reads != 3 {
		t.Fatalf("a job replaced during the read kept the ask out: %d reads, %v", reads, err)
	}
	err = registry.WithAdmissionReadLock(t.Context(), anchor, "eng_job", func() error { return fail("budget_evidence_invalid") })
	requireCode(t, err, "budget_evidence_invalid")
}
