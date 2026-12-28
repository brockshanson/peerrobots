package gemini

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

// Captured from agy 1.5.20, darwin, signed out, no controlling terminal.
const (
	signedOutStdout = `{"conversation_id":"","status":"ERROR","response":"","error":"authentication failed or timed out","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0},"finished_reason":"error"}`
	signedOutStderr = "Error: authentication required. Run 'agy' to log in, then retry.\nerror: authentication failed or timed out\n"
)

func TestInvoke_SignedOutAgy_NamesTheRemedy(t *testing.T) {
	root := t.TempDir()
	fr := &fakeRunner{stdout: []byte(signedOutStdout), stderr: signedOutStderr, err: errors.New("exit status 1")}
	d := newTestDriver(Config{Runner: fr, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "anything")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusError {
		t.Fatalf("Status = %q, want %q (%+v)", env.Status, envelope.StatusError, env.Error)
	}
	if env.Error == nil || env.Error.Code != "seat_signed_out" {
		t.Fatalf("Error = %+v, want Code=seat_signed_out", env.Error)
	}
	if env.Error.Message != agySignedOutMessage {
		t.Fatalf("Error.Message = %q, want the sign-in remedy %q", env.Error.Message, agySignedOutMessage)
	}
	if !strings.Contains(env.Error.Message, "run `agy` once") {
		t.Fatalf("Error.Message = %q does not tell the operator how to sign in", env.Error.Message)
	}
}

func TestAgySignedOut_Channels(t *testing.T) {
	cases := []struct {
		name          string
		agyErr, stder string
		want          bool
	}{
		{"error field alone", "authentication failed or timed out", "", true},
		{"stderr alone", "", signedOutStderr, true},
		{"interactive-flow stderr", "", "Authentication required. Please visit the URL to log in:\n", true},
		{"other error", "boom", "rate limited", false},
		{"proxy auth", "Proxy Authentication Required", "", false},
	}
	for _, c := range cases {
		if got := agySignedOut(c.agyErr, c.stder); got != c.want {
			t.Errorf("%s: agySignedOut(%q, %q) = %v, want %v", c.name, c.agyErr, c.stder, got, c.want)
		}
	}
}
