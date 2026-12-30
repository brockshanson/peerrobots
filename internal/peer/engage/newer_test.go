package engage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func raiseRecordVersion(t *testing.T, root, id string) {
	t.Helper()
	path := filepath.Join(root, id+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raised := bytes.Replace(data, []byte(`"`+registry.SchemaVersion+`"`), []byte(`"3.99.0"`), 1)
	if bytes.Equal(raised, data) {
		t.Fatal("fixture has no version to raise")
	}
	if err := os.WriteFile(path, raised, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestKillLeavesAHireWithANewerCopyAlone(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	parent := mintTestParent(t, opts, "bead-newer-copy", 2)
	current := mintTerminalVoice(t, opts, parent, registry.StateInvoking)
	newer := mintTerminalVoice(t, opts, parent, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parent, []string{current, newer})
	raiseRecordVersion(t, opts.RegistryRoot, newer)

	var refused *registry.NewerRecordError
	if _, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), parent, false); !errors.As(err, &refused) {
		t.Fatalf("kill: %v", err)
	}
	for _, id := range []string{parent, current} {
		if row, err := registry.Load(opts.RegistryRoot, id); err != nil || row.State != registry.StateInvoking {
			t.Errorf("%s changed: %+v %v", id, row, err)
		}
	}
}

func TestReplyStopsBeforeASeatIsChosenForANewerJob(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	id := mintTerminalVoice(t, opts, mintTestParent(t, opts, "bead-newer-reply", 1), registry.StateIdle)
	native := "saved-session"
	if _, err := registry.Update(opts.RegistryRoot, id, func(r *registry.Row) error {
		r.Continuation = &registry.ContinuationRef{Kind: "native_session", ID: &native}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	raiseRecordVersion(t, opts.RegistryRoot, id)
	_, err := Nudge(context.Background(), id, "again", NudgeOptions{
		RegistryRoot: opts.RegistryRoot, LoadRow: registry.LoadForReading,
		ResolveLauncher: func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
			t.Error("chose a seat")
			return nil, "", "", errors.New("chose a seat")
		},
	})
	var refused *registry.NewerRecordError
	if !errors.As(err, &refused) {
		t.Fatalf("nudge: %v", err)
	}
}

func TestLandRefusesANewerHireBeforeItsPreview(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	parent := mintTestParent(t, opts, "bead-newer-land", 1)
	id := mintTerminalVoice(t, opts, parent, registry.StateIdle)
	setVoiceIDs(t, opts.RegistryRoot, parent, []string{id})
	raiseRecordVersion(t, opts.RegistryRoot, id)
	var refused *registry.NewerRecordError
	if _, err := PreviewHireLand(context.Background(), opts, id, HireLandOptions{}); !errors.As(err, &refused) {
		t.Fatalf("land: %v", err)
	}
}
