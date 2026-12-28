package engage

import (
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func recordSeatIdentity(env *envelope.Envelope, launcher driver.Launcher) {
	provider, ok := launcher.(driver.SeatIdentityProvider)
	if !ok {
		return
	}
	driver.AttachSeatIdentity(env, provider.SeatIdentity())
}
