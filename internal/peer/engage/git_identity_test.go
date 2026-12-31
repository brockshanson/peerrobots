package engage

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

func withoutGitSettings(t *testing.T, repo string, guess bool) {
	t.Helper()
	home := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME"} {
		t.Setenv(name, home)
	}
	for _, name := range []string{"EMAIL", "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(name, "")
	}
	gitOutputForHarvest(t, repo, "config", "--remove-section", "user")
	if !guess {
		gitOutputForHarvest(t, repo, "config", "user.useConfigOnly", "true")
	}
}

func checkPeerCommitted(t *testing.T, repo, ref string, env *envelope.Envelope) {
	t.Helper()
	if got := gitOutputForHarvest(t, repo, "log", "-1", "--format=%an <%ae>/%cn <%ce>", ref); got != worktree.PeerIdentity+"/"+worktree.PeerIdentity {
		t.Errorf("%s was committed by %q", ref, got)
	}
	if env.Error != nil || env.WorktreeCaptureSHA == "" {
		t.Errorf("the work was not saved: %+v", env.Error)
	}
	if n := len(slices.DeleteFunc(slices.Clone(env.Warnings), func(w envelope.Warning) bool {
		return w.Code != envelope.WarningCodeNoGitIdentity || !strings.Contains(w.Message, worktree.PeerIdentity)
	})); n != 1 {
		t.Errorf("the result says who committed %d times: %+v", n, env.Warnings)
	}
}

func TestAHireWithNoGitIdentityIsSavedAndLands(t *testing.T) {
	repo := gitTestRepo(t)
	withoutGitSettings(t, repo, false)
	opts, result, _ := plainHire(t, repo, "")
	id := result.Voices[0].EngagementID
	branch := worktree.BranchName(opts.Seat, id)
	checkPeerCommitted(t, repo, branch, result.Voices[0].Envelope)
	preview, err := PreviewHireLand(context.Background(), opts, id, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyHireLand(context.Background(), opts, id, preview.PreviewID, HireLandOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := gitOutputForHarvest(t, repo, "rev-parse", "HEAD"); got != preview.VoiceOID {
		t.Errorf("landed %s, want %s", got, preview.VoiceOID)
	}
	checkPeerCommitted(t, repo, "HEAD", result.Voices[0].Envelope)
}

func TestAHireWithNoGitSettingsAtAllIsSaved(t *testing.T) {
	repo := gitTestRepo(t)
	withoutGitSettings(t, repo, true)
	guess := exec.Command("git", "var", "GIT_COMMITTER_IDENT")
	guess.Dir, guess.Env = repo, seatfile.WithoutGitEnv(os.Environ())
	opts, result, _ := plainHire(t, repo, "")
	voice := result.Voices[0]
	if guess.Run() != nil {
		checkPeerCommitted(t, repo, worktree.BranchName(opts.Seat, voice.EngagementID), voice.Envelope)
	} else if voice.Failed || len(voice.Envelope.Warnings) != 0 {
		t.Errorf("Git guessed a name here, and the hire did not use it: %+v", voice.Envelope)
	}
}

type freshLauncher struct {
	editingLauncher
	t *testing.T
}

func (l freshLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	return editingLauncher{&fakeLauncher{seat: "codex", invokeEnv: successEnvelope(l.t)}}.Invoke(ctx, e, brief)
}

func TestEveryVoiceIsSavedWithNoGitIdentity(t *testing.T) {
	repo := gitTestRepo(t)
	withoutGitSettings(t, repo, false)
	opts := testHireOpts(t, repo)
	opts.Voices = 2
	result, err := hireAttempts(opts, freshLauncher{editingLauncher{&fakeLauncher{seat: "codex"}}, t})
	if err != nil || len(result.Voices) != 2 {
		t.Fatalf("%+v %v", result, err)
	}
	for _, voice := range result.Voices {
		checkPeerCommitted(t, repo, voice.Envelope.WorktreeCaptureSHA, voice.Envelope)
	}
}

func TestAFollowUpWithNoGitIdentityIsSaved(t *testing.T) {
	opts, row, repo, branch := nudgeCaptureFixture(t, "eng_nudge_no_identity", "hire")
	withoutGitSettings(t, repo, false)
	if _, err := registry.TrustAll(opts.RegistryRoot); err != nil {
		t.Fatal(err)
	}
	opts.ResolveLauncher = resolveNudgeCapture(resumeCaptureLauncher(t.TempDir(), "second.txt", "turn two\n"))
	result, err := Nudge(context.Background(), row.EngagementID, "continue", opts)
	if err != nil {
		t.Fatal(err)
	}
	checkPeerCommitted(t, repo, branch, result.Envelope)
}
