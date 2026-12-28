package engage

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

type nudgeCaptureWritingLauncher struct {
	echoResumeLauncher
	deliverableName string
	deliverableBody string
	writeArtifact   bool
	identityChanged bool
	lockPath        string
	lockErr         error
}

func (l *nudgeCaptureWritingLauncher) Resume(ctx context.Context, e *driver.Engagement, message string) (*envelope.Envelope, error) {
	if e.Workdir == nil {
		return nil, os.ErrNotExist
	}
	if err := os.WriteFile(filepath.Join(*e.Workdir, l.deliverableName), []byte(l.deliverableBody), 0o644); err != nil {
		return nil, err
	}
	if l.writeArtifact {
		if err := os.WriteFile(filepath.Join(*e.Workdir, e.EngagementID+".result"), []byte("assigned artifact"), 0o644); err != nil {
			return nil, err
		}
	}
	env, err := l.echoResumeLauncher.Resume(ctx, e, message)
	if err != nil || l.lockPath != "" || l.lockErr != nil {
		return env, err
	}
	if l.identityChanged {
		request := make(fence.Request, len(fence.AllSlats))
		for _, slat := range fence.AllSlats {
			request[slat] = e.Fence[slat].Mode
		}
		env.Fence = postRunHashDowngrade(request)
		env.FenceDowngrade = postRunHashDowngradeRecord(request)
	}
	if l.deliverableName == "capture-fails.txt" {
		l.lockPath, l.lockErr = precreateCurrentIndexLock(*e.Workdir)
	}
	return env, nil
}

func nudgeCaptureFixture(t *testing.T, id, verb string) (NudgeOptions, *registry.Row, string, string) {
	t.Helper()
	repoRoot := gitTestRepo(t)
	root := t.TempDir()
	branch := worktree.BranchName("gemini", id)
	workdir, err := worktree.Create(context.Background(), repoRoot, filepath.Join(root, "worktrees"), id, branch, "")
	if err != nil {
		t.Fatalf("create linked worktree: %v", err)
	}
	base, err := worktree.ResolveRef(context.Background(), repoRoot, "HEAD")
	if err != nil {
		t.Fatalf("resolve hire base: %v", err)
	}
	continuation := "conversation-before"
	row := nudgeTestRow(id, "gemini", &registry.ContinuationRef{
		Kind: "conversation", ID: &continuation, Scope: envelope.ScopeAnySession,
	}, &workdir)
	row.Verb = verb
	row.FenceRequest = fence.Request{
		fence.SlatFS:       "worktree",
		fence.SlatLedger:   "none",
		fence.SlatNet:      "deny",
		fence.SlatServices: "deny",
		fence.SlatSecrets:  "deny",
	}
	if verb == "hire" {
		row.BaseCommit = base
		row.Fence[fence.SlatFS] = fence.SlatProfile{Mode: "worktree", Enforcement: fence.Honor, HonorReason: fence.ReasonUnmeasured}
	}
	opts := testNudgeOptions(root)
	opts.RepoRoot = repoRoot
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}
	return opts, row, repoRoot, branch
}

func resumeCaptureLauncher(root, name, body string) *nudgeCaptureWritingLauncher {
	return &nudgeCaptureWritingLauncher{
		echoResumeLauncher: echoResumeLauncher{
			fakeLauncher: fakeLauncher{seat: "gemini", fsHonorOnly: true},
			nextID:       "conversation-after",
			response:     filepath.Join(root, "response"),
		},
		deliverableName: name,
		deliverableBody: body,
	}
}

func resolveNudgeCapture(launcher driver.Launcher) func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
	return func(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return launcher, model, effort, nil
	}
}

func gitBranchFile(t *testing.T, repoRoot, branch, name string) string {
	t.Helper()
	cmd := exec.Command("git", "show", branch+":"+name)
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git show %s:%s: %v\n%s", branch, name, err, out)
	}
	return string(out)
}

func gitBranchHead(t *testing.T, repoRoot, branch string) string {
	t.Helper()
	cmd := exec.Command("git", "log", "-1", "--format=%H%x00%s", branch)
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git log %s: %v\n%s", branch, err, out)
	}
	return string(out)
}

func TestNudge_HireCapturesResumedWorktree(t *testing.T) {
	opts, row, repoRoot, branch := nudgeCaptureFixture(t, "eng_nudge_hire_capture", "hire")
	launcher := resumeCaptureLauncher(t.TempDir(), "nudge-deliverable.txt", "turn two work\n")
	launcher.writeArtifact = true
	opts.ResolveLauncher = resolveNudgeCapture(launcher)

	result, err := Nudge(context.Background(), row.EngagementID, "continue", opts)
	if err != nil {
		t.Fatalf("Nudge: %v", err)
	}
	if result.Failed || result.Refused {
		t.Fatalf("capture nudge result failed=%v refused=%v env=%+v", result.Failed, result.Refused, result.Envelope)
	}
	if got := result.Envelope.WorktreeCaptureSHA; len(got) != 40 {
		t.Fatalf("worktree capture SHA = %q, want a commit SHA", got)
	}
	parts := strings.Split(strings.TrimSpace(gitBranchHead(t, repoRoot, branch)), "\x00")
	if len(parts) != 2 || parts[0] != result.Envelope.WorktreeCaptureSHA || parts[1] != "chore(hire): capture lane work ("+row.EngagementID+")" {
		t.Fatalf("capture commit = %q, want reported SHA and hire capture subject", parts)
	}
	if got := strings.TrimSpace(gitBranchFile(t, repoRoot, branch, "nudge-deliverable.txt")); got != "turn two work" {
		t.Fatalf("hire branch deliverable = %q, want resumed turn work", got)
	}
	cmd := exec.Command("git", "cat-file", "-e", branch+":"+row.EngagementID+".result")
	cmd.Dir = repoRoot
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("capture committed assigned result artifact:\n%s", out)
	}
	stored, err := envelope.ReadTurn(opts.EnvelopeRoot, row.EngagementID, row.Turns+1)
	if err != nil {
		t.Fatalf("read resumed envelope: %v", err)
	}
	if stored.WorktreeCaptureSHA != result.Envelope.WorktreeCaptureSHA {
		t.Fatalf("stored capture SHA = %q, returned %q", stored.WorktreeCaptureSHA, result.Envelope.WorktreeCaptureSHA)
	}
	event := lastEventDataForTest(t, opts.LogDir, row.EngagementID, string(pevent.EngagementCaptured))
	effect, ok := event["effect_observation"].(map[string]interface{})
	if !ok || effect["basis"] != "base" || effect["added"] != float64(1) || effect["deleted"] != float64(0) {
		t.Fatalf("nudge capture effect = %+v, want +1/-0 against recorded base", effect)
	}
}

func TestNudge_HireCaptureFailureTerminalizesResumedTurn(t *testing.T) {
	opts, row, _, _ := nudgeCaptureFixture(t, "eng_nudge_hire_capture_failure", "hire")
	launcher := resumeCaptureLauncher(t.TempDir(), "capture-fails.txt", "turn two work\n")
	opts.ResolveLauncher = resolveNudgeCapture(launcher)

	result, err := Nudge(context.Background(), row.EngagementID, "continue", opts)
	if err != nil {
		t.Fatalf("Nudge: %v", err)
	}
	if launcher.lockErr != nil {
		t.Fatalf("prepare current index lock: %v", launcher.lockErr)
	}
	if result == nil || !result.Failed || result.Refused {
		t.Fatalf("capture failure result = %+v, want terminal failure", result)
	}
	if result.Envelope == nil || result.Envelope.Status != envelope.StatusError {
		t.Fatalf("capture failure envelope = %+v, want error", result.Envelope)
	}
	if result.Envelope.Error == nil || result.Envelope.Error.Code != "worktree_capture_failed" {
		t.Fatalf("capture failure error = %+v, want worktree_capture_failed", result.Envelope.Error)
	}
	if result.Envelope.WorktreeCaptureSHA != "" {
		t.Fatalf("failed capture SHA = %q, want empty", result.Envelope.WorktreeCaptureSHA)
	}
	stored, err := envelope.ReadTurn(opts.EnvelopeRoot, row.EngagementID, row.Turns+1)
	if err != nil {
		t.Fatalf("read failed resumed envelope: %v", err)
	}
	if stored.Error == nil || stored.Error.Code != "worktree_capture_failed" {
		t.Fatalf("stored capture failure = %+v", stored.Error)
	}
}

func TestNudge_HirePostRunIdentityChangeWithholdsCapture(t *testing.T) {
	opts, row, repoRoot, branch := nudgeCaptureFixture(t, "eng_nudge_hire_identity_change", "hire")
	launcher := resumeCaptureLauncher(t.TempDir(), "unmeasured-turn.txt", "must not land\n")
	launcher.writeArtifact = true
	launcher.identityChanged = true
	opts.ResolveLauncher = resolveNudgeCapture(launcher)

	result, err := Nudge(context.Background(), row.EngagementID, "continue", opts)
	if err != nil {
		t.Fatalf("Nudge: %v", err)
	}
	if !result.Failed || result.Refused || result.Envelope == nil || result.Envelope.Error == nil || result.Envelope.Error.Code != "worktree_capture_failed" {
		t.Fatalf("identity-changed hire nudge = %+v, want capture refusal preserving an error envelope", result)
	}
	if result.Envelope.Response == nil || result.Envelope.WorktreeCaptureSHA != "" {
		t.Fatalf("capture refusal lost response or reported a capture SHA: %+v", result.Envelope)
	}
	cmd := exec.Command("git", "cat-file", "-e", branch+":unmeasured-turn.txt")
	cmd.Dir = repoRoot
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("post-run identity-changed work was captured:\n%s", out)
	}
	persisted, err := registry.Load(opts.RegistryRoot, row.EngagementID)
	if err != nil || persisted.PostRunFenceDowngrade == nil || persisted.PostRunFenceDowngrade.Reason != envelope.FenceDowngradeReasonBinaryIdentityChanged {
		t.Fatalf("persisted taint = %+v, %v", persisted, err)
	}
}

func TestNudge_AskDoesNotCaptureResumedWorktree(t *testing.T) {
	opts, row, repoRoot, branch := nudgeCaptureFixture(t, "eng_nudge_ask_no_capture", "ask")
	launcher := resumeCaptureLauncher(t.TempDir(), "ask-only.txt", "must remain in lane\n")
	opts.ResolveLauncher = resolveNudgeCapture(launcher)

	result, err := Nudge(context.Background(), row.EngagementID, "continue", opts)
	if err != nil {
		t.Fatalf("Nudge: %v", err)
	}
	if result.Failed || result.Refused {
		t.Fatalf("ask nudge result failed=%v refused=%v env=%+v", result.Failed, result.Refused, result.Envelope)
	}
	if result.Envelope.WorktreeCaptureSHA != "" {
		t.Fatalf("ask nudge capture SHA = %q, want none", result.Envelope.WorktreeCaptureSHA)
	}
	cmd := exec.Command("git", "cat-file", "-e", branch+":ask-only.txt")
	cmd.Dir = repoRoot
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("ask nudge unexpectedly captured lane work:\n%s", out)
	}
}
