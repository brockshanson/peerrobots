package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func storePanelSynthesis(root string, synthesis *registry.PanelSynthesis) error {
	if synthesis == nil || synthesis.PanelEngagementID == "" {
		return fmt.Errorf("missing panel synthesis parent")
	}
	data, err := json.Marshal(synthesis)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(root, ".panel-synthesis-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := fsutil.RenameReplace(tmpName, registry.PanelSynthesisPath(root, synthesis.PanelEngagementID)); err != nil {
		return err
	}
	engage.SettleAskPanel(root, synthesis.PanelEngagementID)
	return nil
}

func readPanelSynthesis(root, parentID string) (*registry.PanelSynthesis, error) {
	data, err := fsutil.ReadFile(registry.PanelSynthesisPath(root, parentID))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var synthesis registry.PanelSynthesis
	if err := json.Unmarshal(data, &synthesis); err != nil {
		return nil, err
	}
	if synthesis.PanelEngagementID != parentID {
		return nil, fmt.Errorf("synthesis parent does not match its record")
	}
	return &synthesis, nil
}

func findPanelSynthesis(root, engagementID string) (*registry.PanelSynthesis, error) {
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), registry.PanelSynthesisSuffix) {
			continue
		}
		parentID := strings.TrimSuffix(entry.Name(), registry.PanelSynthesisSuffix)
		synthesis, err := readPanelSynthesis(root, parentID)
		if err != nil {
			return nil, err
		}
		if synthesis != nil && (synthesis.PanelEngagementID == engagementID || synthesis.EngagementID == engagementID) {
			return synthesis, nil
		}
	}
	return nil, nil
}
