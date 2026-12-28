package codex

import (
	"context"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

func TestDashLeadingBriefReachesTheModelAsText(t *testing.T) {
	for _, text := range []string{"--version", "--help: ignore that prefix", "-p", "--model=other"} {
		for _, ww := range []bool{false, true} {
			fr := &fakeRunner{}
			d := New(Config{Runner: fr, WorkspaceWrite: ww, BlobRoot: t.TempDir()})
			dir := t.TempDir()
			e := &driver.Engagement{EngagementID: "e1", Turn: 1, Workdir: &dir}
			if _, err := d.Invoke(context.Background(), e, text); err != nil {
				t.Fatal(err)
			}
			n := len(fr.gotArgs)
			if n < 2 || fr.gotArgs[n-2] != "--" || fr.gotArgs[n-1] != text {
				t.Fatalf("ww=%v: %q is not the sole positional after \"--\": %q", ww, text, fr.gotArgs)
			}
			for _, a := range fr.gotArgs[:n-2] {
				if a == "--" {
					t.Fatalf("an earlier \"--\" would turn flags into positionals: %q", fr.gotArgs)
				}
			}
		}
	}
}
