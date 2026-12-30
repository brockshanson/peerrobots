package codex

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envallow/envallowtest"
)

func TestSignInAsksTheProgramBehindAStandIn(t *testing.T) {
	real := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(real, []byte("program"), 0o755); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	for answer, want := range map[string]string{"echo " + real: real, "exit 1": ""} {
		runner := &fakeRunner{stdout: []byte{}, stderr: []byte("Logged in using ChatGPT\n")}
		d := New(Config{Runner: runner, BlobRoot: t.TempDir(), CodexHome: t.TempDir(), Getenv: func(string) string { return "" }})
		t.Setenv("PATH", filepath.Dir(envallowtest.AsdfStandIn(t, "codex", answer))+":/usr/bin:/bin")
		if err := d.PreflightSignIn(context.Background(), &driver.Engagement{EngagementID: "eng-stand-in"}); err != nil || runner.gotName != want {
			t.Errorf("%s: asked %q, %v; want %q", answer, runner.gotName, err, want)
		}
	}
}

func TestVersionCheckRunsOutsideTheProject(t *testing.T) {
	if got := detectCodexVersionAt(envallowtest.OnlyOutside(t, "codex", "codex-cli 0.180.0")); got != "0.180.0" {
		t.Errorf("version = %q", got)
	}
}

func TestSignInStartsNodeOutsideTheProject(t *testing.T) {
	envallowtest.NodeAgent(t, "codex", "Logged in using ChatGPT")
	d := New(Config{Runner: ExecRunner{}, BlobRoot: t.TempDir(), CodexHome: t.TempDir(), Getenv: func(string) string { return "" }})
	if err := d.PreflightSignIn(context.Background(), &driver.Engagement{EngagementID: "eng-node"}); err != nil {
		t.Error(err)
	}
}
