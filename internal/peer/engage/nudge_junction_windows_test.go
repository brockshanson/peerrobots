package engage

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNudgeCommitsAHireOnceItsJunctionIsDeleted(t *testing.T) {
	opts, row, repoRoot, branch := nudgeCaptureFixture(t, "eng_nudge_junction", "hire")
	outside, link := t.TempDir(), filepath.Join(*row.Workdir, "leak")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v\n%s", err, out)
	}
	opts.ResolveLauncher = resolveNudgeCapture(resumeCaptureLauncher(t.TempDir(), "work.txt", "work\n"))

	refused, err := Nudge(context.Background(), row.EngagementID, "continue", opts)
	if err != nil {
		t.Fatal(err)
	}
	if e := refused.Envelope.Error; e == nil || !strings.Contains(e.Message, "is a junction") || !strings.Contains(e.Message, "peer nudge "+row.EngagementID) {
		t.Fatalf("a hire with a junction = %+v, want a refusal that names the next command", e)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	opts.ResolveLauncher = resolveNudgeCapture(resumeCaptureLauncher(t.TempDir(), "reply.txt", "done\n"))
	done, err := Nudge(context.Background(), row.EngagementID, "Reply with done.", opts)
	if err != nil || done.Failed || done.Envelope.WorktreeCaptureSHA == "" {
		t.Fatalf("nudge after the link is gone = %+v, %v", done, err)
	}
	if got := gitBranchFile(t, repoRoot, branch, "work.txt"); strings.TrimSpace(got) != "work" {
		t.Errorf("the earlier work is not in the commit: %q", got)
	}
}
