// hire_capture_pathspec_test.go proves hire's assigned .result marker —
// which worktree.Capture would otherwise sweep into the delivered branch
// like any other file — must be excluded from that commit. The blob
// invokeHireVoice already writes via enforceAssignedArtifact (artifact.go)
// is the durable record; a second copy riding in the git history is not
// wanted.
package engage

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

type deliverableWritingLauncher struct {
	fakeLauncher
	deliverableName    string
	deliverableContent string
}

func (l *deliverableWritingLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	env, err := l.fakeLauncher.Invoke(ctx, e, brief)
	if err != nil || env == nil || env.Status != envelope.StatusSuccess || e.Workdir == nil {
		return env, err
	}
	path := filepath.Join(*e.Workdir, l.deliverableName)
	if werr := os.WriteFile(path, []byte(l.deliverableContent), 0o644); werr != nil {
		panic(werr)
	}
	return env, err
}

func TestHire_CapturedCommit_ExcludesAssignedArtifactMarker(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	launcher := &deliverableWritingLauncher{
		fakeLauncher:       fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
		deliverableName:    "deliverable.txt",
		deliverableContent: "real lane output\n",
	}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	v := result.Voices[0]
	if v.Failed || v.Refused {
		t.Fatalf("expected success, got failed=%v refused=%v env=%+v", v.Failed, v.Refused, v.Envelope)
	}
	if !v.Capture.Captured {
		t.Fatalf("expected a capture commit for the real deliverable, got %+v", v.Capture)
	}

	markerName := v.EngagementID + ".result"
	cmd := exec.Command("git", "show", "--name-only", "--format=", "HEAD")
	cmd.Dir = v.Workdir
	out, gerr := cmd.CombinedOutput()
	if gerr != nil {
		t.Fatalf("git show: %v\n%s", gerr, out)
	}
	files := string(out)
	if !strings.Contains(files, "deliverable.txt") {
		t.Errorf("captured commit is missing the real deliverable; contains:\n%s", files)
	}
	if strings.Contains(files, markerName) {
		t.Errorf("captured commit must NOT contain the assigned artifact marker %s; contains:\n%s", markerName, files)
	}

	if v.Envelope == nil || v.Envelope.Response == nil {
		t.Fatalf("expected the artifact contract to leave a Response pointing at the artifact blob, got %+v", v.Envelope)
	}
}
