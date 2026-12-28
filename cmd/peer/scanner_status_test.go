package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestStatusScannerErrorJSON(t *testing.T) {
	root := t.TempDir()
	reg := filepath.Join(root, "registry")
	log := filepath.Join(root, "log")
	if err := registry.Create(reg, statusTestRow("eng_scan", registry.StateInvoking)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(log, 0755); err != nil {
		t.Fatal(err)
	}
	first := `{"engagement_id":"eng_scan","event_type":"engagement_started","timestamp":"2026-10-13T01:00:00Z"}`
	last := `{"engagement_id":"eng_scan","event_type":"engagement_captured","timestamp":"2026-10-13T01:02:00Z"}`
	if err := os.WriteFile(filepath.Join(log, "events.jsonl"), []byte(first+"\n"+strings.Repeat("x", 2*1024*1024)+"\n"+last+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", reg)
	t.Setenv("PEERROBOTS_LOG_DIR", log)
	for _, args := range [][]string{{"eng_scan", "--json"}, {"eng_scan"}} {
		out, errout := withFakeStdio(t, t.TempDir(), "")
		if got := runStatus(args, out, errout); got != exitOK {
			t.Fatalf("status exit=%d, stderr=%s", got, readFile(t, errout.Name()))
		}
		body := readFile(t, out.Name())
		if len(args) == 2 {
			var wire struct {
				Errors    int `json:"event_parse_errors"`
				Snapshots []struct {
					ID   string `json:"engagement_id"`
					Last string `json:"last_event_type"`
				} `json:"rows"`
			}
			if err := json.Unmarshal([]byte(body), &wire); err != nil {
				t.Fatal(err)
			}
			if wire.Errors != 1 || len(wire.Snapshots) != 1 || wire.Snapshots[0].ID != "eng_scan" || wire.Snapshots[0].Last != "engagement_started" {
				t.Fatalf("wire = %+v", wire)
			}
		} else if !strings.Contains(body, "1 unreadable") || !strings.Contains(body, "activity may be incomplete") || strings.Contains(body, "lines skipped") || strings.Contains(body, "engagement_captured") {
			t.Fatalf("human = %s", body)
		}
	}
}
