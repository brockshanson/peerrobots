//go:build unix

package engage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestResumeAsk_PlanChildWaitsOutTransientBudgetLock(t *testing.T) {
	base := testOpts(t, "plan child")
	okEnv := &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel("gpt-5.6-terra"),
		Usage:           envelope.UnreportedUsage(),
	}
	launchers := []driver.Launcher{
		&fakeLauncher{seat: "codex", invokeEnv: okEnv},
		&fakeLauncher{seat: "codex", invokeEnv: okEnv},
	}
	options := []AskOptions{base, base}
	options[1].Request = "second child"
	plan, err := MintAskPlan(context.Background(), options, launchers)
	if err != nil {
		t.Fatalf("MintAskPlan: %v", err)
	}
	child := plan.Children[0].EngagementID

	// Another admission holds the budget lock for longer than one acquire
	// deadline (2s), then releases it.
	f, err := os.OpenFile(filepath.Join(base.RegistryRoot, ".ask-admissions.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatalf("open budget lock: %v", err)
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		t.Fatalf("hold budget lock: %v", err)
	}
	go func() {
		time.Sleep(2600 * time.Millisecond)
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	}()

	if _, err := ResumeAsk(context.Background(), child, plan.Options[0], launchers[0]); err != nil {
		t.Fatalf("ResumeAsk under a transient budget lock: %v", err)
	}
	row, err := registry.Load(base.RegistryRoot, child)
	if err != nil {
		t.Fatalf("load child: %v", err)
	}
	if row.State != registry.StateIdle {
		t.Fatalf("child state = %s, want idle", row.State)
	}
}
