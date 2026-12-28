package engage

import (
	"context"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

type telemetryFakeLauncher struct {
	fakeLauncher
	enabledWith provstream.Emitter
	coverage    provstream.Coverage
}

func (f *telemetryFakeLauncher) EnableTelemetry(e provstream.Emitter) {
	f.enabledWith = e
}

func (f *telemetryFakeLauncher) TelemetryCoverage() provstream.Coverage {
	return f.coverage
}

func TestAsk_ParseCoverage_MergedIntoEngagementCaptured(t *testing.T) {
	opts := testOpts(t, "what is 2+2?")
	launcher := &telemetryFakeLauncher{
		fakeLauncher: fakeLauncher{
			seat: "codex",
			invokeEnv: &envelope.Envelope{
				EnvelopeVersion: envelope.Version,
				Status:          envelope.StatusSuccess,
				Continuation:    envelope.NoneContinuation(),
				Model:           envelope.UnverifiedModel("gpt-5.6-terra"),
				Usage:           envelope.UnreportedUsage(),
				Response:        &envelope.Response{SHA256: "0000000000000000000000000000000000000000000000000000000000000000", Store: "local", BlobPath: "x", Bytes: 4},
			},
		},
		coverage: provstream.Coverage{
			LinesSeen:       10,
			LinesDecoded:    9,
			Matched:         7,
			EventsEmitted:   7,
			PairsOpened:     1,
			PairsClosed:     1,
			UnmatchedByType: map[string]int{"unknown": 2},
			SkippedByPolicy: map[string]int{"init": 1},
		},
	}

	res, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask returned error: %v", err)
	}
	if res.Failed {
		t.Fatalf("Ask reported Failed=true unexpectedly")
	}

	if launcher.enabledWith == nil {
		t.Fatal("EnableTelemetry was never called — engage/ask.go's type-assertion wiring did not fire")
	}

	events := readEvents(t, opts.LogDir)
	var captured map[string]interface{}
	for _, ev := range events {
		if ev["event_type"] == "engagement_captured" {
			captured = ev
		}
	}
	if captured == nil {
		t.Fatal("no engagement_captured event found")
	}
	data, ok := captured["data"].(map[string]interface{})
	if !ok {
		t.Fatalf("engagement_captured.data is not an object: %+v", captured["data"])
	}
	coverage, ok := data["parse_coverage"].(map[string]interface{})
	if !ok {
		t.Fatalf("engagement_captured.data.parse_coverage missing or wrong shape: %+v", data)
	}
	if got, want := coverage["lines_seen"], float64(10); got != want {
		t.Fatalf("parse_coverage.lines_seen = %v, want %v", got, want)
	}
	unmatched, ok := coverage["unmatched_by_type"].(map[string]interface{})
	if !ok || unmatched["unknown"] != float64(2) {
		t.Fatalf("parse_coverage.unmatched_by_type = %+v, want unknown:2", coverage["unmatched_by_type"])
	}
}

func TestAsk_NonTelemetryLauncher_NoCoverageKey(t *testing.T) {
	opts := testOpts(t, "what is 2+2?")
	launcher := &fakeLauncher{
		seat: "claude",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("claude"),
			Usage:           envelope.UnreportedUsage(),
			Response:        &envelope.Response{SHA256: "0000000000000000000000000000000000000000000000000000000000000000", Store: "local", BlobPath: "x", Bytes: 4},
		},
	}
	if _, err := Ask(context.Background(), opts, launcher); err != nil {
		t.Fatalf("Ask returned error: %v", err)
	}
	events := readEvents(t, opts.LogDir)
	for _, ev := range events {
		if ev["event_type"] != "engagement_captured" {
			continue
		}
		data, _ := ev["data"].(map[string]interface{})
		if _, has := data["parse_coverage"]; has {
			t.Fatalf("engagement_captured.data carries parse_coverage for a non-telemetry launcher: %+v", data)
		}
	}
}
