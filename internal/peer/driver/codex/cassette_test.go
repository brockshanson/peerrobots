//go:build cassette

package codex

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/cassette"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

func cassetteDriver(t *testing.T, workspaceWrite bool) (*Driver, string) {
	t.Helper()
	exe, dir := cassette.Install(t, "codex", filepath.Join("testdata", "cassettes"))
	cfgRoot := t.TempDir()
	get := func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return cfgRoot
		}
		return os.Getenv(k)
	}
	path, _ := seatpaths.ConfigPath(get, nil)
	if err := seatpaths.Write(path, map[string]string{"codex": exe}); err != nil {
		t.Fatal(err)
	}
	environ := func() []string {
		return append(os.Environ(), "PEER_CASSETTE_CANARY=must-not-reach-the-seat", "HOME="+t.TempDir())
	}
	d := New(Config{Getenv: get, Environ: environ, BlobRoot: filepath.Join(t.TempDir(), "blobs"),
		CodexHome: t.TempDir(), WorkspaceWrite: workspaceWrite, VersionProbe: func() string { return "codex-cli 0.174.0" }})
	d.checkJob = nil
	return d, dir
}

func onlyCall(t *testing.T, dir, want string) cassette.Call {
	t.Helper()
	calls := cassette.Calls(t, dir)
	if len(calls) != 1 {
		t.Fatalf("seat spawned %d times, want 1: %+v", len(calls), calls)
	}
	c := calls[0]
	if c.Cassette != want {
		t.Fatalf("argv matched %q (miss %q), want %q; argv=%q", c.Cassette, c.Miss, want, c.Argv)
	}
	if slices.Contains(c.EnvNames, "PEER_CASSETTE_CANARY") {
		t.Fatalf("secrets allowlist let a planted variable reach the seat: %v", c.EnvNames)
	}
	return c
}

func TestCassetteCodexAsk(t *testing.T) {
	d, dir := cassetteDriver(t, false)
	env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "e_cas_ask", Turn: 1}, "plain brief")
	if err != nil || env.Status != envelope.StatusSuccess || env.Response == nil {
		t.Fatalf("ask: err=%v env=%+v", err, env.Error)
	}
	onlyCall(t, dir, "90-ask")
}

func TestCassetteCodexRefusalShipsUnmapped(t *testing.T) {
	d, dir := cassetteDriver(t, false)
	env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "e_cas_ref", Turn: 1}, "cassette:refusal")
	if err != nil || env.Status != envelope.StatusSuccess {
		t.Fatalf("refusal: err=%v status=%v", err, env.Status)
	}
	onlyCall(t, dir, "20-refusal")
}

func TestCassetteCodexSignedOut(t *testing.T) {
	d, dir := cassetteDriver(t, false)
	env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "e_cas_auth", Turn: 1}, "cassette:signed-out")
	if err != nil {
		t.Fatalf("signed-out: %v", err)
	}
	if env.Status == envelope.StatusSuccess || env.Error == nil || !strings.Contains(env.Error.Message, "401") {
		t.Fatalf("signed-out must fail and keep the provider's 401: status=%v error=%+v", env.Status, env.Error)
	}
	onlyCall(t, dir, "10-signed-out")
}

func TestCassetteCodexKillOnDeadline(t *testing.T) {
	d, dir := cassetteDriver(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	env, _ := d.Invoke(ctx, &driver.Engagement{EngagementID: "e_cas_kill", Turn: 1}, "cassette:slow")
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("deadline did not stop the seat: returned after %s", took)
	}
	if env != nil && env.Status == envelope.StatusSuccess {
		t.Fatalf("a killed seat reported success: %+v", env)
	}
	onlyCall(t, dir, "30-slow")
}

func TestCassetteCodexResume(t *testing.T) {
	d, dir := cassetteDriver(t, false)
	id := "01a0622d-8a40-7c63-9506-cf34775ff030"
	e := &driver.Engagement{EngagementID: "e_cas_res", Turn: 2, Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &id}}
	env, err := d.Resume(context.Background(), e, "follow up")
	if err != nil || env.Status != envelope.StatusSuccess {
		t.Fatalf("resume: err=%v env=%+v", err, env)
	}
	onlyCall(t, dir, "40-resume")
}

func TestCassetteCodexHire(t *testing.T) {
	d, dir := cassetteDriver(t, true)
	wd := t.TempDir()
	env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "e_cas_hire", Turn: 1, Workdir: &wd}, "do the work")
	if err != nil || env.Status != envelope.StatusSuccess {
		t.Fatalf("hire: err=%v env=%+v", err, env.Error)
	}
	onlyCall(t, dir, "50-hire")
}
