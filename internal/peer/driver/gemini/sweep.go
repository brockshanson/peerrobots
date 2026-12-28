package gemini

import (
	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

const (
	scopedHomePrefix = "peer-agy-home-"
	ownerPidFile     = "peer-owner.pid"
)

var pidAlive = supervisor.DefaultPidProbe

func sweepStaleScopedHomes(tempDir string) {
	outerfence.SweepStaleHomes(tempDir, scopedHomePrefix, pidAlive)
}

func DropStoppedHomes() {
	if homes, err := hidden.PrivateHomes(); err == nil {
		sweepStaleScopedHomes(homes)
	}
}

func sweepStaleFrozenAgyCopies(tempDir string) {
	agyfreeze.SweepStale(tempDir, frozenAgyPrefix, pidAlive)
}
