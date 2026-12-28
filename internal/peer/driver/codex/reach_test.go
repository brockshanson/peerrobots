package codex

import (
	"context"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

func TestLaunchReachMatchesTheSandboxFlag(t *testing.T) {
	for sandbox, writes := range map[string]bool{"read-only": false, "workspace-write": true} {
		fr := &fakeRunner{}
		d := New(Config{Runner: fr, BlobRoot: t.TempDir(), WorkspaceWrite: writes})
		wd := t.TempDir()
		if _, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "e1", Turn: 1, Workdir: &wd}, "q"); err != nil {
			t.Fatal(err)
		}
		requireSandbox(t, fr.gotArgs, sandbox)
		if d.LaunchReach().WritesWorkdir != writes {
			t.Fatalf("reach %+v with args %q", d.LaunchReach(), fr.gotArgs)
		}
	}
}
