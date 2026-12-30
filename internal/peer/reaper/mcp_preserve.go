package reaper

import (
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

func preserveMCPCustody(root string, row *registry.Row) bool {
	if _, ok := registry.MCPAdmissionOf(row); ok {
		return true
	}
	if row.ParentEngagementID != nil {
		if !resultread.ValidID(*row.ParentEngagementID) {
			return true
		}
		p, e := registry.Load(root, *row.ParentEngagementID)
		if e != nil {
			return true
		}
		_, ok := registry.MCPAdmissionOf(p)
		return ok
	}
	for _, id := range row.VoiceEngagementIDs {
		if !resultread.ValidID(id) {
			return true
		}
		child, e := registry.Load(root, id)
		if e != nil || child.EngagementID != id {
			return true
		}
		if _, ok := registry.MCPAdmissionOf(child); ok {
			return true
		}
		if child.ParentEngagementID == nil || *child.ParentEngagementID != row.EngagementID {
			return true
		}
	}
	return false
}

func newerFamily(root string, parent *registry.Row) error {
	if err := parent.RefuseChange(); err != nil {
		return err
	}
	for _, id := range parent.VoiceEngagementIDs {
		if voice, err := registry.LoadForReading(root, id); err == nil && voice.RefuseChange() != nil {
			return voice.RefuseChange()
		}
	}
	return nil
}
