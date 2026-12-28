//go:build cassette

package copilot

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/cassette"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func cassetteDriver(t *testing.T) (*Driver, string) {
	t.Helper()
	exe, dir := cassette.Install(t, "copilot", filepath.Join("testdata", "cassettes"))
	d := testDriver(t, nil)
	d.cfg.Runner = ExecRunner{}
	d.cfg.Binary = exe
	return d, dir
}

func checkCalls(t *testing.T, dir string, want ...string) {
	t.Helper()
	calls := cassette.Calls(t, dir)
	var got []string
	for _, c := range calls {
		got = append(got, c.Cassette)
		for _, leak := range []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN", "SSH_AUTH_SOCK", "COPILOT_PROVIDER_X"} {
			if slices.Contains(c.EnvNames, leak) {
				t.Fatalf("secrets allowlist let %s reach the seat", leak)
			}
		}
		if c.Miss != "" {
			t.Fatalf("argv drifted from every cassette: %q (%s)", c.Argv, c.Miss)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("cassettes played %q, want %q", got, want)
	}
}

func TestCassetteCopilotAsk(t *testing.T) {
	d, dir := cassetteDriver(t)
	env, err := d.Invoke(context.Background(), engagement(), "plain brief")
	if err != nil || env.Status != envelope.StatusSuccess || env.Response == nil {
		t.Fatalf("ask: err=%v env=%+v error=%+v", err, env, env.Error)
	}
	checkCalls(t, dir, "90-ask")
}

func TestCassetteCopilotSignedOut(t *testing.T) {
	d, dir := cassetteDriver(t)
	env, err := d.Invoke(context.Background(), engagement(), "cassette:signed-out")
	if err != nil {
		t.Fatal(err)
	}
	if env.Error == nil || env.Error.Code != "seat_signed_out" || !strings.Contains(env.Error.Message, "copilot login") {
		t.Fatalf("signed-out mapping = %+v", env.Error)
	}
	checkCalls(t, dir, "10-signed-out")
}

func TestCassetteCopilotResume(t *testing.T) {
	d, dir := cassetteDriver(t)
	e := engagement()
	first, err := d.Invoke(context.Background(), e, "cassette:turn1")
	if err != nil || first.Status != envelope.StatusSuccess || first.Continuation.ID == nil {
		t.Fatalf("turn 1: err=%v env=%+v error=%+v", err, first, first.Error)
	}
	e.Turn = 2
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: first.Continuation.ID}
	second, err := d.Resume(context.Background(), e, "second")
	if err != nil || second.Status != envelope.StatusSuccess {
		t.Fatalf("turn 2: err=%v env=%+v error=%+v", err, second, second.Error)
	}
	checkCalls(t, dir, "30-turn1", "20-resume")
}
