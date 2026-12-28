package registry

import "reflect"

// ValidateMCPAdmissionFamily compares canonical recorded custody, not
// runtime authority. A plain CLI pair (no MCP admission on either side) is
// unaffected. Any mixed-origin or contradictory MCP pair refuses before a
// reader projects a safe subset.
func ValidateMCPAdmissionFamily(parent, child *Row) error {
	if parent == nil || child == nil {
		return ErrStorageInvalid
	}
	pa, pok := MCPAdmissionOf(parent)
	ca, cok := MCPAdmissionOf(child)
	if !pok && !cok {
		return nil
	}
	if !pok || !cok || validateMCPBinding(parent) != nil || validateMCPBinding(child) != nil {
		return ErrStorageInvalid
	}
	if pa.RowRole != "parent" || ca.RowRole != "voice" || ca.VoiceIndex == nil || !reflect.DeepEqual(pa.Grant, ca.Grant) || pa.Execution != ca.Execution || child.ParentEngagementID == nil || *child.ParentEngagementID != parent.EngagementID {
		return ErrStorageInvalid
	}
	i := *ca.VoiceIndex
	if i < 0 || i >= len(parent.VoiceEngagementIDs) || parent.VoiceEngagementIDs[i] != child.EngagementID {
		return ErrStorageInvalid
	}
	return nil
}
