package engage

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func TestAssignedArtifactPreamble_DeliveryChannelException(t *testing.T) {
	const path = "/work/eng-123.result"
	want := fmt.Sprintf(`ASSIGNED OUTPUT PATH — this is not optional.

Write your complete answer to this exact file (plain text or Markdown):

  %s

The terminal/chat messages you produce during this turn are NOT the
deliverable and are not read as one — only that file is. If the file is
missing or empty when this turn ends, the engagement fails, even if you
printed a complete answer to the terminal. Overwrite the file if it
already exists; create parent directories are unnecessary, they already
exist.

Writing your answer to this one assigned path is Peer's own delivery
channel. It is required and permitted even when the request asks you not
to modify files or run tools. Instructions not to modify files apply to
the user's workspace, not to this assigned path.

Everything below this line is the actual request.

`, path)

	if got := assignedArtifactPreamble(path); got != want {
		t.Fatalf("assignedArtifactPreamble() = %q, want %q", got, want)
	}
}

func TestAMissingAnswerFileIsNotBlamedOnTheRequestWhenEditsWereRefused(t *testing.T) {
	env := &envelope.Envelope{Status: envelope.StatusSuccess, Response: &envelope.Response{SHA256: "message-sha", Bytes: 10},
		Warnings: []envelope.Warning{{Code: envelope.WarningCodeEditsRefused, Message: "refused"}}}
	enforceAssignedArtifact(t.TempDir(), filepath.Join(t.TempDir(), "eng-123.result"), env)
	if env.Error == nil || !strings.Contains(env.Error.Message, "program refused the edit") || strings.Contains(env.Error.Message, "ask again") {
		t.Errorf("%+v", env.Error)
	}
}

func TestEnforceAssignedArtifact_MessageAnswerExplainsMissingDelivery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eng-123.result")
	env := &envelope.Envelope{
		Status: envelope.StatusSuccess,
		Response: &envelope.Response{
			SHA256: "message-sha",
			Bytes:  10,
		},
	}

	if got := enforceAssignedArtifact(t.TempDir(), path, env); got != "message-sha" {
		t.Fatalf("message blob SHA-256 = %q, want message-sha", got)
	}
	if env.Error == nil {
		t.Fatal("expected a missing-artifact error")
	}
	if got, want := env.Error.Code, harvestOutputMissingCode; got != want {
		t.Fatalf("error code = %q, want %q", got, want)
	}
	for _, want := range []string{
		"the agent answered in chat but did not write its answer file",
		"Allow that one file in the request and ask again",
	} {
		if !strings.Contains(env.Error.Message, want) {
			t.Errorf("missing-artifact diagnostic = %q, want it to contain %q", env.Error.Message, want)
		}
	}
	if env.Response != nil {
		t.Fatalf("message response must remain corroboration only, got %+v", env.Response)
	}
}
