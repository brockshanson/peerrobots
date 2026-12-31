package registry

import (
	"errors"
	"time"
)

var errTurnTimingUnchanged = errors.New("registry: turn timing unchanged")

func timingStamp(at time.Time) string {
	if at.Nanosecond()%1_000_000 == 0 {
		return at.UTC().Format("2006-01-02T15:04:05.000Z07:00")
	}
	return at.UTC().Format(time.RFC3339Nano)
}

// TurnTiming is what the peer observed of one turn's provider process. A time
// nobody saw is absent, never derived from another record.
type TurnTiming struct {
	Turn          int    `json:"turn"`
	StartedAt     string `json:"started_at"`
	FirstOutputAt string `json:"first_output_at,omitempty"`
	EndedAt       string `json:"ended_at,omitempty"`
}

// RecordTurnStarted records when turn's provider process was seen to start.
// It replaces an earlier turn's times. A repeat or an older turn is ignored.
func RecordTurnStarted(root, engagementID string, turn int, at time.Time) error {
	return updateTurnTiming(root, engagementID, func(row *Row) bool {
		if row.Timing != nil && row.Timing.Turn >= turn {
			return false
		}
		row.Timing = &TurnTiming{Turn: turn, StartedAt: timingStamp(at)}
		return true
	})
}

// RecordTurnFirstOutput records turn's first output. The first call wins.
func RecordTurnFirstOutput(root, engagementID string, turn int, at time.Time) error {
	return updateTurnTiming(root, engagementID, func(row *Row) bool {
		if row.Timing == nil || row.Timing.Turn != turn || row.Timing.FirstOutputAt != "" || row.Timing.EndedAt != "" {
			return false
		}
		row.Timing.FirstOutputAt = timingStamp(at)
		return true
	})
}

// RecordTurnEnded records when turn's provider process was seen to end. Turn
// zero means whichever turn is recorded, for a caller that stopped a process
// it did not start. The first call wins.
func RecordTurnEnded(root, engagementID string, turn int, at time.Time) error {
	return updateTurnTiming(root, engagementID, func(row *Row) bool {
		if row.Timing == nil || (turn != 0 && row.Timing.Turn != turn) || row.Timing.EndedAt != "" {
			return false
		}
		row.Timing.EndedAt = timingStamp(at)
		return true
	})
}

// LatestTiming returns the times for the turn the row is on, or nil when that
// turn's provider has not been seen to start.
func (r *Row) LatestTiming() *TurnTiming {
	if r.Timing == nil || r.Timing.Turn < r.Turns || (!r.State.Terminal() && r.Timing.Turn == r.Turns) {
		return nil
	}
	timing := *r.Timing
	return &timing
}

func updateTurnTiming(root, engagementID string, record func(*Row) bool) error {
	_, err := Update(root, engagementID, func(row *Row) error {
		if !record(row) {
			return errTurnTimingUnchanged
		}
		return nil
	})
	if err == errTurnTimingUnchanged {
		return nil
	}
	return err
}
