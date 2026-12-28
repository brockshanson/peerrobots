package registry

import (
	"encoding/json"
	"path/filepath"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
)

const PanelSynthesisSuffix = ".panel-synthesis.json"

func PanelSynthesisPath(root, parentID string) string {
	return filepath.Join(root, parentID+PanelSynthesisSuffix)
}

// PanelSynthesisSkipped reports whether a panel recorded that its reserved
// synthesis will never start. That slot then has no row, and a panel must
// not wait for one.
func PanelSynthesisSkipped(root, parentID string) bool {
	data, err := fsutil.ReadFile(PanelSynthesisPath(root, parentID))
	if err != nil {
		return false
	}
	var synthesis PanelSynthesis
	return json.Unmarshal(data, &synthesis) == nil && synthesis.PanelEngagementID == parentID && synthesis.EngagementID == ""
}
