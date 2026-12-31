package engage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func waitNudgeFile(path string) error {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	return fmt.Errorf("fixture barrier timed out: %s", path)
}

type admissionResumeLauncher struct {
	fakeLauncher
	root, worker string
}

func (l *admissionResumeLauncher) Resume(_ context.Context, e *driver.Engagement, message string) (*envelope.Envelope, error) {
	b, _ := json.Marshal(map[string]interface{}{"turn": e.Turn, "message": message, "worker": l.worker})
	if err := os.WriteFile(filepath.Join(l.root, "invoked-"+l.worker), b, 0600); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("fixture unresolved resume")
}

func TestNudgeAdmissionProcessHelper(t *testing.T) {
	root := os.Getenv("PEER_NUDGE_ADMISSION_FIXTURE")
	if root == "" {
		return
	}
	worker := os.Getenv("PEER_NUDGE_ADMISSION_WORKER")
	opts := testNudgeOptions(root)
	opts.SessionID = "admission-" + worker
	opts.ResolveLauncher = func(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		// ResolveLauncher runs after the real Nudge row load. Both independent
		// processes therefore hold the same turn/state snapshot before release.
		if err := os.WriteFile(filepath.Join(root, "ready-"+worker), []byte("snapshot-loaded"), 0600); err != nil {
			return nil, "", "", err
		}
		if err := waitNudgeFile(filepath.Join(root, "release")); err != nil {
			return nil, "", "", err
		}
		return &admissionResumeLauncher{fakeLauncher: fakeLauncher{seat: "gemini"}, root: root, worker: worker}, model, effort, nil
	}
	_, err := Nudge(context.Background(), "eng_nudge_admission", "message-"+worker, opts)
	if err == nil {
		t.Fatal("fixture expected unresolved Resume or admission refusal")
	}
	if err := os.WriteFile(filepath.Join(root, "result-"+worker), []byte(err.Error()), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestNudgeAdmissionAcrossProcesses(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	continuation := "fixture-before"
	workdir := filepath.Join(root, "worktree")
	row := nudgeTestRow("eng_nudge_admission", "gemini", &registry.ContinuationRef{Kind: "conversation", ID: &continuation, Scope: envelope.ScopeAnySession}, &workdir)
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	children := make([]*exec.Cmd, 2)
	for i := range children {
		c := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestNudgeAdmissionProcessHelper$", "-test.count=1")
		c.Env = append(os.Environ(), "PEER_NUDGE_ADMISSION_FIXTURE="+root, "PEER_NUDGE_ADMISSION_WORKER="+strconv.Itoa(i))
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		children[i] = c
		t.Cleanup(func() {
			if c.Process != nil {
				_ = c.Process.Kill()
			}
		})
	}
	for i := range children {
		if err := waitNudgeFile(filepath.Join(root, "ready-"+strconv.Itoa(i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "release"), []byte("both hold turn4 idle"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, c := range children {
		if err := c.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	invocations := []string{}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "invoked-") {
			b, e := os.ReadFile(filepath.Join(root, entry.Name()))
			if e != nil {
				t.Fatal(e)
			}
			invocations = append(invocations, string(b))
		}
	}
	persisted, err := registry.Load(opts.RegistryRoot, row.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("independent-process invocations=%v; final state=%s turns=%d", invocations, persisted.State, persisted.Turns)
	if len(invocations) != 1 {
		t.Fatalf("same-turn admission: got %d provider Resume calls from two turn4 snapshots, want exactly1: %v", len(invocations), invocations)
	}
	if persisted.State != registry.StateInvoking || persisted.Turns != 4 {
		t.Fatalf("unresolved invocation changed turn/state: %+v", persisted)
	}
	blobs := nudgeFixtureInventory(t, opts.BlobRoot)
	if len(blobs) != 1 {
		t.Fatalf("rejected admission wrote brief: actual blob files=%d, want1", len(blobs))
	}
}

func nudgeFixtureInventory(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[path] = string(b) + info.Mode().String() + info.ModTime().String()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNudgeAdmissionStateCompatibility(t *testing.T) {
	for _, state := range []registry.State{registry.StateIdle, registry.StateError, registry.StateMinting, registry.StateInvoking, registry.StateRetired} {
		t.Run(string(state), func(t *testing.T) {
			root := t.TempDir()
			opts := testNudgeOptions(root)
			handle := "recorded-conversation"
			row := nudgeTestRow("eng_state_matrix", "gemini", &registry.ContinuationRef{Kind: "conversation", ID: &handle, Scope: envelope.ScopeAnySession}, nil)
			row.State = state
			if err := registry.Create(opts.RegistryRoot, row); err != nil {
				t.Fatal(err)
			}
			launcher := &echoResumeLauncher{fakeLauncher: fakeLauncher{seat: "gemini", fsHonorOnly: true}, nextID: "next-conversation", response: filepath.Join(root, "body")}
			opts.ResolveLauncher = func(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				return launcher, model, effort, nil
			}
			before := nudgeFixtureInventory(t, root)
			result, err := Nudge(context.Background(), row.EngagementID, "literal followup", opts)
			if state == registry.StateIdle || state == registry.StateError {
				if err != nil || result == nil || result.Failed || launcher.calls != 1 {
					t.Fatalf("legitimate %s resume failed: %+v %v calls%d", state, result, err, launcher.calls)
				}
				actual, err := registry.Load(opts.RegistryRoot, row.EngagementID)
				if err != nil {
					t.Fatal(err)
				}
				if actual.State != registry.StateIdle || actual.Turns != 5 || launcher.received.Turn != 5 || *launcher.received.Continuation.ID != handle {
					t.Fatal("legitimate recorded turn/continuation changed")
				}
				captured, err := os.ReadFile(filepath.Join(opts.EnvelopeRoot, row.EngagementID, "5.json"))
				if err != nil {
					t.Fatal(err)
				}
				var env envelope.Envelope
				if err = json.Unmarshal(captured, &env); err != nil {
					t.Fatal(err)
				}
				events, err := os.ReadFile(filepath.Join(opts.LogDir, "events.jsonl"))
				if err != nil {
					t.Fatal(err)
				}
				if env.Turn != 5 || env.EngagementID != row.EngagementID || !strings.Contains(string(events), "engagement_captured") || !strings.Contains(string(events), row.EngagementID) {
					t.Fatal("successful nudge did not persist corresponding envelope/event evidence")
				}
			} else {
				if err == nil || launcher.calls != 0 {
					t.Fatalf("active/retired state invoked: %s %v calls%d", state, err, launcher.calls)
				}
				if !reflect.DeepEqual(before, nudgeFixtureInventory(t, root)) {
					t.Fatal("precondition rejection wrote brief/events/registry")
				}
			}
		})
	}
}

func TestNudgeAdmissionRejectsStaleSnapshot(t *testing.T) {
	for _, field := range []string{"turn", "state", "continuation_id", "continuation_kind", "continuation_scope", "seat", "model", "workdir"} {
		t.Run(field, func(t *testing.T) {
			root := t.TempDir()
			opts := testNudgeOptions(root)
			handle := "before"
			workdir := filepath.Join(root, "worktree")
			row := nudgeTestRow("eng_stale_snapshot", "gemini", &registry.ContinuationRef{Kind: "conversation", ID: &handle, Scope: envelope.ScopeAnySession}, &workdir)
			if err := registry.Create(opts.RegistryRoot, row); err != nil {
				t.Fatal(err)
			}
			launcher := &echoResumeLauncher{fakeLauncher: fakeLauncher{seat: "gemini"}, nextID: "next", response: filepath.Join(root, "body")}
			var afterConcurrentChange map[string]string
			opts.ResolveLauncher = func(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				// A real separate registry transaction changes the loaded snapshot before
				// admission, including idle->error where both states are admissible.
				_, err := registry.Update(opts.RegistryRoot, row.EngagementID, func(current *registry.Row) error {
					switch field {
					case "turn":
						current.Turns++
					case "state":
						current.State = registry.StateError
					case "continuation_id":
						v := "different"
						current.Continuation.ID = &v
					case "continuation_kind":
						current.Continuation.Kind = "thread"
					case "continuation_scope":
						current.Continuation.Scope = envelope.ScopeOwningSession
					case "seat":
						current.Seat = "codex"
					case "model":
						current.ModelRequested = "changed-model"
					case "workdir":
						v := filepath.Join(root, "other-worktree")
						current.Workdir = &v
					}
					return nil
				})
				if err != nil {
					return nil, "", "", err
				}
				if _, err := registry.TrustAll(opts.RegistryRoot); err != nil {
					return nil, "", "", err
				}
				afterConcurrentChange = nudgeFixtureInventory(t, root)
				return launcher, model, effort, nil
			}
			_, err := Nudge(context.Background(), row.EngagementID, "must not persist this intervention", opts)
			var refused *NudgeAdmissionError
			if !errors.As(err, &refused) || refused.Reason != "snapshot_changed" || launcher.calls != 0 {
				t.Fatalf("stale %s snapshot admitted: %v calls%d", field, err, launcher.calls)
			}
			if !reflect.DeepEqual(afterConcurrentChange, nudgeFixtureInventory(t, root)) {
				t.Fatal("stale admission modified current owner row or wrote intervention")
			}
		})
	}
}

func TestNudgeAdmissionPreparationFailureHoldsWithoutResume(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	handle := "before"
	workdir := filepath.Join(root, "worktree")
	row := nudgeTestRow("eng_prep_failure", "gemini", &registry.ContinuationRef{Kind: "conversation", ID: &handle, Scope: envelope.ScopeAnySession}, &workdir)
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatal(err)
	}
	opts.BlobRoot = filepath.Join(root, "blob-root-file")
	if err := os.WriteFile(opts.BlobRoot, []byte("fixture file blocks blob directory"), 0600); err != nil {
		t.Fatal(err)
	}
	launcher := &echoResumeLauncher{fakeLauncher: fakeLauncher{seat: "gemini"}, nextID: "next", response: filepath.Join(root, "body")}
	opts.ResolveLauncher = func(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return launcher, model, effort, nil
	}
	_, err := Nudge(context.Background(), row.EngagementID, "first preparation attempt", opts)
	var held *NudgePreparationError
	if !errors.As(err, &held) || !strings.Contains(err.Error(), "write brief blob") || !strings.Contains(err.Error(), "before provider Resume; recovery required") || launcher.calls != 0 {
		t.Fatalf("preparation failure did not precede Resume: %v calls%d", err, launcher.calls)
	}
	actual, err := registry.Load(opts.RegistryRoot, row.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if actual.State != registry.StateInvoking || actual.Turns != 4 {
		t.Fatal("admission-held failure was reset or fabricated a captured turn")
	}
	if _, err = os.Stat(opts.LogDir); !os.IsNotExist(err) {
		t.Fatal("failed brief preparation created event directory")
	}
	before := nudgeFixtureInventory(t, root)
	_, err = Nudge(context.Background(), row.EngagementID, "second attempt must refuse", opts)
	var refused *NudgeAdmissionError
	if !errors.As(err, &refused) || launcher.calls != 0 {
		t.Fatalf("ambiguous held admission retried: %v", err)
	}
	if !reflect.DeepEqual(before, nudgeFixtureInventory(t, root)) {
		t.Fatal("failed retry reset another admission or persisted a brief")
	}
	t.Logf("admission held: registry invoking/turn4; error=write brief blob; Resume calls=0; event directory absent; no rollback/retry")
}

func TestNudgeAdmissionEventPreparationFailure(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	handle := "before"
	workdir := filepath.Join(root, "worktree")
	row := nudgeTestRow("eng_event_prep_failure", "gemini", &registry.ContinuationRef{Kind: "conversation", ID: &handle, Scope: envelope.ScopeAnySession}, &workdir)
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(opts.LogDir, []byte("fixture file blocks event directory"), 0600); err != nil {
		t.Fatal(err)
	}
	launcher := &echoResumeLauncher{fakeLauncher: fakeLauncher{seat: "gemini"}, nextID: "next", response: filepath.Join(root, "body")}
	opts.ResolveLauncher = func(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return launcher, model, effort, nil
	}
	_, err := Nudge(context.Background(), row.EngagementID, "event preparation attempt", opts)
	var held *NudgePreparationError
	if !errors.As(err, &held) || held.Operation != "open event writer" || launcher.calls != 0 {
		t.Fatalf("event failure was not diagnosed before Resume: %v calls%d", err, launcher.calls)
	}
	actual, err := registry.Load(opts.RegistryRoot, row.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	blobs := nudgeFixtureInventory(t, opts.BlobRoot)
	marker, err := os.ReadFile(opts.LogDir)
	if err != nil {
		t.Fatal(err)
	}
	if actual.State != registry.StateInvoking || actual.Turns != 4 || len(blobs) != 1 || string(marker) != "fixture file blocks event directory" {
		t.Fatal("event-preparation failure state/brief/event inventories wrong")
	}
	if _, err = os.Stat(opts.EnvelopeRoot); !os.IsNotExist(err) {
		t.Fatal("preparation failure fabricated envelope")
	}
	t.Log("admission held: invoking/turn4; brief entries1; event-root remains original file; envelope absent; Resume calls0; recovery required")
}
