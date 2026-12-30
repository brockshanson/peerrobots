package claude

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envallow/envallowtest"
)

func TestSignInAsksTheProgramBehindAStandIn(t *testing.T) {
	real := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(real, []byte("program"), 0o755); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	for answer, want := range map[string]string{"echo " + real: real, "exit 1": ""} {
		asked := ""
		d := New(Config{BlobRoot: t.TempDir(), Getenv: func(string) string { return "" }, StatusProbe: func(_ context.Context, program string, _ []string, _ string, _ []string) ([]byte, error) {
			asked = program
			return []byte(`{"loggedIn":true,"authMethod":"claude.ai"}`), nil
		}})
		t.Setenv("PATH", filepath.Dir(envallowtest.AsdfStandIn(t, "claude", answer))+":/usr/bin:/bin")
		if err := d.PreflightSignIn(context.Background(), &driver.Engagement{EngagementID: "eng-stand-in"}); err != nil || asked != want {
			t.Errorf("%s: asked %q, %v; want %q", answer, asked, err, want)
		}
	}
}

func TestVersionCheckRunsOutsideTheProject(t *testing.T) {
	if got := detectClaudeVersionAt(envallowtest.OnlyOutside(t, "claude", "2.1.300 (Claude Code)")); got != "2.1.300" {
		t.Errorf("version = %q", got)
	}
}

func TestSignInStartsNodeOutsideTheProject(t *testing.T) {
	envallowtest.NodeAgent(t, "claude", `{"loggedIn":true,"authMethod":"claude.ai"}`)
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	d := New(Config{BlobRoot: t.TempDir(), Getenv: func(string) string { return "" }})
	if err := d.PreflightSignIn(context.Background(), &driver.Engagement{EngagementID: "eng-node", Workdir: &dir}); err != nil {
		t.Error(err)
	}
}
