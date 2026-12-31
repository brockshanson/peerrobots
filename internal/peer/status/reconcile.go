package status

import (
	"fmt"
	"sort"
	"strings"
)

// FormatReconcileLine renders the SessionStart reconciliation line: ONE
// line, naming the engagements that are still open here, and the command
// that reads the digest.
//
// THE FAILURE IT EXISTS TO PREVENT is not "the operator cannot observe a
// run" — three surfaces already do that (`peer status`, `peer watch`,
// `peer wait`). It is that a session compacted mid-run never learns it
// LAUNCHED anything, so it never reaches for any of them. That is what
// stranded a real pair of parallel deliverables once: both finished,
// their work survived on disk, and nobody came back for eighteen hours.
// A pull surface cannot fix a caller who has forgotten there is anything
// to pull; this line is the pointer, and the digest is the payload.
//
// "OPEN" IS THE SHARED REDUCER'S ANSWER, NOT A SECOND ONE. A row is named
// here exactly when its Disposition is not Terminal() — needs-you, stale,
// and active, which is "still running, or still wants you". Nothing in
// this file re-derives that from registry.State or LeaseState; two
// derivations of the same question is exactly the drift Disposition
// exists to close.
//
// WHAT "OWNED" ACTUALLY MEANS, said plainly because an orchestrator wants
// "this orchestrator's" and peer cannot honour that literally: an
// engagement records no owner. The only ownership peer has is the
// registry root the caller resolves to, so this line reports what is
// open IN THIS REGISTRY and says "here" rather than "yours". For the
// compaction case that is the same set. For two sessions sharing a
// checkout it is a superset, and naming the engagements lets the reader
// tell which is which.
//
// The named list is capped and the remainder counted, for the same
// reason `peer watch`'s own listing is bounded: a line that grows with
// the backlog stops being read at exactly the size where it starts to
// matter.
//
// Returns ok=false when there is nothing open, which the caller must
// render as SILENCE — a hook that says "nothing to report" every single
// session teaches the reader to skip the line that one day is not empty.
func FormatReconcileLine(report *Report) (string, bool) {
	if report == nil || report.Unchanged {
		return "", false
	}

	open := make([]Snapshot, 0, len(report.Snapshots))
	for _, snap := range report.Snapshots {
		if !snap.Disposition.Terminal() {
			open = append(open, snap)
		}
	}
	if len(open) == 0 {
		return "", false
	}

	var live, untriaged []Snapshot
	verdicts := 0
	for _, snap := range open {
		if snap.Judge != nil && snap.Judge.Open {
			verdicts++
		}
		if snap.State.Terminal() {
			untriaged = append(untriaged, snap)
		} else {
			live = append(live, snap)
		}
	}
	sortByPile(live)
	sortByPile(untriaged)

	named := live
	if len(named) == 0 {
		named = untriaged
	}
	if len(named) > reconcileNamedLimit {
		named = named[:reconcileNamedLimit]
	}
	var parts []string
	for _, snap := range named {
		parts = append(parts, fmt.Sprintf("%s (%s/%s, %s)", snap.EngagementID, snap.Verb, snap.SeatLabel(), snap.Disposition))
	}
	if remaining := len(live) + len(untriaged) - len(named); remaining > 0 {
		parts = append(parts, fmt.Sprintf("+%d more", remaining))
	}

	var summary []string
	if len(live) > 0 {
		summary = append(summary, fmt.Sprintf("%d running or lost", len(live)))
	}
	if failed := len(untriaged) - verdicts; failed > 0 {
		summary = append(summary, fmt.Sprintf("%d failed and unread", failed))
	}
	if verdicts > 0 {
		summary = append(summary, fmt.Sprintf("%d judged and not settled", verdicts))
	}

	return fmt.Sprintf("peer: %s: %s. List them with `peer status`.",
		strings.Join(summary, ", "), strings.Join(parts, "; ")), true
}

func sortByPile(rows []Snapshot) {
	sort.SliceStable(rows, func(i, j int) bool {
		return dispositionRank(rows[i].Disposition) < dispositionRank(rows[j].Disposition)
	})
}

const reconcileNamedLimit = 3
