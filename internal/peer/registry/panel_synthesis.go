package registry

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
)

// PanelSynthesisSuffix names the record that sits beside a panel parent's row
// and says what became of its synthesis, including one that never started.
const PanelSynthesisSuffix = ".panel-synthesis.json"

// PanelSynthesisPath returns where parentID's synthesis record lives.
func PanelSynthesisPath(root, parentID string) string {
	return filepath.Join(root, parentID+PanelSynthesisSuffix)
}

// LoadPanelSynthesis returns parentID's synthesis record, or nil when none was
// written.
func LoadPanelSynthesis(root, parentID string) (*PanelSynthesis, error) {
	data, err := fsutil.ReadFile(PanelSynthesisPath(root, parentID))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var synthesis PanelSynthesis
	if err := json.Unmarshal(data, &synthesis); err != nil {
		return nil, err
	}
	if synthesis.PanelEngagementID != parentID {
		return nil, fmt.Errorf("synthesis parent does not match its record")
	}
	return &synthesis, nil
}

// PanelSynthesisSkipped reports whether a panel recorded that its reserved
// synthesis will never start. That slot then has no row, and a panel must
// not wait for one.
func PanelSynthesisSkipped(root, parentID string) bool {
	synthesis, err := LoadPanelSynthesis(root, parentID)
	return err == nil && synthesis != nil && synthesis.EngagementID == ""
}
