//go:build cassette

package claude

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/cassette"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

func cassetteDriver(t *testing.T) (*Driver, string) {
	t.Helper()
	exe, dir := cassette.Install(t, "claude", filepath.Join("testdata", "cassettes"))
	cfgRoot := t.TempDir()
	get := func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return cfgRoot
		}
		return os.Getenv(k)
	}
	path, _ := seatpaths.ConfigPath(get, nil)
	if err := seatpaths.Write(path, map[string]string{"claude": exe}); err != nil {
		t.Fatal(err)
	}
	d := New(Config{Platform: "darwin", Getenv: get, BlobRoot: filepath.Join(t.TempDir(), "blobs"),
		Environ: func() []string {
			return append(os.Environ(), "PEER_CASSETTE_CANARY=x", "ANTHROPIC_API_KEY=must-not-reach")
		},
		checkJob:     func(context.Context, *Driver, driver.PinnedExecutable) error { return nil },
		VersionProbe: func() string { return claudeVersionMeasured + " (Claude Code)" }})
	return d, dir
}

func checkCalls(t *testing.T, dir string, want ...string) {
	t.Helper()
	var got []string
	for _, c := range cassette.Calls(t, dir) {
		got = append(got, c.Cassette)
		if c.Miss != "" {
			t.Fatalf("argv drifted from every cassette: %q (%s)", c.Argv, c.Miss)
		}
		for _, leak := range []string{"PEER_CASSETTE_CANARY", "ANTHROPIC_API_KEY"} {
			if slices.Contains(c.EnvNames, leak) {
				t.Fatalf("secrets allowlist let %s reach the seat", leak)
			}
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("cassettes played %q, want %q", got, want)
	}
}

func TestCassetteClaudeAsk(t *testing.T) {
	d, dir := cassetteDriver(t)
	env, err := d.Invoke(context.Background(), testEngagement(), "plain brief")
	if err != nil || env.Status != envelope.StatusSuccess || env.Response == nil {
		t.Fatalf("ask: err=%v env=%+v", err, env)
	}
	checkCalls(t, dir, "90-ask")
}

func TestCassetteClaudeResume(t *testing.T) {
	d, dir := cassetteDriver(t)
	e := testEngagement()
	id := "6a1c0f43-0000-4000-8000-000000000000"
	e.Turn = 2
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: &id}
	env, err := d.Resume(context.Background(), e, "follow up")
	if err != nil || env.Status != envelope.StatusSuccess {
		t.Fatalf("resume: err=%v env=%+v", err, env)
	}
	checkCalls(t, dir, "20-resume")
}
