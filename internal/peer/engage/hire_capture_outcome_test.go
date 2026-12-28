// hire_capture_outcome_test.go pins the hire-capture outcome fix against
// real git: before this fix, captureHireWorktree only ever set
// env.WorktreeCaptureSHA on the Captured branch, leaving both AlreadyClean
// paths — including the "branch == base" zero-diff case the bead names —
// with no capture_sha and no diff_empty signal at all. These drive the
// real Hire() + worktree.Capture path against a real repo, not a fake.
package engage

import (
	"context"
	"testing"
)

func TestHire_CaptureOutcome_AlreadyClean_DiffEmptyTrue(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	v := result.Voices[0]
	if v.Failed || v.Refused {
		t.Fatalf("expected success, got failed=%v refused=%v", v.Failed, v.Refused)
	}
	if v.Capture.Captured {
		t.Fatalf("expected AlreadyClean (the fake launcher wrote nothing), got %+v", v.Capture)
	}
	if v.Envelope == nil || v.Envelope.DiffEmpty == nil || !*v.Envelope.DiffEmpty {
		t.Fatalf("expected DiffEmpty=true for a lane that left no work, got %+v", v.Envelope)
	}
	if v.Envelope.WorktreeCaptureSHA == "" {
		t.Fatal("expected WorktreeCaptureSHA to resolve to the branch tip even with nothing newly captured; got empty")
	}
}

func TestHire_CaptureOutcome_RealDiff_DiffEmptyFalse(t *testing.T) {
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
	if !v.Capture.Captured {
		t.Fatalf("expected a capture commit, got %+v", v.Capture)
	}
	if v.Envelope == nil || v.Envelope.DiffEmpty == nil || *v.Envelope.DiffEmpty {
		t.Fatalf("expected DiffEmpty=false for a lane with real content, got %+v", v.Envelope)
	}
	if v.Envelope.WorktreeCaptureSHA != v.Capture.CommitSHA {
		t.Fatalf("WorktreeCaptureSHA = %q, want the capture commit %q", v.Envelope.WorktreeCaptureSHA, v.Capture.CommitSHA)
	}
}
