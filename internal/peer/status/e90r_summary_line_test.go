package status

import (
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestE90RSummaryLineAndSingleLeaseExpiry(t *testing.T) {
	report := &Report{
		Snapshots: []Snapshot{{
			EngagementID:      "eng_e90r_summary",
			Verb:              "hire",
			Seat:              "codex",
			DriverTier:        "cli",
			State:             registry.StateInvoking,
			ElapsedKnown:      true,
			ElapsedSeconds:    125,
			EffectKnown:       true,
			EffectAdded:       7,
			EffectDeleted:     3,
			RunningUsage:      &RunningUsage{TokensIn: 41, TokensOut: 17, tokensInSet: true, tokensOutSet: true},
			ActiveTool:        ToolCall{CommandBinary: "go", DurationKnown: true, DurationSeconds: 8},
			ActiveToolPresent: true,
			Recommendation:    "read `peer events eng_e90r_summary` before assuming the run is lost",
			LeasePresent:      true,
			LeaseExpiresAt:    "2026-12-12T10:05:00Z",
		}},
		Freshness: Freshness{
			CheckedAt:      "2026-12-12T10:00:00Z",
			LeaseExpiresAt: "2026-12-12T10:05:00Z",
		},
	}

	line := summaryLine(&report.Snapshots[0])
	for _, want := range []string{
		"state=invoking",
		"elapsed=2m5s",
		"diff=+7/-3",
		"tokens=in=41,out=17",
		"tool=go (8s)",
		"next_action=read `peer events eng_e90r_summary` before assuming the run is lost",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("summary line %q is missing %q", line, want)
		}
	}
	if strings.Count(line, "\n") != 0 {
		t.Fatalf("summary line wrapped: %q", line)
	}

	detail := FormatDetail(report)
	if got := strings.Count(detail, "lease_expires:"); got != 1 {
		t.Fatalf("default detail lease_expires count = %d, want 1:\n%s", got, detail)
	}
	if strings.Contains(detail, "driver_tier:") {
		t.Fatalf("default detail leaked diagnostic driver plumbing:\n%s", detail)
	}
	for _, want := range []string{"name:", "verb:", "seat:", "state:", "turns:", "last_event:     —"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("default detail omitted %q:\n%s", want, detail)
		}
	}
	if strings.Contains(detail, "elapsed:") || strings.Contains(detail, "latest_observation_age:") {
		t.Fatalf("default detail retained compact-summary duplication:\n%s", detail)
	}
	table := FormatTable(report)
	for _, want := range []string{"seat", "verb", "lease", "codex", "hire"} {
		if !strings.Contains(table, want) {
			t.Fatalf("default table omitted %q:\n%s", want, table)
		}
	}
	if !strings.Contains(detail, "lease_expires:  in 5m0s") {
		t.Fatalf("default detail did not render a relative lease deadline:\n%s", detail)
	}

	verbose := FormatDetail(report, true)
	if got := strings.Count(verbose, "lease_expires:"); got != 1 {
		t.Fatalf("verbose detail lease_expires count = %d, want 1:\n%s", got, verbose)
	}
	if !strings.Contains(verbose, "driver_tier:    cli") || !strings.Contains(verbose, "2026-12-12T10:05:00Z") {
		t.Fatalf("verbose detail did not restore diagnostic plumbing:\n%s", verbose)
	}

	if got := compactDuration(5 * time.Minute); got != "5m0s" {
		t.Fatalf("compactDuration(5m) = %q, want 5m0s", got)
	}
}
