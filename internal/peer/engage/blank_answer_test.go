package engage

import (
	"context"
	"io"
	"os"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type replyLauncher struct{ fakeLauncher }

func (l *replyLauncher) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	return l.Invoke(ctx, e, msg)
}

func replyOf(t *testing.T, root, seat, text string) *envelope.Envelope {
	t.Helper()
	ref, err := blob.Write(root, []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version, Seat: seat, DriverTier: "process", Status: envelope.StatusSuccess,
		Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("fixture"), Usage: envelope.UnreportedUsage(),
		Response: &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes},
	}
}

func checkReply(t *testing.T, env *envelope.Envelope, failed bool, want string) {
	t.Helper()
	if want == "" {
		if !failed || env.Status != envelope.StatusError || env.Response != nil || env.Error == nil || env.Error.Code != "capture_failed" {
			t.Fatalf("a blank answer counted: failed=%v %s %+v", failed, env.Status, env.Error)
		}
		return
	}
	if failed || env.Response == nil {
		t.Fatalf("a real answer was refused: %+v", env.Error)
	}
	if got, err := os.ReadFile(env.Response.BlobPath); err != nil || string(got) != want {
		t.Fatalf("answer = %q %v, want %q", got, err, want)
	}
}

func TestABlankAnswerIsNoAnswer(t *testing.T) {
	const padded = "\n  yes\n\n"
	for name, tc := range map[string]struct{ reply, want string }{
		"line break": {"\n", ""},
		"spaces":     {" \t\r\n ", ""},
		"padded":     {padded, padded},
	} {
		t.Run("ask/"+name, func(t *testing.T) {
			opts := testOpts(t, "question")
			opts.Seat, opts.Unfenced = "gemini", true
			result, err := Ask(context.Background(), opts, &fakeLauncher{seat: "gemini", fsHonorOnly: true, invokeEnv: replyOf(t, opts.BlobRoot, "gemini", tc.reply)})
			if err != nil {
				t.Fatal(err)
			}
			checkReply(t, result.Envelope, result.Failed, tc.want)
		})
		t.Run("hire/"+name, func(t *testing.T) {
			opts := testHireOpts(t, gitTestRepo(t))
			opts.Seat, opts.Unfenced, opts.UnfencedConfirmed = "gemini", true, true
			result, err := Hire(context.Background(), opts, &deliverableWritingLauncher{
				fakeLauncher:    fakeLauncher{seat: "gemini", fsHonorOnly: true, invokeEnv: replyOf(t, opts.BlobRoot, "gemini", tc.reply)},
				deliverableName: "work.txt", deliverableContent: "work\n",
			})
			if err != nil {
				t.Fatal(err)
			}
			voice := result.Voices[0]
			checkReply(t, voice.Envelope, voice.Failed, tc.want)
			if !voice.Capture.Captured {
				t.Fatalf("the hire's work was not kept: %+v", voice.Capture)
			}
		})
		t.Run("nudge/"+name, func(t *testing.T) {
			opts := testNudgeOptions(t.TempDir())
			id, workdir := "conversation", t.TempDir()
			row := nudgeTestRow("eng_blank_nudge", "codex", &registry.ContinuationRef{Kind: "conversation", ID: &id, Scope: envelope.ScopeAnySession}, &workdir)
			if err := registry.Create(opts.RegistryRoot, row); err != nil {
				t.Fatal(err)
			}
			launcher := noWriteReply{&replyLauncher{fakeLauncher{seat: "codex", invokeEnv: replyOf(t, opts.BlobRoot, "codex", tc.reply)}}}
			opts.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				return launcher, model, effort, nil
			}
			result, err := Nudge(context.Background(), row.EngagementID, "again", opts)
			if err != nil {
				t.Fatal(err)
			}
			checkReply(t, result.Envelope, result.Failed, tc.want)
		})
	}
}

type noWriteReply struct{ *replyLauncher }

func (noWriteReply) NoFSWriteTool() bool { return true }

func TestABlankMessageDoesNotHideTheAnswerFile(t *testing.T) {
	opts := testOpts(t, "question")
	result, err := Ask(context.Background(), opts, &fakeLauncher{seat: "codex", artifactContent: []byte("the answer"), invokeEnv: replyOf(t, opts.BlobRoot, "codex", "\n")})
	if err != nil {
		t.Fatal(err)
	}
	checkReply(t, result.Envelope, result.Failed, "the answer")

	hire := testHireOpts(t, gitTestRepo(t))
	hired, err := Hire(context.Background(), hire, &fakeLauncher{seat: "codex", artifactContent: []byte("the answer"), invokeEnv: replyOf(t, hire.BlobRoot, "codex", "\n")})
	if err != nil {
		t.Fatal(err)
	}
	checkReply(t, hired.Voices[0].Envelope, hired.Voices[0].Failed, "the answer")
}
