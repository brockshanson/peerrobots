package status

import (
	"github.com/peerrobots/peerrobots/internal/peer/judge"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

// JudgeState is what status says about a finished judge: whose answer it
// reviewed, and the verdict word. Nothing else the judge wrote gets here.
type JudgeState struct {
	JudgedEngagementID string `json:"judged_engagement_id"`
	JudgedTurn         int    `json:"judged_turn"`
	// Verdict is empty when the judge's reply could not be read.
	Verdict string `json:"verdict,omitempty"`
	// Open is true while the verdict still asks for something to change, or can't be read and wasn't acknowledged.
	Open bool `json:"open"`
}

func judgeStateOf(row *registry.Row, opts Options) *JudgeState {
	if row.Verb != "ask" || !row.State.Terminal() || opts.LoadRow != nil || opts.LoadEnvelope != nil {
		return nil
	}
	record, err := judge.Lookup(opts.RegistryRoot, row.EngagementID)
	if err != nil || record == nil {
		return nil
	}
	out := &JudgeState{JudgedEngagementID: record.JudgedEngagementID, JudgedTurn: record.JudgedTurn}
	roots := judge.Roots{Registry: opts.RegistryRoot, Envelopes: opts.EnvelopeRoot, Blobs: opts.BlobRoot}
	if roots.Envelopes == "" {
		roots.Envelopes = stateroot.Path("envelopes")
	}
	doc, err := judge.Read(roots, record)
	if err != nil || doc.Verdict == nil {
		unseen := row.HarvestedAt == nil || *row.HarvestedAt == ""
		out.Open = unseen && (doc.Unreadable || err != nil && row.RefuseChange() == nil)
		return out
	}
	out.Verdict, out.Open = *doc.Verdict, judge.Open(opts.RegistryRoot, row, doc)
	return out
}
