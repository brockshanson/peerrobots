package main

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/status"
)

const oldFailureAge = 24 * time.Hour

var statusFooterNow = time.Now

func writeOldFailureFooter(w io.Writer, report *status.Report, root string, now time.Time) {
	count := 0
	for _, snapshot := range report.Snapshots {
		if snapshot.Disposition != status.DispositionNeedsYou || snapshot.State != registry.StateError || snapshot.Harvested {
			continue
		}
		if snapshot.LastEventType == string(pevent.EngagementCaptured) {
			continue
		}
		row, err := registry.LoadForReading(root, snapshot.EngagementID)
		if err != nil || row.State != registry.StateError || (row.HarvestedAt != nil && *row.HarvestedAt != "") || row.LastTurnAt == nil {
			continue
		}
		// A later recovery may have set error without recording a new turn.
		// Never age an error row from its last successful capture, or from
		// capture evidence that cannot be read.
		captured, _, _, captureErr := loadEnvelopeTurn(resultEnvelopeRoot(os.Getenv), row.EngagementID, 0)
		if captureErr != nil || captured == nil || (captured.Status != envelope.StatusError && captured.Status != envelope.StatusRefused && captured.Status != envelope.StatusTruncated) {
			continue
		}
		finished, err := time.Parse(time.RFC3339Nano, *row.LastTurnAt)
		if err != nil {
			continue
		}
		if snapshot.LastEventAt != "" {
			observed, eventErr := time.Parse(time.RFC3339Nano, snapshot.LastEventAt)
			if eventErr != nil {
				continue
			}
			if observed.After(finished) {
				finished = observed
			}
		}
		if now.Sub(finished) >= oldFailureAge {
			count++
		}
	}
	if count > 0 {
		plural := "s"
		if count == 1 {
			plural = ""
		}
		fmt.Fprintf(w, "\n%d failure%s older than a day  peer ack <id> --turn=<n>\n", count, plural)
	}
}

func followupID(result *engage.AskResult) string {
	if result.DelegationID != "" {
		return result.DelegationID
	}
	return result.EngagementID
}

func writeAskFollowup(w io.Writer, id string, turn int) {
	width := outputWidth()
	writeWrapped(w, "peer ask: ", "read again: peer result "+id, width)
	writeWrapped(w, "peer ask: ", "when done:  "+resultjson.AckCommand(id, turn), width)
}
