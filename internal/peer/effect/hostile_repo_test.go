//go:build !windows

package effect

import (
	"context"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/hostilerepo"
)

func TestHostileRepositoryNeverRunsWhileWatching(t *testing.T) {
	for _, kind := range hostilerepo.Kinds {
		if kind == "gitlink" || kind == "submodule" {
			continue
		}
		t.Run(kind, func(t *testing.T) {
			lane := fixture(t)
			tr := hostilerepo.New(t)
			tr.Plant(lane, kind)
			tr.Live(lane, kind)
			watch(mainOf(lane), lane, false, "HEAD", "").Observe(context.Background(), time.Now())
			tr.Quiet("live watching")
		})
	}
}
