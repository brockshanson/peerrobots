package engage

import (
	"context"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestMintHireRecordsTheLauncherActor(t *testing.T) {
	for _, voices := range []int{1, 2} {
		opts := testHireOpts(t, gitTestRepo(t))
		opts.Voices = voices
		opts.BeadRunner = &titleRecordingBeadRunner{}
		opts.BeadActor = "lane/peer-hire"
		res, err := MintHire(context.Background(), opts, &fakeLauncher{seat: "codex"})
		if err != nil {
			t.Fatal(err)
		}
		row, err := registry.Load(opts.RegistryRoot, res.EngagementID)
		if err != nil || row.BeadActor != "lane/peer-hire" {
			t.Fatalf("voices=%d: row bead_actor=%q err=%v", voices, row.BeadActor, err)
		}
	}
}

func TestMintHireRecordsNoActorWhenTheTrackerIsSkipped(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	opts.BeadRunner = bead.NoopRunner{}
	opts.BeadActor = "lane/peer-hire"
	res, err := MintHire(context.Background(), opts, &fakeLauncher{seat: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	row, err := registry.Load(opts.RegistryRoot, res.EngagementID)
	if err != nil || row.BeadActor != "" {
		t.Fatalf("no-bead row bead_actor=%q err=%v", row.BeadActor, err)
	}
}
