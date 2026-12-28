package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestQueryScannerFailureRetainsPrefix(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		padding, errors, decoded int
		last                     string
	}{
		{"over-cap", pevent.ReaderMaxLineBytes, 1, 1, "engagement_started"},
		{"below-cap-control", pevent.ReaderMaxLineBytes / 2, 0, 3, "engagement_captured"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeRow(t, root, baseRow("eng_scan", registry.StateInvoking))
			log := filepath.Join(root, "log")
			if err := os.MkdirAll(log, 0755); err != nil {
				t.Fatal(err)
			}
			first := `{"engagement_id":"eng_scan","event_type":"engagement_started","timestamp":"2026-10-13T01:00:00Z"}`
			middle := `{"engagement_id":"eng_scan","event_type":"lease_renewed","timestamp":"2026-10-13T01:01:00Z","padding":"` + strings.Repeat("x", tc.padding) + `"}`
			last := `{"engagement_id":"eng_scan","event_type":"engagement_captured","timestamp":"2026-10-13T01:02:00Z"}`
			if err := os.WriteFile(filepath.Join(log, pevent.StreamFile), []byte(first+"\n"+middle+"\n"+last+"\n"), 0644); err != nil {
				t.Fatal(err)
			}
			report, err := Query(Options{RegistryRoot: root, LogDir: log})
			if err != nil {
				t.Fatal(err)
			}
			if report.EventLogMissing || report.EventParseErrors != tc.errors || len(report.Snapshots) != 1 {
				t.Fatalf("report = %+v", report)
			}
			snap := report.Snapshots[0]
			if snap.EngagementID != "eng_scan" || snap.LastEventType != tc.last || snap.DecodedEventCount != tc.decoded {
				t.Fatalf("prefix/later event projection = %+v", snap)
			}
			for _, human := range []string{FormatTable(report), FormatDetail(report)} {
				if strings.Contains(human, "parse_errors: 1") != (tc.errors == 1) || strings.Contains(human, "events may be incomplete") != (tc.errors == 1) || strings.Contains(human, "lines skipped") {
					t.Fatalf("human diagnostics = %s", human)
				}
			}
			data, err := FormatJSON(report)
			if err != nil {
				t.Fatal(err)
			}
			var wire struct {
				Errors int `json:"event_parse_errors"`
			}
			if err := json.Unmarshal([]byte(data), &wire); err != nil {
				t.Fatal(err)
			}
			if wire.Errors != tc.errors {
				t.Fatalf("JSON errors = %d", wire.Errors)
			}
		})
	}
}

func TestQueryScannerReadFailureVisible(t *testing.T) {
	root := t.TempDir()
	writeRow(t, root, baseRow("eng_scan", registry.StateInvoking))
	log := filepath.Join(root, "log")
	// Opening a directory succeeds; reading it produces a real scanner error.
	if err := os.MkdirAll(filepath.Join(log, pevent.StreamFile), 0755); err != nil {
		t.Fatal(err)
	}
	report, err := Query(Options{RegistryRoot: root, LogDir: log})
	if err != nil {
		t.Fatal(err)
	}
	if report.EventParseErrors != 1 || report.EventLogMissing || len(report.Snapshots) != 1 || report.Snapshots[0].EngagementID != "eng_scan" {
		t.Fatalf("read error report = %+v", report)
	}
}
