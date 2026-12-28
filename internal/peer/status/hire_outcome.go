// hire_outcome.go implements the fix for a terminal hire voice's
// status JSON gaining no outcome field, so an idle row with zero diff
// (branch == base) read identical to a real success, and usage/
// model_observed sat only in the `peer result` text header. This reads
// the voice's own last envelope — the same envelope.v1.json LoadLatest
// hire_parent.go's HasOutput check already reads — and projects
// diff_empty, capture_sha, artifact_path, usage, and model_observed.
// Pure observation: no registry write, no new verb.
package status

import (
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

// Outcome is "what actually happened" for a finished hire voice —
// diff_empty and the usage fields come straight off the envelope (schema
// 4.3.0's diff_empty, worktree_capture_sha, usage, model.observed);
// ArtifactPath is the deterministic engage.ArtifactPath formula, never a
// new field anywhere. Usage is reused directly from envelope.Usage — one
// canonical shape, not a parallel projection.
type Outcome struct {
	DiffEmpty      bool
	DiffEmptyKnown bool
	CaptureSHA     string
	ArtifactPath   string
	Usage          *envelope.Usage
	ModelObserved  string
}

func buildHireOutcome(row *registry.Row, opts Options) *Outcome {
	if row.Verb != "hire" || row.State != registry.StateIdle || row.Workdir == nil || *row.Workdir == "" {
		return nil
	}
	envelopeRoot := opts.EnvelopeRoot
	if envelopeRoot == "" {
		envelopeRoot = stateroot.Path("envelopes")
	}
	env, err := opts.readEnvelope(envelopeRoot, row.EngagementID)
	if err != nil || env == nil {
		return nil
	}
	out := &Outcome{
		ArtifactPath: engage.ArtifactPath(*row.Workdir, row.EngagementID),
		CaptureSHA:   env.WorktreeCaptureSHA,
	}
	usage := env.Usage
	out.Usage = &usage
	if env.Model.Observed != nil {
		out.ModelObserved = *env.Model.Observed
	}
	if env.DiffEmpty != nil {
		out.DiffEmpty = *env.DiffEmpty
		out.DiffEmptyKnown = true
	}
	return out
}
