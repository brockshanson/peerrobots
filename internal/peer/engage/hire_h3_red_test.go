package engage

import (
	"context"
	"errors"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
	"os"
	"testing"
)

func TestH3RecoveredWorkerRequiresRuntime(t *testing.T) {
	bin := t.TempDir()
	fakecli.Install(t, bin, "bd", fakecli.Config{ExitCode: 99})
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	opts, req := plannedFixture(t, 1)
	minted, err := MintPlannedHire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeErr: errors.New("fake provider failure")}, req)
	if err != nil {
		t.Fatal(err)
	}
	before, err := registry.Load(opts.RegistryRoot, minted.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if before.State != registry.StateMinting {
		t.Fatalf("positive control not minting: %s", before.State)
	}
	_, err = ResumeHire(context.Background(), minted.EngagementID, opts, &fakeLauncher{seat: "codex", invokeErr: errors.New("fake provider failure")})
	if err == nil {
		t.Fatal("MCP recovered worker accepted without validated runtime")
	}
	after, e := registry.Load(opts.RegistryRoot, minted.EngagementID)
	if e != nil {
		t.Fatal(e)
	}
	if after.State != registry.StateMinting {
		t.Fatalf("unauthorized worker changed state to %s", after.State)
	}
}
