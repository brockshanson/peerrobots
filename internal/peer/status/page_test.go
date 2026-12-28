package status

import (
	"errors"
	"fmt"
	"testing"
)

func pageReport(n int, version string) *Report {
	r := &Report{StatusVersion: version}
	for i := n - 1; i >= 0; i-- {
		r.Snapshots = append(r.Snapshots, Snapshot{EngagementID: fmt.Sprintf("eng_%02d", i)})
	}
	return r
}

func TestPageCursorChainCoversEveryRowOnce(t *testing.T) {
	seen := []string{}
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 10 {
			t.Fatal("cursor chain did not terminate")
		}
		r := pageReport(7, "v1:abc")
		if err := Page(r, PageView{All: true}, 3, cursor); err != nil {
			t.Fatalf("page %d: %v", pages, err)
		}
		if r.TotalRows == nil || *r.TotalRows != 7 {
			t.Fatalf("total_rows = %v", r.TotalRows)
		}
		for _, s := range r.Snapshots {
			seen = append(seen, s.EngagementID)
		}
		if r.NextCursor == "" {
			break
		}
		cursor = r.NextCursor
	}
	if fmt.Sprint(seen) != "[eng_00 eng_01 eng_02 eng_03 eng_04 eng_05 eng_06]" {
		t.Fatalf("rows = %v", seen)
	}
}

func TestPageRefusesStaleAndForeignCursors(t *testing.T) {
	first := pageReport(5, "v1:abc")
	if err := Page(first, PageView{All: true}, 2, ""); err != nil {
		t.Fatal(err)
	}
	if err := Page(pageReport(5, "v1:changed"), PageView{All: true}, 2, first.NextCursor); !errors.Is(err, ErrStaleCursor) {
		t.Fatalf("stale cursor err = %v", err)
	}
	if err := Page(pageReport(5, "v1:abc"), PageView{All: false}, 2, first.NextCursor); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("foreign view err = %v", err)
	}
	if err := Page(pageReport(5, "v1:abc"), PageView{All: true}, 3, first.NextCursor); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("changed limit err = %v", err)
	}
	if err := Page(pageReport(5, "v1:abc"), PageView{All: true}, 2, "not-a-cursor"); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("garbage cursor err = %v", err)
	}
}

func TestPageRetainsFullSetOverlapForVisibleRow(t *testing.T) {
	r := &Report{
		StatusVersion: "v1:abc",
		Snapshots: []Snapshot{
			{EngagementID: "eng_a"},
			{EngagementID: "eng_b"},
			{EngagementID: "eng_c"},
		},
		PathOverlaps: []PathOverlap{{
			Path:          "shared.go",
			EngagementIDs: []string{"eng_a", "eng_b"},
		}, {
			Path:          "other.go",
			EngagementIDs: []string{"eng_b", "eng_c"},
		}},
	}
	if err := Page(r, PageView{All: true}, 1, ""); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(r.PathOverlaps); got != "[{shared.go [eng_a eng_b]}]" {
		t.Fatalf("page-one overlaps = %s, want only the full-set warning for its visible row", got)
	}
}
