//go:build cassette

package gemini

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/cassette"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func cassetteDriver(t *testing.T) (*Driver, string) {
	t.Helper()
	exe, dir := cassette.Install(t, "agy", filepath.Join("testdata", "cassettes"))
	state := t.TempDir()
	get := func(k string) string {
		switch k {
		case agyBinEnv:
			return exe
		case "PEER_STATE_ROOT":
			return state
		}
		return os.Getenv(k)
	}
	environ := func() []string {
		return append(os.Environ(), "PEER_CASSETTE_CANARY=must-not-reach-the-seat", "SSH_AUTH_SOCK=/nonexistent/canary.sock")
	}
	d := newTestDriver(Config{Getenv: get, Environ: environ, BlobRoot: filepath.Join(t.TempDir(), "blobs"), RealHome: t.TempDir(),
		VersionProbe: func() string { return agyVersionMeasured }})
	return d, dir
}

func TestCassetteGeminiAsk(t *testing.T) {
	d, dir := cassetteDriver(t)
	env, err := d.Invoke(context.Background(), testEngagement(), "what is 2+2")
	if err != nil || env.Status != envelope.StatusSuccess {
		t.Fatalf("ask: err=%v status=%v error=%+v calls=%+v", err, env.Status, env.Error, cassette.Calls(t, dir))
	}
	calls := cassette.Calls(t, dir)
	if len(calls) != 1 || calls[0].Cassette != "90-ask" {
		t.Fatalf("argv drifted or seat respawned: %+v", calls)
	}
	for _, n := range calls[0].EnvNames {
		if n == "PEER_STATE_ROOT" || n == "GEMINI_API_KEY" || n == "SSH_AUTH_SOCK" || n == "PEER_CASSETTE_CANARY" {
			t.Fatalf("secrets allowlist let %s reach the seat", n)
		}
	}
}

func TestCassetteGeminiRefusal(t *testing.T) {
	d, dir := cassetteDriver(t)
	env, err := d.Invoke(context.Background(), testEngagement(), "cassette:refusal")
	if err != nil || env.Status != envelope.StatusRefused {
		t.Fatalf("refusal: err=%v status=%v error=%+v calls=%+v", err, env.Status, env.Error, cassette.Calls(t, dir))
	}
}
