package main

import (
	"fmt"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func panelVoicesHint(root string, row *registry.Row, verb string) error {
	if row.Verb != "ask" || len(row.VoiceEngagementIDs) == 0 {
		return nil
	}
	var voices []string
	for _, id := range row.VoiceEngagementIDs {
		if voice, err := registry.LoadForReading(root, id); err == nil {
			voices = append(voices, voice.Seat+" "+id)
		}
	}
	return fmt.Errorf("use one voice's id with peer %s: %s", verb, strings.Join(voices, ", "))
}
