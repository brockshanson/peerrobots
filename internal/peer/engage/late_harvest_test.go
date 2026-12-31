package engage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type retiringLauncher struct {
	fakeLauncher
	root string
}

func (l *retiringLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	env, err := l.fakeLauncher.Invoke(ctx, e, brief)
	if err != nil {
		return nil, err
	}
	_, err = registry.Update(l.root, e.EngagementID, func(row *registry.Row) error {
		if row.State != registry.StateInvoking {
			return fmt.Errorf("expected invoking, got %s", row.State)
		}
		row.State = registry.StateRetired
		return nil
	})
	return env, err
}

func (l *retiringLauncher) Resume(ctx context.Context, e *driver.Engagement, message string) (*envelope.Envelope, error) {
	return l.Invoke(ctx, e, message)
}

func checkLateReceipt(t *testing.T, env *envelope.Envelope, blobRoot, warning string) {
	t.Helper()
	if env == nil || env.EngagementID == "" || env.Status != envelope.StatusSuccess {
		t.Fatalf("missing successful late envelope: %+v", env)
	}
	b, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	rel := filepath.Join("sha256", fmt.Sprintf("%x.raw", sha256.Sum256(b)))
	path := filepath.Join(blobRoot, rel)
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, b) {
		t.Errorf("late receipt absent or incorrect in configured store: %v", err)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("PEERROBOTS_DIR"), "blobs", rel)); !os.IsNotExist(err) {
		t.Errorf("late receipt reached the fallback store: %v", err)
	}
	if !strings.Contains(warning, "warning: "+env.EngagementID+": answer arrived after it was retired; record saved at "+path+" ") {
		t.Errorf("missing late receipt location in diagnostic: %q", warning)
	}
}

func TestHireLateReceiptUsesConfiguredStore(t *testing.T) {
	t.Setenv("PEERROBOTS_DIR", t.TempDir())
	opts := testHireOpts(t, gitTestRepo(t))
	var warning bytes.Buffer
	opts.Stderr = &warning
	l := &retiringLauncher{fakeLauncher: fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}, root: opts.RegistryRoot}
	r, err := Hire(context.Background(), opts, l)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Voices) != 1 || !r.Voices[0].Failed {
		t.Fatal("retired hire was not reported as failed")
	}
	checkLateReceipt(t, r.Voices[0].Envelope, opts.BlobRoot, warning.String())
}

func TestNudgeLateReceiptUsesConfiguredStore(t *testing.T) {
	t.Setenv("PEERROBOTS_DIR", t.TempDir())
	opts := testNudgeOptions(t.TempDir())
	var warning bytes.Buffer
	opts.Stderr = &warning
	workdir, prior := t.TempDir(), "test-conversation"
	row := nudgeTestRow("eng_late_nudge", "gemini", &registry.ContinuationRef{Kind: "conversation", ID: &prior, Scope: envelope.ScopeAnySession}, &workdir)
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatal(err)
	}
	opts.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return &retiringLauncher{fakeLauncher: fakeLauncher{seat: "gemini", fsHonorOnly: true, skipArtifactWrite: true, invokeEnv: successEnvelope(t)}, root: opts.RegistryRoot}, model, effort, nil
	}
	r, err := Nudge(context.Background(), row.EngagementID, "another turn", opts)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Failed {
		t.Fatal("retired nudge was not reported as failed")
	}
	checkLateReceipt(t, r.Envelope, opts.BlobRoot, warning.String())
}
