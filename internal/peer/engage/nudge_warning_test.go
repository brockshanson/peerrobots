package engage

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type warnedLauncher struct {
	echoResumeLauncher
	granted fence.Profile
	stderr  *bytes.Buffer
	before  string
}

func (l *warnedLauncher) Fence(fence.Request) (fence.Profile, error) { return l.granted, nil }

func (l *warnedLauncher) Resume(ctx context.Context, e *driver.Engagement, message string) (*envelope.Envelope, error) {
	l.before = l.stderr.String()
	return l.echoResumeLauncher.Resume(ctx, e, message)
}

func TestNudge_NamesUnenforcedLimitsBeforeTheSeatStarts(t *testing.T) {
	for _, held := range []bool{false, true} {
		root := t.TempDir()
		opts := testNudgeOptions(root)
		workdir := filepath.Join(root, "worktree")
		if err := os.MkdirAll(workdir, 0o755); err != nil {
			t.Fatal(err)
		}
		prior := "conversation-before"
		row := nudgeTestRow("eng_nudge_warning", "gemini", &registry.ContinuationRef{Kind: "conversation", ID: &prior, Scope: envelope.ScopeAnySession}, &workdir)
		row.FenceRequest = DefaultAskRequest()
		granted := completeNudgeFence()
		for slat, limit := range granted {
			if held || slat == fence.SlatFS {
				limit.Enforcement = fence.Enforced
				granted[slat] = limit
			}
		}
		if err := registry.Create(opts.RegistryRoot, row); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		opts.Stderr = &stderr
		launcher := &warnedLauncher{echoResumeLauncher: echoResumeLauncher{response: filepath.Join(root, "answer"), nextID: "conversation-after"}, granted: granted, stderr: &stderr}
		opts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
			return launcher, row.ModelRequested, "", nil
		}
		if _, err := Nudge(context.Background(), row.EngagementID, "follow up", opts); err != nil {
			t.Fatal(err)
		}
		want := fence.WarningLine("gemini", granted)
		if want != "" {
			want += "\n"
		}
		if launcher.calls != 1 || launcher.before != want || held != (want == "") {
			t.Fatalf("held %v: the seat started after %q, want %q", held, launcher.before, want)
		}
	}
}
