package status

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
)

// Status pages are bounded windows over one report. The cursor binds the
// view it was cut from and the status_version it saw, so a registry that
// changed between pages is reported instead of silently skipping or
// repeating rows.
const (
	DefaultPageLimit = 20
	MaxPageLimit     = 100
)

// ErrStaleCursor means the registry changed since the cursor was issued;
// restart without a cursor.
var ErrStaleCursor = errors.New("status changed since this cursor was issued; restart without --cursor")

// ErrInvalidCursor means the cursor does not belong to this view.
var ErrInvalidCursor = errors.New("invalid status cursor for this view")

// PageView is what a cursor is bound to besides the position.
type PageView struct {
	EngagementID string
	All          bool
}

type pageCursor struct {
	Version string `json:"version"`
	ID      string `json:"id"`
	All     bool   `json:"all"`
	Offset  int    `json:"offset"`
	Limit   int    `json:"limit"`
}

// Page trims report.Snapshots to one window ordered by engagement id and
// records total_rows and, when more remain, next_cursor.
func Page(report *Report, view PageView, limit int, cursor string) error {
	if limit == 0 {
		limit = DefaultPageLimit
	}
	if limit < 1 || limit > MaxPageLimit {
		return ErrInvalidCursor
	}
	start := 0
	if cursor != "" {
		var c pageCursor
		data, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(data, &c) != nil || c.Offset < 0 || c.ID != view.EngagementID || c.All != view.All || c.Limit != limit {
			return ErrInvalidCursor
		}
		if c.Version != report.StatusVersion {
			return ErrStaleCursor
		}
		start = c.Offset
	}
	sort.Slice(report.Snapshots, func(i, j int) bool {
		return report.Snapshots[i].EngagementID < report.Snapshots[j].EngagementID
	})
	total := len(report.Snapshots)
	if start > total {
		return ErrInvalidCursor
	}
	end := start + limit
	if end > total {
		end = total
	}
	report.Snapshots = report.Snapshots[start:end]
	report.PathOverlaps = pathOverlapsForSnapshots(report.PathOverlaps, report.Snapshots)
	report.TotalRows = &total
	report.NextCursor = ""
	if end < total {
		data, _ := json.Marshal(pageCursor{Version: report.StatusVersion, ID: view.EngagementID, All: view.All, Offset: end, Limit: limit})
		report.NextCursor = base64.RawURLEncoding.EncodeToString(data)
	}
	return nil
}
