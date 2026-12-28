package main

import (
	"encoding/json"
	"fmt"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func decodeAskPanel(raw []byte) (askPanelOutput, error) {
	var p askPanelOutput
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, err
	}
	if p.ParentEngagementID == "" || p.Verb != "ask" {
		return p, fmt.Errorf("not a panel object: %s", raw)
	}
	return p, nil
}

func decodeAskPanelInto(raw []byte, voices *[]askPanelVoice) error {
	p, err := decodeAskPanel(raw)
	*voices = p.Voices
	return err
}

func voiceAnswer(v askPanelVoice) *string {
	if v.Result == nil {
		return nil
	}
	return v.Result.ResponseText
}

func voiceDigestVerified(v askPanelVoice) bool {
	return v.Result != nil && v.Result.DigestVerified != nil && *v.Result.DigestVerified
}

func voiceError(v askPanelVoice) *envelope.Error {
	if v.Error != nil || v.Result == nil {
		return v.Error
	}
	return v.Result.Error
}
